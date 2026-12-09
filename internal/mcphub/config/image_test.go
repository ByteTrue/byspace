package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ported from Satchel's internal/config/config_test.go image cases.

func loadImageConfig(t *testing.T, data string) (*Config, error) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(home)
}

func TestLoadRejectsBadImageConfig(t *testing.T) {
	tests := map[string]string{
		"null image":          `{"version":1,"image":null}`,
		"relative outputDir":  `{"version":1,"image":{"outputDir":"relative"}}`,
		"unsupported api":     `{"version":1,"image":{"vendors":{"bad":{"api":"anthropic"}}}}`,
		"missing api":         `{"version":1,"image":{"vendors":{"bad":{}}}}`,
		"image base userinfo": `{"version":1,"image":{"vendors":{"bad":{"api":"openai","baseUrl":"https://user:pass@example.test/v1"}}}}`,
		"image base query":    `{"version":1,"image":{"vendors":{"bad":{"api":"openai","baseUrl":"https://example.test/v1?api_key=secret"}}}}`,
		"unknown image field": `{"version":1,"image":{"providers":{}}}`,
		"invalid resolution":  `{"version":1,"image":{"default":{"vendor":"p","model":"m","resolution":"8K"},"vendors":{"p":{"api":"openai"}}}}`,
	}
	for name, data := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := loadImageConfig(t, data); err == nil {
				t.Fatal("Load() succeeded with invalid config")
			}
		})
	}
	if _, err := loadImageConfig(t, tests["invalid resolution"]); err == nil || !strings.Contains(err.Error(), "image default resolution must be 1K, 2K, 4K or auto") {
		t.Fatalf("invalid resolution error = %v", err)
	}
}

func TestLoadAllowsUnconfiguredImageAndSupportedAPIs(t *testing.T) {
	for _, api := range []string{"openai", "gemini", "dashscope", "ark", "openrouter"} {
		t.Run(api, func(t *testing.T) {
			if _, err := loadImageConfig(t, `{"version":1,"image":{"vendors":{"p":{"api":"`+api+`"}}}}`); err != nil {
				t.Fatalf("Load() rejected %s vendor: %v", api, err)
			}
		})
	}
}

func TestResolveImageResolvesWholeEnvReferencesOnly(t *testing.T) {
	t.Setenv("BYSPACE_MCP_HUB_TEST_BASE_URL", "https://resolved.example.test")
	t.Setenv("BYSPACE_MCP_HUB_TEST_TOKEN", "resolved-token")
	cfg := Default()
	cfg.Image.Default = ImageDefault{Vendor: "p", Model: "image-model"}
	cfg.Image.OutputDir = t.TempDir()
	cfg.Image.Vendors["p"] = ImageVendor{
		API:     "gemini",
		BaseURL: "$BYSPACE_MCP_HUB_TEST_BASE_URL",
		APIKey:  "literal-secret",
		Headers: map[string]string{
			"Authorization": "$BYSPACE_MCP_HUB_TEST_TOKEN",
			"X-Literal":     "Bearer $BYSPACE_MCP_HUB_TEST_TOKEN",
		},
	}

	got, err := ResolveImage(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.Vendor != "p" || got.Model != "image-model" || got.API != "gemini" || got.OutputDir != cfg.Image.OutputDir {
		t.Fatalf("resolved route mismatch: %#v", got)
	}
	if got.BaseURL != "https://resolved.example.test" {
		t.Errorf("BaseURL = %q", got.BaseURL)
	}
	if got.APIKey != "literal-secret" {
		t.Errorf("literal APIKey changed to %q", got.APIKey)
	}
	if got.Headers["Authorization"] != "resolved-token" {
		t.Errorf("resolved header = %q", got.Headers["Authorization"])
	}
	if got.Headers["X-Literal"] != "Bearer $BYSPACE_MCP_HUB_TEST_TOKEN" {
		t.Errorf("embedded env reference was expanded: %q", got.Headers["X-Literal"])
	}
	original := cfg.Image.Vendors["p"]
	if original.BaseURL != "$BYSPACE_MCP_HUB_TEST_BASE_URL" || original.Headers["Authorization"] != "$BYSPACE_MCP_HUB_TEST_TOKEN" {
		t.Fatal("ResolveImage mutated the stored config")
	}
}

func TestImageResolutionConfig(t *testing.T) {
	cfg, err := loadImageConfig(t, `{"version":1,"image":{"default":{"vendor":"p","model":"m"},"vendors":{"p":{"api":"openai"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveImage(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Resolution != "auto" {
		t.Fatalf("omitted resolution resolved to %q, want auto", resolved.Resolution)
	}

	cfg, err = loadImageConfig(t, `{"version":1,"image":{"default":{"vendor":"p","model":"m","resolution":"2k"},"vendors":{"p":{"api":"openai"}}}}`)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err = ResolveImage(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Resolution != "2k" {
		t.Fatalf("resolved resolution = %q, want 2k", resolved.Resolution)
	}
}

func TestResolveImageErrors(t *testing.T) {
	t.Run("missing environment variable", func(t *testing.T) {
		t.Setenv("BYSPACE_MCP_HUB_TEST_UNSET", "temporary")
		if err := os.Unsetenv("BYSPACE_MCP_HUB_TEST_UNSET"); err != nil {
			t.Fatal(err)
		}
		cfg := Default()
		cfg.Image.Default = ImageDefault{Vendor: "p", Model: "m"}
		cfg.Image.Vendors["p"] = ImageVendor{API: "openai", APIKey: "$BYSPACE_MCP_HUB_TEST_UNSET"}
		_, err := ResolveImage(cfg)
		if err == nil || !strings.Contains(err.Error(), "BYSPACE_MCP_HUB_TEST_UNSET") {
			t.Fatalf("ResolveImage() error = %v", err)
		}
	})

	for name, mutate := range map[string]func(*Config){
		"nil config":     func(*Config) {},
		"default config": func(*Config) {},
		"missing model":  func(c *Config) { c.Image.Default.Vendor = "p"; c.Image.Vendors["p"] = ImageVendor{API: "openai"} },
		"missing vendor": func(c *Config) { c.Image.Default = ImageDefault{Vendor: "p", Model: "m"} },
	} {
		t.Run(name, func(t *testing.T) {
			var cfg *Config
			if name != "nil config" {
				cfg = Default()
				mutate(cfg)
			}
			_, err := ResolveImage(cfg)
			if err == nil || err.Error() != "image generation is not configured; set it up in BySpace's MCP Hub settings" {
				t.Fatalf("ResolveImage() error = %v, want setup guidance", err)
			}
		})
	}
}
