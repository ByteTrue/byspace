package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveVision(t *testing.T) {
	t.Setenv("BYSPACE_TEST_VISION_KEY", "resolved-vision-key")
	t.Setenv("BYSPACE_TEST_VISION_HEADER", "resolved-header")
	cfg := Default()
	cfg.Vision = VisionConfig{
		API: "openai-completions", BaseURL: "https://vision.example.test/v1",
		APIKey: "$BYSPACE_TEST_VISION_KEY", Model: "vision-model",
		Headers: map[string]string{"X-Test": "$BYSPACE_TEST_VISION_HEADER"},
	}
	resolved, err := ResolveVision(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.API != cfg.Vision.API || resolved.BaseURL != cfg.Vision.BaseURL || resolved.APIKey != "resolved-vision-key" || resolved.Model != "vision-model" || resolved.Headers["X-Test"] != "resolved-header" {
		t.Fatalf("resolved vision = %+v", resolved)
	}
}

func TestResolveVisionRequiresConfiguration(t *testing.T) {
	_, err := ResolveVision(Default())
	if err == nil || err.Error() != "vision is not configured; set it up in BySpace's MCP Hub settings" {
		t.Fatalf("unconfigured vision error = %v", err)
	}
}

func TestResolveVisionNamesAMissingEnvironmentVariable(t *testing.T) {
	cfg := Default()
	cfg.Vision = VisionConfig{API: "openai-responses", Model: "vision-model", APIKey: "$BYSPACE_TEST_VISION_UNSET"}
	if _, err := ResolveVision(cfg); err == nil || !strings.Contains(err.Error(), "resolve vision apiKey: environment variable BYSPACE_TEST_VISION_UNSET is not set") {
		t.Fatalf("missing env error = %v", err)
	}
}

func TestVisionValidation(t *testing.T) {
	for _, test := range []struct {
		name string
		file string
		want string
	}{
		{name: "credential-bearing baseUrl", file: `{"version":1,"vision":{"api":"anthropic-messages","baseUrl":"https://user:pass@example.test","model":"m"}}`, want: "vision baseUrl must not contain credentials"},
		{name: "baseUrl with query", file: `{"version":1,"vision":{"api":"anthropic-messages","baseUrl":"https://example.test?key=secret","model":"m"}}`, want: "vision baseUrl must not contain query or fragment"},
		{name: "unsupported api", file: `{"version":1,"vision":{"api":"unsupported","model":"m"}}`, want: `unsupported vision api "unsupported"`},
		{name: "null section", file: `{"version":1,"vision":null}`, want: `field "vision" must be an object, not null`},
		{name: "unknown field", file: `{"version":1,"vision":{"api":"openai-completions","modle":"m"}}`, want: "unknown field"},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, FileName), []byte(test.file), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(home); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Load error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestVisionLoadsEveryProtocol(t *testing.T) {
	for _, api := range []VisionAPI{VisionOpenAICompletions, VisionOpenAIResponses, VisionAnthropicMessages, VisionGoogleGenerativeAI} {
		home := t.TempDir()
		file := `{"version":1,"vision":{"api":"` + string(api) + `","baseUrl":"$VISION_BASE","apiKey":"$VISION_KEY","model":"m","headers":{"X-A":"b"}}}`
		if err := os.WriteFile(filepath.Join(home, FileName), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(home)
		if err != nil {
			t.Fatalf("%s: %v", api, err)
		}
		if cfg.Vision.API != api || cfg.Vision.Headers["X-A"] != "b" {
			t.Fatalf("%s: vision = %+v", api, cfg.Vision)
		}
	}
}
