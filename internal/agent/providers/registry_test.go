package providers

import "testing"

func requireProviderSpec(t *testing.T, id string, config map[string]any) ProviderSpec {
	t.Helper()
	spec, _, err := ProviderSpecForLaunch(id, config)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestProviderRegistryDoesNotDefaultMissingSelection(t *testing.T) {
	for _, id := range []string{"", "  "} {
		if IsKnownProvider(id) || GetProviderSpec(id).Protocol != "" {
			t.Errorf("%q identified as a registered provider", id)
		}
		if _, _, _, err := ProviderCommandForLaunch(LaunchConfig{Provider: id, CommandOverride: "test"}); err == nil {
			t.Errorf("accepted launch without selection %q", id)
		}
	}
}

func TestProviderRegistryRejectsPiProbeForOverriddenAdapter(t *testing.T) {
	cfg := LaunchConfig{Provider: "pi", ProviderConfig: map[string]any{"extends": "acp", "command": []any{"peer", "stdio"}}}
	if _, err := PiCatalogLaunch(cfg); err == nil {
		t.Fatal("accepted ACP launcher for Pi catalog probe")
	}
}

func TestProviderRegistryOwnsItsCatalog(t *testing.T) {
	spec := GetProviderSpec("codex")
	args, mode, thinking := spec.DefaultArgs[0], spec.Modes[0].ID, spec.Models[0].ThinkingOptions[0].ID
	defer func() {
		spec.DefaultArgs[0], spec.Modes[0].ID, spec.Models[0].ThinkingOptions[0].ID = args, mode, thinking
	}()
	spec.DefaultArgs[0], spec.Modes[0].ID, spec.Models[0].ThinkingOptions[0].ID = "changed", "changed", "changed"
	fresh := GetProviderSpec("codex")
	if fresh.DefaultArgs[0] != args || fresh.Modes[0].ID != mode || fresh.Models[0].ThinkingOptions[0].ID != thinking {
		t.Fatal("a caller mutated the next session's command or catalog")
	}
}
