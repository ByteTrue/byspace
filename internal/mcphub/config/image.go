package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Adapted from Satchel's internal/config/config.go image section, with its providers renamed
// to vendors.

// ImageConfig is the Image capability's image vendors, the default vendor, model and
// resolution, and the directory generated images land in when the agent gives no path.
type ImageConfig struct {
	Default   ImageDefault           `json:"default"`
	OutputDir string                 `json:"outputDir,omitempty"`
	Vendors   map[string]ImageVendor `json:"vendors"`
}

// ImageDefault selects the vendor and model generate_image uses. Resolution is 1K, 2K, 4K or
// auto; empty means auto.
type ImageDefault struct {
	Vendor     string `json:"vendor"`
	Model      string `json:"model"`
	Resolution string `json:"resolution,omitempty"`
}

// ImageVendor is one named image vendor. API is the protocol it speaks.
type ImageVendor struct {
	API     string            `json:"api"`
	BaseURL string            `json:"baseUrl,omitempty"`
	APIKey  string            `json:"apiKey,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// ResolvedImage is the default image route with environment references resolved.
type ResolvedImage struct {
	Vendor     string
	Model      string
	Resolution string
	OutputDir  string
	API        string
	BaseURL    string
	APIKey     string
	Headers    map[string]string
}

// ResolveImage returns the default image route, or the setup error when no default vendor and
// model are configured.
func ResolveImage(cfg *Config) (ResolvedImage, error) {
	if cfg == nil {
		return ResolvedImage{}, setupError("image generation is not configured")
	}
	selection := cfg.Image.Default
	vendor, ok := cfg.Image.Vendors[selection.Vendor]
	if selection.Vendor == "" || selection.Model == "" || !ok {
		return ResolvedImage{}, setupError("image generation is not configured")
	}
	if err := validateImageVendor(selection.Vendor, vendor); err != nil {
		return ResolvedImage{}, err
	}
	if cfg.Image.OutputDir != "" && !filepath.IsAbs(cfg.Image.OutputDir) {
		return ResolvedImage{}, errors.New("image outputDir must be an absolute path")
	}
	baseURL, err := resolveEnv(vendor.BaseURL)
	if err != nil {
		return ResolvedImage{}, fmt.Errorf("resolve image vendor %q baseUrl: %w", selection.Vendor, err)
	}
	apiKey, err := resolveEnv(vendor.APIKey)
	if err != nil {
		return ResolvedImage{}, fmt.Errorf("resolve image vendor %q apiKey: %w", selection.Vendor, err)
	}
	headers := make(map[string]string, len(vendor.Headers))
	for name, value := range vendor.Headers {
		resolved, err := resolveEnv(value)
		if err != nil {
			return ResolvedImage{}, fmt.Errorf("resolve image vendor %q header %q: %w", selection.Vendor, name, err)
		}
		headers[name] = resolved
	}
	resolution := strings.TrimSpace(selection.Resolution)
	if resolution == "" {
		resolution = "auto"
	}
	return ResolvedImage{
		Vendor:     selection.Vendor,
		Model:      selection.Model,
		Resolution: resolution,
		OutputDir:  cfg.Image.OutputDir,
		API:        vendor.API,
		BaseURL:    baseURL,
		APIKey:     apiKey,
		Headers:    headers,
	}, nil
}

func validateImage(image ImageConfig) error {
	if image.OutputDir != "" && !filepath.IsAbs(image.OutputDir) {
		return errors.New("image outputDir must be an absolute path")
	}
	if image.Default.Resolution != "" && !validImageResolution(image.Default.Resolution) {
		return fmt.Errorf("image default resolution must be 1K, 2K, 4K or auto, not %q", image.Default.Resolution)
	}
	for name, vendor := range image.Vendors {
		if err := validateImageVendor(name, vendor); err != nil {
			return err
		}
	}
	return nil
}

func validateImageVendor(name string, vendor ImageVendor) error {
	switch vendor.API {
	case "openai", "gemini", "dashscope", "ark", "openrouter":
	default:
		return fmt.Errorf("image vendor %q has unsupported api %q", name, vendor.API)
	}
	if vendor.BaseURL != "" && !envReference.MatchString(vendor.BaseURL) {
		if err := validateHTTPURL(vendor.BaseURL, "image vendor "+name+" baseUrl", false); err != nil {
			return err
		}
	}
	return nil
}

func validImageResolution(resolution string) bool {
	for _, tier := range []string{"1K", "2K", "4K", "auto"} {
		if strings.EqualFold(resolution, tier) {
			return true
		}
	}
	return false
}
