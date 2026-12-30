package store

import (
	"reflect"
	"testing"
)

func TestProviderOrderOnlyChangesPresentation(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	overrides := map[string]any{"claude": map[string]any{"enabled": false}, "codex": map[string]any{"command": []any{"fixture", "--quiet"}}}
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"providers": overrides}); err != nil {
		t.Fatal(err)
	}
	order := []any{"pi", "claude"}
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"providerOrder": order}); err != nil {
		t.Fatal(err)
	}
	loaded := New(home).LoadDaemonConfig()
	if !reflect.DeepEqual(loaded["providerOrder"], order) || !reflect.DeepEqual(loaded["providers"], overrides) {
		t.Fatal("order or unrelated provider overrides changed after reopen")
	}
	for _, invalid := range []any{"pi", []any{"pi", "pi"}, []any{" "}, []any{12}} {
		if ValidateDaemonConfig(map[string]any{"providerOrder": invalid}) == nil {
			t.Errorf("invalid order %v accepted", invalid)
		}
	}
}
