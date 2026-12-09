// Package config reads the MCP Hub's configuration file, $BYSPACE_HOME/mcp-hub.json.
//
// Adapted from Satchel's internal/config/config.go. The file holds capability switches and
// vendor settings; it is kept apart from the daemon config because that one is sent whole to
// clients and may not carry credentials.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// FileName is the Hub configuration file's name inside BYSPACE_HOME.
const FileName = "mcp-hub.json"

const currentVersion = 1

// envReference matches a value that is entirely a $NAME environment reference.
var envReference = regexp.MustCompile(`^\$([A-Za-z_][A-Za-z0-9_]*)$`)

type Config struct {
	Version      int          `json:"version"`
	Capabilities Capabilities `json:"capabilities"`
	Web          WebConfig    `json:"web"`
	Vision       VisionConfig `json:"vision"`
	Image        ImageConfig  `json:"image"`
	Video        VideoConfig  `json:"video"`
}

// Capabilities are the Hub's switches. The serve process reads them once at start, so a change
// applies to the agent's next session.
type Capabilities struct {
	Vision    bool `json:"vision"`
	Image     bool `json:"image"`
	WebSearch bool `json:"webSearch"`
}

// WebConfig is Web search's vendor chain, tried in order, with per-vendor keys and base URLs,
// and the proxy web_fetch goes through.
type WebConfig struct {
	Vendors  []string          `json:"vendors"`
	APIKeys  map[string]string `json:"apiKeys,omitempty"`
	BaseURLs map[string]string `json:"baseUrls,omitempty"`
	Proxy    string            `json:"proxy,omitempty"`
}

// WebVendor is one vendor of the chain with its environment references resolved.
type WebVendor struct {
	Name    string
	APIKey  string
	BaseURL string
}

// DefaultWebVendors is the Web search chain used when the file is absent: every vendor that
// searches with no key and no address, best results first. Bing scrapes a results page, so it is
// the most likely to be blocked and goes last.
var DefaultWebVendors = []string{"exa-free", "you", "bing"}

// Default is the configuration used when the file is absent: Web search on through the keyless
// vendors, Vision and Image off.
func Default() *Config {
	return &Config{
		Version:      currentVersion,
		Capabilities: Capabilities{WebSearch: true},
		Web: WebConfig{
			Vendors: slices.Clone(DefaultWebVendors),
			APIKeys: make(map[string]string), BaseURLs: make(map[string]string),
		},
		Image: ImageConfig{Vendors: make(map[string]ImageVendor)},
	}
}

// Path is the configuration file's path in the BySpace home.
func Path(home string) string {
	return filepath.Join(home, FileName)
}

// Load reads the configuration from the BySpace home, or the defaults when the file is absent.
// A file it can't parse is an error; Load never rewrites it.
func Load(home string) (*Config, error) {
	path := Path(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return nil, failed(FailureUnreadable, fmt.Errorf("read MCP Hub config %s: %w", path, err))
	}
	cfg, err := decode(data)
	if err != nil {
		return nil, failed(FailureUnreadable, fmt.Errorf("MCP Hub config %s is invalid: %w; fix or remove the file", path, err))
	}
	return cfg, nil
}

// ResolveWebVendors returns the vendor chain in order, without duplicates, with environment
// references in keys and base URLs resolved.
func ResolveWebVendors(cfg *Config) ([]WebVendor, error) {
	if len(cfg.Web.Vendors) == 0 {
		return nil, setupError("web search has no vendors")
	}
	seen := make(map[string]bool)
	out := make([]WebVendor, 0, len(cfg.Web.Vendors))
	for _, name := range cfg.Web.Vendors {
		name = strings.TrimSpace(name)
		if seen[name] {
			continue
		}
		seen[name] = true
		if !supportedWebVendor(name) {
			return nil, fmt.Errorf("unsupported web search vendor %q", name)
		}
		apiKey, err := resolveEnv(cfg.Web.APIKeys[name])
		if err != nil {
			return nil, fmt.Errorf("resolve web search vendor %q apiKey: %w", name, err)
		}
		baseURL, err := resolveEnv(cfg.Web.BaseURLs[name])
		if err != nil {
			return nil, fmt.Errorf("resolve web search vendor %q baseUrl: %w", name, err)
		}
		out = append(out, WebVendor{Name: name, APIKey: apiKey, BaseURL: baseURL})
	}
	return out, nil
}

