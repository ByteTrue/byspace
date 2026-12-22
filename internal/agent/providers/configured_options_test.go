package providers

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestConfiguredOptionsRejectOwnedFieldsAndMalformedConsumedOptions(t *testing.T) {
	for _, options := range []map[string]any{
		{"clientCapabilities": map[string]any{"fs": true}},
		{"env": map[string]any{"SECRET": "value"}},
		{"mcp_servers.tool": map[string]any{"command": "not-allowed"}},
		{"settings": map[string]any{"hooks": map[string]any{}}},
		{"settings": map[string]any{"permissions": map[string]any{"defaultMode": "bypassPermissions"}}},
		{"allowedTools": []any{"Read", false}},
		{"independentUltracode": "true"},
	} {
		_, err := EffectiveProviderOptions("claude", map[string]any{"options": options}, nil)
		if err == nil {
			t.Fatalf("accepted unsafe or malformed options %#v", options)
		}
	}
	good, err := EffectiveProviderOptions("codex", map[string]any{"options": map[string]any{"future_native_field": map[string]any{"value": false}}}, nil)
	if err != nil || good["future_native_field"] == nil {
		t.Fatalf("legitimate unknown native field lost: %#v, %v", good, err)
	}
}

func TestConfiguredOptionsACPParamsRemainHostOwned(t *testing.T) {
	config := map[string]any{"extends": "acp", "params": map[string]any{"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": true}}, "auto_accept": true}, "options": map[string]any{"auto_accept": true}}
	effective, err := EffectiveProviderOptions("custom", config, nil)
	if err != nil || effective != nil {
		t.Fatalf("host configuration became session defaults: %#v, %v", effective, err)
	}
	if caps := acpProviderClientCapabilities("custom", config); caps["fs"].(map[string]any)["readTextFile"] != true {
		t.Fatal("native option resolution changed host-owned ACP capabilities")
	}
	if _, err := EffectiveProviderOptions("custom", config, map[string]any{"clientCapabilities": map[string]any{"terminal": true}}); err == nil {
		t.Fatal("session options granted host capabilities")
	}
}

func TestConfiguredOptionsCodexLegacyResetBeatsBaseTier(t *testing.T) {
	entries := EffectiveProviderConfigs(map[string]any{
		"codex": map[string]any{"options": map[string]any{"service_tier": "fast"}},
		"work":  map[string]any{"extends": "codex", "options": map[string]any{"fast_mode": false}},
	})
	options, err := EffectiveProviderOptions("work", entries["work"].(map[string]any), nil)
	if err != nil {
		t.Fatal(err)
	}
	if options["service_tier"] != "default" {
		t.Fatalf("legacy reset lost to base tier: %#v", options)
	}
	values := EffectiveProviderFeatureValues(ResolveProviderSpecWithConfig("work", entries["work"].(map[string]any)), options, nil, nil)
	params := codexTurnParams(codexTurnState{FeatureValues: values})
	if params["serviceTier"] != "default" {
		t.Fatalf("explicit Normal omitted from native request: %#v", params)
	}
}

