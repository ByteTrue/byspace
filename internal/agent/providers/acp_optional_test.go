package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func optionalACPConfig(t *testing.T, provider, scenario string) (map[string]any, string) {
	t.Helper()
	script, err := filepath.Abs("testdata/acp-optional.cjs")
	if err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(t.TempDir(), "requests.jsonl")
	if scenario == "" {
		scenario = "ok"
	}
	return map[string]any{"extends": "acp", "command": []any{"node", script, provider, capture, scenario}}, capture
}

func optionalACPSession(t *testing.T, provider, scenario string) (ManagedSession, string) {
	t.Helper()
	config, capture := optionalACPConfig(t, provider, scenario)
	session, err := StartProviderSession(LaunchConfig{Provider: provider, ProviderConfig: config, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session, capture
}

func optionalACPTool(t *testing.T, session ManagedSession, id string) sdk.TimelineItem {
	t.Helper()
	for _, entry := range session.Timeline() {
		if entry.Item.Type == "tool_call" && entry.Item.CallID == id {
			return entry.Item
		}
	}
	t.Fatalf("tool %s missing from %+v", id, session.Timeline())
	return sdk.TimelineItem{}
}

func optionalACPRequests(t *testing.T, path string) []map[string]any {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	var requests []map[string]any
	for decoder.More() {
		var request map[string]any
		if err := decoder.Decode(&request); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	return requests
}

func TestACPDerivedPresetKeepsPublicIdentityAndBaseBehavior(t *testing.T) {
	effective := func(base string, config map[string]any) map[string]any {
		entries := EffectiveProviderConfigs(map[string]any{base: config, "office": map[string]any{"extends": base}, "team": map[string]any{"extends": "office"}})
		return entries["team"].(map[string]any)
	}
	t.Run("hoplite", func(t *testing.T) {
		cfg, capture := optionalACPConfig(t, "hoplite", "")
		launch := effective("hoplite", cfg)
		if _, err := FetchACPProviderCatalog(t.Context(), "team", launch, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(capture); !os.IsNotExist(err) {
			t.Fatalf("global catalog provisioned an alias workspace: %v", err)
		}
		session, err := StartProviderSession(LaunchConfig{Provider: "team", ProviderConfig: launch, Cwd: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		if err := session.Prompt(t.Context(), "provision", nil); err != nil {
			t.Fatal(err)
		}
		if err := session.WaitForFinish(t.Context()); err != nil {
			t.Fatal(err)
		}
		if row := optionalACPTool(t, session, "hoplite-run-phase:run-1"); row.Status != "completed" {
			t.Fatalf("missing preset progress: %+v", row)
		}
	})
	t.Run("kimi", func(t *testing.T) {
		catalog, err := FetchACPProviderCatalog(t.Context(), "team", effective("kimi", acpModelSelectorConfig(t, "kimi-reject-sibling")), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if len(catalog.Models) != 6 || len(catalog.Models[1].ThinkingOptions) != 0 || len(catalog.Models[3].ThinkingOptions) != 3 {
			t.Fatalf("lost per-model thinking options: %+v", catalog.Models)
		}
		for _, model := range catalog.Models {
			if model.Provider != "team" {
				t.Errorf("leaked base identity: %s", model.Provider)
			}
		}
	})
}

func TestOptionalACPProvidersRemainOptInWithExactLaunchArgv(t *testing.T) {
	var defaults []string
	for _, spec := range BuiltinProviders() {
		defaults = append(defaults, spec.ID)
	}
	if !reflect.DeepEqual(defaults, []string{"claude", "codex", "opencode", "pi"}) {
		t.Fatalf("default providers = %v", defaults)
	}
	for _, test := range []struct {
		id   string
		argv []string
	}{
		{"fx", []string{"fx", "acp"}}, {"hermes", []string{"hermes", "acp"}},
		{"hoplite", []string{"hoplite", "acp"}}, {"mistral-vibe", []string{"vibe-acp"}},
	} {
		spec, command, argv, commandErr := ProviderCommandForLaunch(LaunchConfig{Provider: test.id, ProviderConfig: map[string]any{"extends": "acp", "command": test.argv}})
		if commandErr != nil {
			t.Fatal(commandErr)
		}
		if command != test.argv[0] || !reflect.DeepEqual(argv, test.argv) || !reflect.DeepEqual(spec.DefaultArgs, test.argv[1:]) {
			t.Fatalf("%s launch = %s %v (args %v)", test.id, command, argv, spec.DefaultArgs)
		}
	}
}

func TestFXStructuredFileArgumentsSurviveUpdates(t *testing.T) {
	session, _ := optionalACPSession(t, "fx", "summaries")
	if err := session.Prompt(t.Context(), "exercise files", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	write := optionalACPTool(t, session, "write")
	writeDetail, _ := write.Detail.(map[string]any)
	if write.Status != "completed" || writeDetail["type"] != "edit" || writeDetail["filePath"] != "hello.txt" || writeDetail["newString"] != "hi\n" {
		t.Fatalf("write = %+v", write)
	}
	edit := optionalACPTool(t, session, "edit")
	editDetail, _ := edit.Detail.(map[string]any)
	if editDetail["filePath"] != "a.ts" || editDetail["oldString"] != "b" || editDetail["newString"] != "c" {
		t.Fatalf("updated edit = %+v", edit)
	}
}
