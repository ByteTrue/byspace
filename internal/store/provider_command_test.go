package store

import (
	"strings"
	"testing"
)

func TestInvalidProviderCommandCanBeRemovedOrRepaired(t *testing.T) {
	existing := map[string]any{"providers": map[string]any{
		"fixture-301": map[string]any{"extends": "acp", "command": []any{"synthetic-301", ""}},
		"peer-301":    map[string]any{"extends": "acp", "command": "synthetic-peer-301"},
	}}
	for _, patch := range []map[string]any{
		{"removeProviders": []string{"fixture-301"}},
		{"providers": map[string]any{"fixture-301": map[string]any{"command": nil}}},
		{"providers": map[string]any{"fixture-301": map[string]any{"command": []any{"synthetic-repaired-301"}}}},
	} {
		if err := ValidateEffectiveDaemonConfig(existing, patch, nil); err != nil {
			t.Fatalf("repair/removal rejected: %v", err)
		}
	}
}

func TestProviderCommandValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command any
		want    string
	}{
		{"empty array", []any{}, "command"},
		{"blank binary", []any{" "}, "command[0]"},
		{"empty argument", []any{"synthetic-301", "private-value", ""}, "command[2]"},
		{"blank argument", []string{"synthetic-301", "\t"}, "command[1]"},
		{"non-string argument", []any{"synthetic-301", 17}, "command[1]"},
		{"nul argument", []any{"synthetic-301", "private\x00value"}, "command[1]"},
		{"wrong type", true, "command"},
		{"blank legacy", " ", "command"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateDaemonConfig(map[string]any{"providers": map[string]any{"fixture-301": map[string]any{"extends": "acp", "command": tc.command}}})
			if err == nil || !strings.Contains(err.Error(), "providers.fixture-301."+tc.want) {
				t.Fatalf("validation = %v; want provider and %s", err, tc.want)
			}
			if strings.Contains(err.Error(), "private") {
				t.Fatalf("validation leaked argument: %v", err)
			}
		})
	}
	for _, command := range []any{nil, "synthetic-301", []any{"synthetic-301", " argument with spacing "}, []string{"synthetic-301", "--flag=value"}} {
		if err := ValidateDaemonConfig(map[string]any{"providers": map[string]any{"fixture-301": map[string]any{"extends": "acp", "command": command}}}); err != nil {
			t.Fatalf("valid command rejected: %v", err)
		}
	}
}
