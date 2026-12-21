package providers

import (
	"encoding/json"
	"runtime"
	"testing"
)

func TestMapOpenCodeV2CatalogReportsNoConnectedProviders(t *testing.T) {
	catalog := mapOpenCodeV2Catalog(
		[]openCodeV2Model{{ProviderID: "anthropic", ID: "model", Name: "Model", Enabled: true}},
		json.RawMessage(`{}`),
		[]openCodeV2Agent{{ID: "build", Name: "Build"}},
	)
	if catalog.Error != "OpenCode has no connected providers. Authenticate using opencode auth login." {
		t.Fatalf("error = %q", catalog.Error)
	}
	if len(catalog.Models) != 0 || len(catalog.Modes) != 0 {
		t.Fatalf("disconnected catalog retained entries: %+v", catalog)
	}
}

func TestMapOpenCodeV2Catalog(t *testing.T) {
	providerData := json.RawMessage(`{"anthropic":{"id":"anthropic"}}`)
	models := []openCodeV2Model{
		{
			ProviderID: "anthropic", ID: "claude-sonnet", Name: "Sonnet", Enabled: true,
			Variants: []struct {
				ID string `json:"id"`
			}{{ID: "default"}, {ID: "high"}},
		},
	}
	models[0].Limit.Context = 200000
	models[0].Capabilities.Input = []string{"text", "image"}
	models[0].Capabilities.Tools = true
	models = append(models, openCodeV2Model{ProviderID: "anthropic", ID: "disabled", Enabled: false})
	agents := []openCodeV2Agent{
		{ID: "build", Name: "Build", Description: "Build mode", Mode: "primary"},
		{ID: "hidden", Hidden: true},
		{ID: "subagent", Mode: "subagent"},
	}

	catalog := mapOpenCodeV2Catalog(models, providerData, agents)
	if !catalog.ModelsProvided || !catalog.ModesProvided || len(catalog.Models) != 1 || len(catalog.Modes) != 1 {
		t.Fatalf("catalog = %+v", catalog)
	}
	model := catalog.Models[0]
	if model.ID != "anthropic/claude-sonnet" || model.ContextWindowMaxTokens != 200000 || model.DefaultThinkingOptionID != "default" {
		t.Fatalf("model = %+v", model)
	}
	if len(model.ThinkingOptions) != 2 || model.ThinkingOptions[1].ID != "high" || model.Metadata["supportsAttachments"] != true {
		t.Fatalf("model options/metadata = %+v", model)
	}
	if catalog.Modes[0].ID != "build" {
		t.Fatalf("modes = %+v", catalog.Modes)
	}
}

func TestOpenCodeCatalogHasProviders(t *testing.T) {
	for _, raw := range []string{`[{"id":"anthropic"}]`, `{"anthropic":{"id":"anthropic"}}`} {
		if !openCodeCatalogHasProviders(json.RawMessage(raw)) {
			t.Fatalf("provider response %s was treated as empty", raw)
		}
	}
	if openCodeCatalogHasProviders(json.RawMessage(`{}`)) {
		t.Fatal("empty provider response was treated as connected")
	}
}

func TestOpenCodeCatalogEnvironmentIsAuthoritative(t *testing.T) {
	t.Setenv("OPENCODE_SERVER_URL", "http://ambient.invalid")
	for _, tc := range []struct {
		name string
		env  []string
		want string
	}{
		{"inherit", nil, "http://ambient.invalid"},
		{"empty", []string{}, ""},
		{"unset", []string{"OTHER=value"}, ""},
		{"replacement", []string{"OPENCODE_SERVER_URL=http://configured.invalid"}, "http://configured.invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := openCodeCatalogEnv(tc.env, "OPENCODE_SERVER_URL"); got != tc.want {
				t.Fatalf("url = %q, want %q", got, tc.want)
			}
		})
	}
	if runtime.GOOS == "windows" {
		if got := openCodeCatalogEnv([]string{"OpenCode_Server_Url=http://configured.invalid"}, "OPENCODE_SERVER_URL"); got != "http://configured.invalid" {
			t.Fatalf("case-insensitive URL = %q", got)
		}
	}
}

func TestOpenCodeCatalogEnvOverridesProcess(t *testing.T) {
	got := openCodeCatalogEnv([]string{"OPENCODE_SERVER_URL=http://provider:4096"}, "OPENCODE_SERVER_URL")
	if got != "http://provider:4096" {
		t.Fatalf("url = %q", got)
	}
}
