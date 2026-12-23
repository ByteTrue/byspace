package providers

import (
	"fmt"
	"os"
	"testing"
)

func TestMapClaudeDiscoveredModelsKeepsOnlyModelIdentifiers(t *testing.T) {
	models, err := mapClaudeDiscoveredModels([]byte(`{"type":"system","subtype":"init","models":[{"value":"claude-mythos-5-2","displayName":"Mythos 5.2"},{"value":"sonnet","displayName":"Sonnet"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("discovered models = %v", models)
	}
	for _, id := range []string{"claude-mythos-5-2", "sonnet"} {
		if _, ok := models[id]; !ok {
			t.Fatalf("missing discovered model %q in %v", id, models)
		}
	}
}

func TestMapClaudeDiscoveredModelsRejectsMissingOrMalformedCatalog(t *testing.T) {
	for _, raw := range []string{`{`, `{"type":"system","subtype":"init","models":[]}`, `{"type":"system","subtype":"init","models":[{}]}`} {
		if _, err := mapClaudeDiscoveredModels([]byte(raw)); err == nil {
			t.Fatalf("catalog %q unexpectedly succeeded", raw)
		}
	}
}

func TestProbeClaudeModelsUsesConfiguredCommandAndEnvironment(t *testing.T) {
	switch os.Getenv("BYSPACE_TEST_CLAUDE_DISCOVERY_HELPER") {
	case "1":
		fmt.Println(`{"type":"system","subtype":"init","models":[{"value":"claude-mythos-5-2"}]}`)
		return
	case "hang":
		select {}
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	models, err := ProbeClaudeModels(t.Context(), map[string]any{
		"command": []any{executable, "-test.run=TestProbeClaudeModelsUsesConfiguredCommandAndEnvironment", "--"},
		"env":     map[string]any{"BYSPACE_TEST_CLAUDE_DISCOVERY_HELPER": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 {
		t.Fatalf("discovered model ids = %v", models)
	}
	if _, ok := models["claude-mythos-5-2"]; !ok {
		t.Fatalf("verified model missing from discovery: %v", models)
	}
}
