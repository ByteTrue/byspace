package providerfixture

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestConfigureDoesNotShadowLaterProviderEdits(t *testing.T) {
	home := t.TempDir()
	st := store.New(home)
	for _, command := range []string{"first-fixture", "second-fixture"} {
		if _, err := st.SaveDaemonConfigChecked(map[string]any{
			"providers": map[string]any{"pi": map[string]any{"command": []any{command}}},
		}); err != nil {
			t.Fatal(err)
		}
		if command == "first-fixture" {
			Configure(t, home, "")
		}
	}
	entries := st.LoadDaemonConfig()["providers"].(map[string]any)
	pi := entries["pi"].(map[string]any)
	if want := []any{"second-fixture"}; !reflect.DeepEqual(pi["command"], want) {
		t.Fatalf("provider edit was shadowed: got %#v, want %#v", pi["command"], want)
	}
}

func TestConfigureKeepsDisabledPiIsolatedAcrossReconstruction(t *testing.T) {
	home := t.TempDir()
	first := Configure(t, home, "")
	if got := Configure(t, home, ""); got != first || got == "" {
		t.Fatalf("reconstructed Pi command = %q, want %q", got, first)
	}
}

func TestConfigurePreservesExplicitProviders(t *testing.T) {
	home := t.TempDir()
	st := store.New(home)
	explicit := map[string]any{"command": []any{"controlled-opencode"}, "enabled": true}
	cfg := map[string]any{
		"providers": map[string]any{
			"opencode": explicit,
			"mock":     map[string]any{"enabled": true},
		},
		"appendSystemPrompt": "keep fixture setting",
	}
	if _, err := st.SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	pi := filepath.Join(home, "controlled-pi")
	if got := Configure(t, home, pi); got != pi {
		t.Fatalf("Pi command = %q, want %q", got, pi)
	}
	got := st.LoadDaemonConfig()
	entries := got["providers"].(map[string]any)
	if !reflect.DeepEqual(entries["opencode"], explicit) {
		t.Fatalf("explicit OpenCode changed: %#v", entries["opencode"])
	}
	if !reflect.DeepEqual(entries["pi"], map[string]any{"command": []any{pi}}) {
		t.Fatalf("explicit Pi changed: %#v", entries["pi"])
	}
	if !reflect.DeepEqual(entries["mock"], map[string]any{"enabled": true}) || got["appendSystemPrompt"] != "keep fixture setting" {
		t.Fatalf("unrelated fixture settings changed: %#v", got)
	}
	for _, id := range []string{"claude", "codex"} {
		want := map[string]any{"enabled": false, "command": []any{filepath.Join(home, "uninstalled-providers", id)}}
		if !reflect.DeepEqual(entries[id], want) {
			t.Fatalf("%s isolation = %#v, want %#v", id, entries[id], want)
		}
	}
}
