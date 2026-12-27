package providers

import (
	"reflect"
	"testing"
)

func optionalACPAliasConfig(t *testing.T, base, scenario string) (map[string]any, string) {
	t.Helper()
	baseConfig, capture := optionalACPConfig(t, base, scenario)
	entries := EffectiveProviderConfigs(map[string]any{
		base:     baseConfig,
		"office": map[string]any{"extends": base},
		"team":   map[string]any{"extends": "office"},
	})
	return entries["team"].(map[string]any), capture
}

func TestACPDerivedPresetKeepsGooseConfig(t *testing.T) {
	base, _ := optionalACPConfig(t, "goose", "")
	entries := EffectiveProviderConfigs(map[string]any{
		"goose": base,
		"team":  map[string]any{"extends": "goose"},
	})
	config := entries["team"].(map[string]any)
	if !UsesGooseConfig("goose", base) || !UsesGooseConfig("team", config) {
		t.Fatalf("Goose alias lost its config scope: %#v", config)
	}
	if UsesGooseConfig("plain", map[string]any{"extends": "acp"}) {
		t.Fatal("plain ACP provider gained Goose config behavior")
	}
}

func TestACPDerivedPresetInheritsHermesBehavior(t *testing.T) {
	config, _ := optionalACPAliasConfig(t, "hermes", "")
	catalog, err := FetchACPProviderCatalog(t.Context(), "team", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var modeIDs []string
	for _, mode := range catalog.Modes {
		modeIDs = append(modeIDs, mode.ID)
	}
	if !reflect.DeepEqual(modeIDs, []string{"ask", "workspace_session", "session", "full-access"}) {
		t.Fatalf("alias modes = %v", modeIDs)
	}
	for _, feature := range catalog.Features {
		if feature.ID == acpAutoAcceptFeatureID {
			t.Fatalf("Hermes alias exposed hidden auto-accept: %+v", catalog.Features)
		}
	}
	session, err := StartProviderSession(LaunchConfig{Provider: "team", ProviderConfig: config, Cwd: t.TempDir(), ModeID: "full-access"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.(*ACPSession).SetMode(t.Context(), "full-access"); err != nil {
		t.Fatal(err)
	}
	if err := session.Prompt(t.Context(), "terminal", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	item := optionalACPTool(t, session, "terminal")
	detail, _ := item.Detail.(map[string]any)
	if detail["command"] != "git status && git diff && pwd" {
		t.Fatalf("Hermes alias lost terminal decoration: %+v", item)
	}
}

func TestACPDerivedPresetInheritsVibeBehavior(t *testing.T) {
	config, _ := optionalACPAliasConfig(t, "mistral-vibe", "")
	catalog, err := FetchACPProviderCatalog(t.Context(), "team", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 3 || len(catalog.Models[0].ThinkingOptions) != 3 || catalog.Modes[0].PermissionTier != "safe" || catalog.Modes[3].PermissionTier != "dangerous" {
		t.Fatalf("alias catalog = %+v", catalog)
	}
	session, err := StartProviderSession(LaunchConfig{Provider: "team", ProviderConfig: config, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	commands, err := session.GetCommands(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 2 || commands[0].Kind != "command" || commands[1].Kind != "skill" {
		t.Fatalf("alias commands = %+v", commands)
	}
	if _, err := session.SetModel(t.Context(), "team", "devstral-small"); err != nil {
		t.Fatal(err)
	}
	if err := session.SetThinkingLevel(t.Context(), "max"); err == nil {
		t.Fatal("alias accepted a level from another model")
	}
}

func TestACPDerivedPresetInheritsFXToolDecoration(t *testing.T) {
	config, _ := optionalACPAliasConfig(t, "fx", "summaries")
	session, err := StartProviderSession(LaunchConfig{Provider: "team", ProviderConfig: config, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.Prompt(t.Context(), "files", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(t.Context()); err != nil {
		t.Fatal(err)
	}
	write := optionalACPTool(t, session, "write")
	detail, _ := write.Detail.(map[string]any)
	if detail["type"] != "edit" || detail["filePath"] != "hello.txt" || detail["newString"] != "hi\n" {
		t.Fatalf("FX alias tool = %+v", write)
	}
}

func TestACPDerivedPresetInheritsAntigravitySelectorBehavior(t *testing.T) {
	base := acpModelSelectorConfig(t, "ok")
	entries := EffectiveProviderConfigs(map[string]any{
		"antigravity": base,
		"office":      map[string]any{"extends": "antigravity"},
		"team":        map[string]any{"extends": "office"},
	})
	config := entries["team"].(map[string]any)
	catalog, err := FetchACPProviderCatalog(t.Context(), "team", config, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 6 || catalog.Models[0].Provider != "team" || len(catalog.Models[0].ThinkingOptions) != 4 {
		t.Fatalf("alias catalog = %+v", catalog.Models)
	}
	session, err := StartProviderSession(LaunchConfig{Provider: "team", ProviderConfig: config, Cwd: t.TempDir(), Model: "claude-opus-5-5-low"})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	requireACPSelectorState(t, session, "claude-opus-5-5", "low")
	if !requireProviderSpec(t, "team", config).RestoreACPSelection() {
		t.Fatal("alias lost its saved-selection restore behavior")
	}
}
