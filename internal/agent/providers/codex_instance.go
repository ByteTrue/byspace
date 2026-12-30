package providers

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// A colon cannot occur in a configured provider ID. The prefix also separates
// owned instances from Codex built-ins and legacy unprefixed instance keys.
const codexInstancePrefix = "byspace:"

var codexInstanceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

type codexInstance struct {
	key        string
	legacy     string
	definition map[string]any
}

func resolveCodexInstance(cfg LaunchConfig) (*codexInstance, error) {
	if cfg.CodexSource == "cli_login" || (cfg.CodexSource == "" && (cfg.Provider == "codex" || cfg.ProviderConfig["extends"] != "codex")) {
		return nil, nil
	}
	raw, exists, err := codexConfiguredEnv(cfg.ProviderConfig, "OPENAI_BASE_URL")
	if err != nil {
		return nil, err
	}
	if cfg.CodexSource == "api_key" {
		endpoint := providerEnvironmentValue(cfg.Env, "OPENAI_BASE_URL")
		if endpoint == "" {
			endpoint = "https://api.openai.com/v1"
		}
		raw, exists = endpoint, true
	}
	if !exists {
		return nil, nil
	}
	endpoint, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("Codex instance endpoint must be a string")
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, nil
	}
	if !codexInstanceIDPattern.MatchString(cfg.Provider) {
		return nil, fmt.Errorf("invalid Codex instance ID")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, fmt.Errorf("Codex instance endpoint must be an HTTP(S) URL without credentials, query or fragment")
	}
	path := strings.TrimRight(parsed.Path, "/")
	path = strings.TrimSuffix(path, "/responses")
	if !strings.HasSuffix(path, "/v1") {
		path += "/v1"
	}
	parsed.Path, parsed.RawPath = path, ""
	label, _ := cfg.ProviderConfig["label"].(string)
	if cfg.CodexSource == "api_key" {
		label = "OpenAI API key"
	}
	instance := &codexInstance{key: codexInstancePrefix + cfg.Provider, definition: map[string]any{
		"name": label, "base_url": parsed.String(), "wire_api": "responses",
	}}
	configuredKey, _, err := codexConfiguredEnv(cfg.ProviderConfig, "OPENAI_API_KEY")
	if err != nil {
		return nil, err
	}
	key, _ := configuredKey.(string)
	if cfg.CodexSource == "api_key" || strings.TrimSpace(key) != "" && (cfg.Env == nil || strings.TrimSpace(providerEnvironmentValue(cfg.Env, "OPENAI_API_KEY")) != "") {
		// Only the reference reaches Codex. An authoritative launch environment
		// can remove/blank a configured key; ambient keys cannot opt into auth.
		instance.definition["env_key"] = "OPENAI_API_KEY"
		instance.definition["requires_openai_auth"] = false
	}
	switch cfg.Provider {
	case "openai", "ollama", "lmstudio", "amazon-bedrock", "amazon-bedrock-runtime", "gcp":
	default:
		instance.legacy = cfg.Provider
	}
	return instance, nil
}

// ProviderConfig is the explicit (possibly inherited) view, not os.Environ.
// #290 applies unsetEnv before configured env and supplies the final Env block.
func codexConfiguredEnv(config map[string]any, name string) (any, bool, error) {
	env, _ := config["env"].(map[string]any)
	var value any
	found := false
	for key, raw := range env {
		if providerEnvironmentKey(key) != providerEnvironmentKey(name) {
			continue
		}
		if found {
			return nil, false, fmt.Errorf("Codex configured environment contains duplicate %s names", name)
		}
		value, found = raw, true
	}
	return value, found, nil
}

func (i *codexInstance) owns(key string) bool {
	return key == i.key || (i.legacy != "" && key == i.legacy)
}

func (i *codexInstance) keys() []string {
	keys := append(make([]string, 0, 2), i.key)
	if i.legacy != "" {
		keys = append(keys, i.legacy)
	}
	return keys
}

func (i *codexInstance) apply(inner map[string]any, selected string) {
	definitions := make(map[string]any)
	existing, _ := inner["model_providers"].(map[string]any)
	for key, value := range existing {
		definitions[key] = value
	}
	for _, key := range i.keys() {
		definitions[key] = i.definition
	}
	inner["model_providers"] = definitions
	inner["model_provider"] = selected
}

func (i *codexInstance) verify(response map[string]any, selected string) error {
	if i == nil {
		return nil
	}
	thread, _ := response["thread"].(map[string]any)
	provider, _ := thread["modelProvider"].(string)
	if provider != selected {
		return fmt.Errorf("codex resolved thread belongs to a different provider instance")
	}
	return nil
}

func codexThreadOwned(instance *codexInstance, row map[string]any) bool {
	key, _ := row["modelProvider"].(string)
	if instance != nil {
		return instance.owns(key)
	}
	return !strings.HasPrefix(key, codexInstancePrefix)
}
