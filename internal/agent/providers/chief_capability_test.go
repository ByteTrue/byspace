package providers

import "testing"

func TestSnapshotEntriesPublishChiefCapabilityFromResolvedProtocol(t *testing.T) {
	entries := BuildSnapshotEntries(nil, "", isolatedCatalogConfig(t, map[string]any{
		"work-pi":       map[string]any{"extends": "pi", "label": "Work Pi"},
		"team-pi":       map[string]any{"extends": "work-pi", "label": "Team Pi"},
		"work-opencode": map[string]any{"extends": "opencode", "label": "Work OpenCode"},
		"acp-pi":        map[string]any{"extends": "acp", "command": []any{"x", "acp"}, "label": "ACP Pi"},
	}))
	want := map[string]bool{
		"pi":            true,
		"opencode":      true,
		"claude":        false,
		"codex":         false,
		"work-pi":       true,
		"team-pi":       true,
		"work-opencode": true,
		"acp-pi":        false,
	}
	for id, expected := range want {
		entry := providerSnapshotEntry(t, entries, id)
		got, ok := entry["supportsChief"].(bool)
		if !ok || got != expected {
			t.Fatalf("%s supportsChief = %#v, want %t", id, entry["supportsChief"], expected)
		}
	}

	overridden := BuildSnapshotEntries(nil, "", isolatedCatalogConfig(t, map[string]any{
		"claude": map[string]any{"extends": "acp", "command": []any{"x", "acp"}, "enabled": false},
	}))
	if got, ok := providerSnapshotEntry(t, overridden, "claude")["supportsChief"].(bool); !ok || got {
		t.Fatalf("ACP-overridden claude supportsChief = %#v, want false", got)
	}
}