// ResolveWebProxy returns web_fetch's proxy URL, or "" for a direct connection.
func ResolveWebProxy(cfg *Config) (string, error) {
	proxy, err := resolveEnv(cfg.Web.Proxy)
	if err != nil {
		return "", fmt.Errorf("resolve web proxy: %w", err)
	}
	if proxy != "" {
		if err := validateHTTPURL(proxy, "web proxy", true); err != nil {
			return "", err
		}
	}
	return proxy, nil
}

func decode(data []byte) (*Config, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("it must be a JSON object")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &fields); err != nil {
		return nil, fmt.Errorf("decode fields: %w", err)
	}
	for _, name := range []string{"capabilities", "web", "vision", "image", "video"} {
		if value, ok := fields[name]; ok && bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			return nil, fmt.Errorf("field %q must be an object, not null", name)
		}
	}
	cfg := Default()
	cfg.Version = 0
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(cfg); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing JSON data")
	}
	if err := validate(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func validate(cfg *Config) error {
	if cfg.Version != currentVersion {
		return fmt.Errorf("unsupported version %d (want %d)", cfg.Version, currentVersion)
	}
	if err := validateImage(cfg.Image); err != nil {
		return err
	}
	if err := validateVideo(cfg.Video); err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, name := range cfg.Web.Vendors {
		if !supportedWebVendor(name) {
			return fmt.Errorf("unsupported web search vendor %q", name)
		}
		if seen[name] {
			return fmt.Errorf("duplicate web search vendor %q", name)
		}
		seen[name] = true
	}
	for name := range cfg.Web.APIKeys {
		if !supportedWebVendor(name) {
			return fmt.Errorf("apiKey for unsupported web search vendor %q", name)
		}
	}
	for name, value := range cfg.Web.BaseURLs {
		if !supportedWebVendor(name) {
			return fmt.Errorf("baseUrl for unsupported web search vendor %q", name)
		}
		if value != "" && !envReference.MatchString(value) {
			if err := validateHTTPURL(value, "web search vendor "+name+" baseUrl", false); err != nil {
				return err
			}
		}
	}
	if cfg.Web.Proxy != "" && !envReference.MatchString(cfg.Web.Proxy) {
		if err := validateHTTPURL(cfg.Web.Proxy, "web proxy", true); err != nil {
			return err
		}
	}
	return validateVision(cfg.Vision)
}

func supportedWebVendor(name string) bool {
	switch name {
	case "exa-free", "bing", "searxng", "bocha", "tavily", "exa", "brave", "jina", "firecrawl",
		"you", "deepseek", "volcengine", "wsa", "tinyfish":
		return true
	default:
		return false
	}
}

func validateHTTPURL(value, label string, allowUserInfo bool) error {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" {
		return fmt.Errorf("%s must be an absolute http:// or https:// URL", label)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must not contain query or fragment", label)
	}
	if !allowUserInfo && u.User != nil {
		return fmt.Errorf("%s must not contain credentials", label)
	}
	return nil
}

func resolveEnv(value string) (string, error) {
	match := envReference.FindStringSubmatch(value)
	if match == nil {
		return value, nil
	}
	resolved, ok := os.LookupEnv(match[1])
	if !ok {
		return "", fmt.Errorf("environment variable %s is not set", match[1])
	}
	return resolved, nil
}

func setupError(message string) error {
	return fmt.Errorf("%s; set it up in BySpace's MCP Hub settings", message)
}
