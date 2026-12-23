package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOpenCodeExternalURLCatalogFailureDoesNotFallBackToCLI(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/api/model":
			http.NotFound(w, r)
		case "/provider":
			if r.Method != http.MethodGet || r.URL.Query().Get("directory") != "/fixture" {
				t.Errorf("v1 request = %s %s", r.Method, r.URL)
			}
			http.Error(w, "controlled v1 failure", http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	catalog := ProbeOpenCodeCatalog(t.Context(), t.TempDir(), server.URL, nil, "/fixture", []string{"OPENCODE_SERVER_URL=", "OPENCODE_SERVER_PASSWORD="})
	if !strings.Contains(catalog.Error, "controlled v1 failure") || strings.Contains(catalog.Error, "CLI-only") || !catalog.ModelsProvided || !catalog.ModesProvided || len(catalog.Models) != 0 || len(catalog.Modes) != 0 {
		t.Fatalf("external URL failure = %+v", catalog)
	}
	if got := requests.Load(); got != 2 {
		t.Fatalf("external catalog requests = %d, want protocol detection and v1 catalog only", got)
	}
}

func TestOpenCodeV2CatalogUsesNativeWorkspaceQuery(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("location[directory]"); got != "/fixture" {
			t.Errorf("v2 location = %q", got)
		}
		switch r.URL.Path {
		case "/api/model":
			_, _ = w.Write([]byte(`{"data":[{"providerID":"fixture","id":"one","name":"Native One","enabled":true,"variants":[{"id":"high"}]}]}`))
		case "/api/provider":
			_, _ = w.Write([]byte(`{"data":[{"id":"fixture"}]}`))
		case "/api/agent":
			_, _ = w.Write([]byte(`{"data":[{"id":"review","name":"Review","mode":"primary"}]}`))
		default:
			t.Errorf("unexpected catalog request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	catalog := ProbeOpenCodeCatalog(context.Background(), t.TempDir(), server.URL, nil, "/fixture", []string{"OPENCODE_SERVER_URL=", "OPENCODE_SERVER_PASSWORD="})
	if catalog.Error != "" || len(catalog.Models) != 1 || len(catalog.Modes) != 1 || len(catalog.Models[0].ThinkingOptions) != 2 {
		t.Fatalf("catalog = %+v", catalog)
	}
}

func TestOpenCodeV1ConfiguredServerCatalogPreservesNativeChoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/model":
			http.NotFound(w, r)
		case "/provider":
			_, _ = w.Write([]byte(`{"all":[{"id":"fixture","name":"Fixture","models":{"one":{"name":"Native One","variants":{"default":{},"high":{}},"limit":{"context":12345}}}},{"id":"offline","models":{"hidden":{"name":"Unavailable"}}}],"connected":["fixture"]}`))
		case "/agent":
			_, _ = w.Write([]byte(`[{"name":"review","description":"Native reviewer","mode":"primary"},{"name":"hidden","hidden":true},{"name":"child","mode":"subagent"}]`))
		case "/config":
			_, _ = w.Write([]byte(`{"default_agent":"review"}`))
		default:
			t.Errorf("unexpected catalog request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	catalog := ProbeOpenCodeCatalog(context.Background(), t.TempDir(), server.URL, nil, "/fixture", []string{"OPENCODE_SERVER_URL=", "OPENCODE_SERVER_PASSWORD="})
	if catalog.Error != "" || !catalog.ModelsProvided || !catalog.ModesProvided || len(catalog.Models) != 1 || len(catalog.Modes) != 1 {
		t.Fatalf("catalog = %+v", catalog)
	}
	model := catalog.Models[0]
	if model.Label != "Native One" || model.ID != "fixture/one" || model.ContextWindowMaxTokens != 12345 || model.DefaultThinkingOptionID != "default" {
		t.Fatalf("model = %+v", model)
	}
	want := []string{"default", "high"}
	var got []string
	for _, option := range model.ThinkingOptions {
		got = append(got, option.ID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("variants = %v", got)
	}
	if catalog.Modes[0].ID != "review" || catalog.DefaultModeID != "review" {
		t.Fatalf("modes = %+v", catalog.Modes)
	}
	entries := BuildSnapshotEntriesFor(func(string) ProviderCatalog { return catalog }, "", map[string]any{"opencode": map[string]any{"command": server.URL}}, []string{"opencode"})
	if len(entries) != 1 || entries[0]["defaultModeId"] != "review" {
		t.Fatalf("catalog snapshot lost native default: %#v", entries)
	}
}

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
