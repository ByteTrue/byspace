package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// removeProviders is an instruction, not state: Node applies it to the providers map and drops
// it. Persisting it would replay the removal against a provider the user later re-adds.
func TestDropRemovedProvidersDropsTheEntryAndTheInstruction(t *testing.T) {
	patch := map[string]any{
		"removeProviders": []any{"junie"},
		"providers": map[string]any{
			"junie":  map[string]any{"command": "/opt/junie"},
			"claude": map[string]any{"command": "/opt/claude"},
		},
	}
	out := dropRemovedProviders(patch)

	if _, ok := out["removeProviders"]; ok {
		t.Fatal("removeProviders survived; it would be persisted and replay later")
	}
	providers, _ := out["providers"].(map[string]any)
	if _, ok := providers["junie"]; ok {
		t.Fatal("junie was not removed")
	}
	if _, ok := providers["claude"]; !ok {
		t.Fatal("claude was removed too; only the named provider may go")
	}
}

func TestDropRemovedProvidersKeepsPatchesWithoutRemovals(t *testing.T) {
	patch := map[string]any{"providers": map[string]any{"junie": map[string]any{"command": "x"}}}
	out := dropRemovedProviders(patch)

	providers, _ := out["providers"].(map[string]any)
	if _, ok := providers["junie"]; !ok {
		t.Fatal("a patch without removeProviders must not drop providers")
	}
}

// Providers are persisted under `agents.providers`. A removal that only edited the flat copy
// left the provider on disk: the save returned a config without it, but every later load (the
// next catalog rebuild, a restart) brought it back.
func TestSaveDaemonConfigPersistsProviderRemoval(t *testing.T) {
	st := New(t.TempDir())
	st.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{
			"junie":  map[string]any{"extends": "acp", "command": []any{"junie", "--acp", "true"}},
			"claude": map[string]any{"enabled": false},
		},
	})
	if providers, _ := st.LoadDaemonConfig()["providers"].(map[string]any); providers["junie"] == nil {
		t.Fatal("setup: junie was not saved")
	}

	returned, err := st.SaveDaemonConfigChecked(map[string]any{"removeProviders": []any{"junie"}})
	if err != nil {
		t.Fatal(err)
	}
	if providers, _ := returned["providers"].(map[string]any); providers["junie"] != nil {
		t.Fatal("the save returned a config that still has junie")
	}
	loaded := st.LoadDaemonConfig()
	providers, _ := loaded["providers"].(map[string]any)
	if providers["junie"] != nil {
		t.Fatal("junie came back on the next load: the removal never reached disk")
	}
	if providers["claude"] == nil {
		t.Fatal("claude was removed too; only the named provider may go")
	}
	if _, ok := loaded["removeProviders"]; ok {
		t.Fatal("removeProviders was persisted; it would replay against a provider re-added later")
	}
}

func TestProviderRemovalRevokesPrivateGenerationAtomically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"agents":{"providers":{"work":{"extends":"codex"}}},"providerOwners":{"work":"ambiguous"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	st := New(dir)
	if _, ok := st.LoadDaemonConfig()["providerOwners"]; ok {
		t.Error("private ownership exposed in daemon config")
	}
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"removeProviders": []string{"work"}}); err != nil {
		t.Fatal(err)
	}
	var disk map[string]any
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &disk) != nil {
		t.Fatal("unreadable config")
	}
	owners, _ := disk["providerOwners"].(map[string]any)
	if _, ok := owners["work"]; ok {
		t.Error("removed provider retained its generation")
	}
}

func TestConcurrentProviderEditsCannotMergeIntoReplacement(t *testing.T) {
	dir := t.TempDir()
	st := New(dir)
	configureInstance(t, st, "work", "claude")
	_, revision, err := st.LoadProviderEditConfig()
	if err != nil {
		t.Fatal(err)
	}
	patch := map[string]any{"providers": map[string]any{"work-team": map[string]any{"label": "Team", "extends": "claude"}}}
	configureInstance(t, New(dir), "work-team", "codex")
	if err := st.SaveProviderEdit(patch, revision, "work-team"); err == nil {
		t.Fatal("merged into a competing duplicate")
	}
	_, revision, err = st.LoadProviderEditConfig()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveProviderEdit(patch, revision, "work-team"); err == nil {
		t.Fatal("accepted a taken ID")
	}
	if err := st.SaveDaemonConfig(map[string]any{"removeProviders": []string{"work"}}); err != nil {
		t.Fatal(err)
	}
	configureInstance(t, New(dir), "work", "claude")
	if err := st.SaveProviderEdit(map[string]any{"removeProviders": []string{"work"}}, revision, ""); err == nil {
		t.Fatal("removed replacement from stale menu")
	}
	current := st.LoadDaemonConfig()["providers"].(map[string]any)
	if current["work"] == nil || current["work-team"].(map[string]any)["extends"] != "codex" {
		t.Fatal("collision mutated a sibling")
	}
}