func TestConfiguredOptionsExplicitOptionsBeatLegacyFeatureValues(t *testing.T) {
	cfg, err := effectiveLaunchConfig(LaunchConfig{Provider: "claude", ProviderConfig: map[string]any{"options": map[string]any{"fast_mode": true}}, ProviderOptions: map[string]any{"fast_mode": true}, FeatureValues: map[string]any{"fast_mode": false}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FeatureValues["fast_mode"] != true {
		t.Fatal("explicit Agent options lost to legacy featureValues")
	}
}

func TestConfiguredOptionsClaudeFeatureReset(t *testing.T) {
	options := map[string]any{"fast_mode": true, "independentUltracode": true, "ultracode": true, "settings": map[string]any{"fastMode": true, "sandbox": map[string]any{"enabled": true}}}
	cfg, err := effectiveLaunchConfig(LaunchConfig{Provider: "claude", Model: "claude-opus-4-7", ProviderConfig: map[string]any{"options": options}, FeatureValues: map[string]any{"fast_mode": false, "ultracode": false}})
	if err != nil {
		t.Fatal(err)
	}
	args := claudeLaunchArgs(cfg)
	var settings map[string]any
	for i, arg := range args {
		if arg == "--settings" {
			if err := json.Unmarshal([]byte(args[i+1]), &settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	if settings["fastMode"] != false || settings["ultracode"] != false {
		t.Fatalf("reset lost to configured defaults: %v", settings)
	}
	if settings["sandbox"] == nil {
		t.Fatal("unrelated nested settings lost")
	}
	if strings.Contains(strings.Join(args, " "), "--dangerously-skip-permissions") {
		t.Fatal("feature defaults elevated mode")
	}
}

func TestConfiguredOptionsRejectUnsupportedAdapterOptions(t *testing.T) {
	for _, test := range []struct {
		provider string
		options  map[string]any
	}{
		{"pi", map[string]any{"sessionDir": "  "}},
		{"pi", map[string]any{"rpcTimeoutMs": 0}},
		{"pi", map[string]any{"extensionTimeoutMs": -1}},
		{"pi", map[string]any{"rpcTimeoutMs": 1.5}},
		{"pi", map[string]any{"rpcTimeoutMs": "100"}},
		{"omp", map[string]any{"sessionDir": 42}},
		{"omp", map[string]any{"rpcTimeoutMs": 0}},
		{"omp", map[string]any{"rpcTimeoutMs": true}},
		{"omp", map[string]any{"smolModel": true}},
		{"claude", map[string]any{"extraArgs": map[string]any{"resume": "other-session"}}},
		{"claude", map[string]any{"extraArgs": map[string]any{"chrome": true}}},
		{"claude", map[string]any{"extraArgs": []any{"--chrome"}}},
		{"claude", map[string]any{"extraArgs": map[string]any{"permission-mode=bypassPermissions": ""}}},
		{"codex", map[string]any{"service_tier": true}},
		{"codex", map[string]any{"plan_mode": "true"}},
	} {
		if _, err := EffectiveProviderOptions(test.provider, map[string]any{"options": test.options}, nil); err == nil {
			t.Fatalf("accepted unsupported %s options %#v", test.provider, test.options)
		}
	}
}

func TestConfiguredOptionsModelAliasesRespectLayersAndReset(t *testing.T) {
	for _, own := range []map[string]any{{"providerID": "agent"}, {"providerID": nil}} {
		entries := EffectiveProviderConfigs(map[string]any{"opencode": map[string]any{"options": map[string]any{"modelProvider": "base"}}, "work": map[string]any{"extends": "opencode", "options": map[string]any{"model_provider": "derived"}}})
		config := entries["work"].(map[string]any)
		options, err := EffectiveProviderOptions("work", config, nil)
		if err != nil {
			t.Fatal(err)
		}
		spec := ResolveProviderSpecWithConfig("work", config)
		provider, _, err := spec.ResolveModelIdentity("native", options)
		if err != nil || provider != "derived" {
			t.Fatalf("derived alias lost: %q %v %#v", provider, err, options)
		}
		options, err = EffectiveProviderOptions("work", config, own)
		if err != nil {
			t.Fatal(err)
		}
		provider, _, err = spec.ResolveModelIdentity("native", options)
		want := "agent"
		if own["providerID"] == nil {
			want = "work"
		}
		if err != nil || provider != want {
			t.Fatalf("Agent alias/reset lost: %q want %q, %v %#v", provider, want, err, options)
		}
	}
}

func TestConfiguredOptionsLayersAndOwnership(t *testing.T) {
	raw := map[string]any{
		"codex": map[string]any{"params": map[string]any{"legacy": "base", "features": map[string]any{"multi_agent_v2": true, "network_proxy": true}}},
		"work":  map[string]any{"extends": "codex", "params": map[string]any{"ignored": true}, "options": map[string]any{"features": map[string]any{"network_proxy": false}, "native": []any{"one"}}},
	}
	before, _ := json.Marshal(raw)
	entries := EffectiveProviderConfigs(raw)
	cfg := entries["work"].(map[string]any)
	own := map[string]any{"features": map[string]any{"multi_agent_v2": nil}, "native": []any{}}
	effective, err := EffectiveProviderOptions("work", cfg, own)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"legacy": "base", "features": map[string]any{"multi_agent_v2": nil, "network_proxy": false}, "native": []any{}}
	gotJSON, _ := json.Marshal(effective)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("effective = %#v, want %#v", effective, want)
	}
	effective["features"].(map[string]any)["network_proxy"] = true
	after, _ := json.Marshal(raw)
	if string(after) != string(before) {
		t.Fatalf("configured preferences mutated: %#v", raw)
	}
	if own["features"].(map[string]any)["multi_agent_v2"] != nil {
		t.Fatal("agent preferences mutated")
	}
}

func TestFeaturesWithValuesPreservesAbsentAndExplicitEmptyInventories(t *testing.T) {
	if got := FeaturesWithValues(nil, map[string]any{"fast_mode": true}); got != nil {
		t.Fatalf("absent inventory became %#v", got)
	}
	if got := FeaturesWithValues([]FeatureDefinition{}, map[string]any{"fast_mode": true}); got == nil || len(got) != 0 {
		t.Fatalf("explicit empty inventory became %#v", got)
	}
	input := []FeatureDefinition{{ID: "fast_mode", Label: "Fast", Kind: "toggle", DefaultValue: false}}
	got := FeaturesWithValues(input, map[string]any{"fast_mode": true})
	if len(got) != 1 || got[0].DefaultValue != true || input[0].DefaultValue != false {
		t.Fatalf("feature overlay mutated input or lost value: got=%#v input=%#v", got, input)
	}
}
