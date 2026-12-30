package store

import (
	"reflect"
	"testing"
)

func TestAgentProfilesCompareInsideHomeTransaction(t *testing.T) {
	home := t.TempDir()
	first, second := New(home), New(home)
	original := []any{map[string]any{"id": "one", "notes": "saved", "opaque": map[string]any{"x": true}}}
	if err := first.SaveAgentProfiles([]any{}, original); err != nil {
		t.Fatal(err)
	}
	newer := []any{map[string]any{"id": "two"}, original[0]}
	if err := second.SaveAgentProfiles(original, newer); err != nil {
		t.Fatal(err)
	}
	if err := first.SaveAgentProfiles(original, []any{}); err == nil {
		t.Fatal("accepted stale roster")
	}
	if !reflect.DeepEqual(New(home).LoadDaemonConfig()["agentProfiles"], newer) {
		t.Fatal("sibling edit was lost")
	}
}
