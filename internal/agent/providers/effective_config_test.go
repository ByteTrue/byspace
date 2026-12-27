package providers

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestEffectiveProviderConfigsHonorACPOverrideThroughNativeBase(t *testing.T) {
	raw := map[string]any{
		"pi":     map[string]any{"extends": "acp", "command": []any{"peer", "stdio"}, "env": map[string]any{"WORK_COMMAND": "override"}},
		"office": map[string]any{"extends": "pi"},
		"work":   map[string]any{"extends": "office"},
	}
	view := EffectiveProviderConfigs(raw)
	work := view["work"].(map[string]any)
	spec, command, argv, err := ProviderCommandForLaunch(LaunchConfig{Provider: "work", ProviderConfig: work})
	if err != nil || spec.Protocol != "acp" || spec.SupportsChief() || command != "override" || !reflect.DeepEqual(argv, []string{"peer", "stdio"}) {
		t.Fatalf("launch = %s %q %v, %v", spec.Protocol, command, argv, err)
	}
	work["command"].([]any)[1] = "changed"
	if raw["pi"].(map[string]any)["command"].([]any)[1] != "stdio" {
		t.Fatal("derived launch mutated the configured base")
	}
}

func TestEffectiveProviderConfigsDoNotInferPresetFromAlias(t *testing.T) {
	raw := map[string]any{"plain": map[string]any{"extends": "acp", "command": []any{"fixture"}}, "hoplite": map[string]any{"extends": "plain"}}
	entry := EffectiveProviderConfigs(raw)["hoplite"].(map[string]any)
	spec, _, err := ProviderSpecForLaunch("hoplite", entry)
	if err != nil || spec.acpPreset == "hoplite" {
		t.Fatalf("plain alias inherited Hoplite behavior: %q, %v", spec.acpPreset, err)
	}
	raw = map[string]any{"team": map[string]any{"extends": "hoplite", "command": []any{"fixture"}}}
	if _, _, err := ProviderSpecForLaunch("team", EffectiveProviderConfigs(raw)["team"].(map[string]any)); err == nil {
		t.Fatal("accepted missing preset base")
	}
}

func TestEffectiveProviderConfigsKeepExplicitChoices(t *testing.T) {
	raw := map[string]any{
		"claude": map[string]any{
			"command": []any{"base-helper"}, "enabled": true,
			"env": map[string]any{"BASE": "base"}, "disallowedTools": []any{"WebSearch"},
		},
		"derived": map[string]any{
			"extends": "claude", "label": "Own", "command": []any{"own-helper", "own-arg"},
			"enabled": false, "disallowedTools": []any{},
		},
		"acp":        map[string]any{"env": map[string]any{"NOT_A_BASE": "ignored"}},
		"custom-acp": map[string]any{"extends": "acp", "command": []any{"acp-helper"}},
	}
	effective := EffectiveProviderConfigs(raw)
	want := map[string]any{
		"extends": "claude", "label": "Own", "command": []any{"own-helper", "own-arg"}, "enabled": false,
		"env": map[string]any{"BASE": "base"}, "disallowedTools": []any{"WebSearch"},
	}
	if !reflect.DeepEqual(effective["derived"], want) {
		t.Fatalf("explicit choices = %#v, want %#v", effective["derived"], want)
	}
	if !reflect.DeepEqual(effective["custom-acp"], raw["custom-acp"]) {
		t.Fatal("ACP protocol sentinel must not supply configured base settings")
	}
}

func TestEffectiveProviderConfigsInheritOnlyLaunchSettings(t *testing.T) {
	raw := map[string]any{
		"claude": map[string]any{
			"command":  []any{"fixture-base", "base-arg"},
			"env":      map[string]any{"BASE": "base", "ORDER": "base"},
			"unsetEnv": []any{"AMBIENT"}, "disallowedTools": []any{"WebSearch"},
			"enabled": false, "label": "Base", "models": []any{"base-model"},
			"params": map[string]any{"permissionMode": "bypassPermissions"},
		},
		"fixture-derived": map[string]any{
			"extends": "claude", "label": "Derived",
			"env":             map[string]any{"ORDER": "derived", "DERIVED": "derived"},
			"disallowedTools": []any{"WebFetch"},
		},
	}
	before, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	effective := EffectiveProviderConfigs(raw)
	want := map[string]any{
		"extends": "claude", "label": "Derived", "command": []any{"fixture-base", "base-arg"},
		"env":      map[string]any{"BASE": "base", "ORDER": "derived", "DERIVED": "derived"},
		"unsetEnv": []any{"AMBIENT"}, "disallowedTools": []any{"WebSearch", "WebFetch"},
		"options": map[string]any{"permissionMode": "bypassPermissions"},
	}
	if _, err := EffectiveProviderOptions("fixture-derived", effective["fixture-derived"].(map[string]any), nil); err == nil {
		t.Fatal("inherited options must not bypass host-owned permission mode")
	}
	if !reflect.DeepEqual(effective["fixture-derived"], want) {
		t.Fatalf("effective derived config = %#v, want %#v", effective["fixture-derived"], want)
	}
	after, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("effective launch settings changed the saved config")
	}
	if !reflect.DeepEqual(EffectiveProviderConfigs(effective), effective) {
		t.Fatal("resolving an effective view twice must not duplicate launch restrictions")
	}
	if _, exists := effective["omp"]; exists {
		t.Fatal("effective view enabled an unconfigured opt-in provider")
	}
}
