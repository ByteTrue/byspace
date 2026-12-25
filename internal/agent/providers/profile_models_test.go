package providers

import (
	"os"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func modelIDs(models []sdk.CatalogModel) []string {
	out := make([]string, 0, len(models))
	for _, model := range models {
		out = append(out, model.ID)
	}
	return out
}

func TestMergeProviderModelsReplacesCatalog(t *testing.T) {
	cfg := map[string]any{
		"models": []any{
			map[string]any{"id": "profile-model", "label": "Profile model", "isDefault": true},
		},
	}
	runtimeModels := []sdk.CatalogModel{{ID: "probed", Label: "Probed", Provider: "pi"}}

	merged := MergeProviderModels("diagnostic", cfg, runtimeModels)

	// A non-empty `models` list replaces the catalog outright, as provider-registry.ts does. It has to:
	// the point of the list is a provider whose models the user fixed, often before its CLI exists.
	if len(merged) != 1 || merged[0].ID != "profile-model" {
		t.Fatalf("merged models = %v, want only the profile model", modelIDs(merged))
	}
	if merged[0].Provider != "diagnostic" {
		t.Fatalf("provider = %q, want the override id", merged[0].Provider)
	}
	if !merged[0].IsDefault {
		t.Fatalf("profile model lost its default flag: %+v", merged[0])
	}
}

func TestMergeProviderModelsKeepsRuntimeCatalogWithoutProfileModels(t *testing.T) {
	cfg := map[string]any{
		"additionalModels": []any{map[string]any{"id": "extra", "label": "Extra"}},
	}
	runtimeModels := []sdk.CatalogModel{{ID: "probed", Label: "Probed", Provider: "pi", IsDefault: true}}

	merged := MergeProviderModels("pi-custom", cfg, runtimeModels)

	if got := modelIDs(merged); len(got) != 2 || got[0] != "probed" || got[1] != "extra" {
		t.Fatalf("merged models = %v, want [probed extra]", got)
	}
	// An addition that is not marked default must not unset the catalog's default; unsetting it left the
	// picker with no default row and the composer with no model to prefill.
	if !merged[0].IsDefault {
		t.Fatalf("runtime default was dropped: %+v", merged[0])
	}
}

func TestMergeProviderModelsDemotesOtherDefaults(t *testing.T) {
	cfg := map[string]any{
		"additionalModels": []any{map[string]any{"id": "extra", "label": "Extra", "isDefault": true}},
	}
	runtimeModels := []sdk.CatalogModel{{ID: "probed", Label: "Probed", IsDefault: true}}

	merged := MergeProviderModels("pi", cfg, runtimeModels)

	if len(merged) != 2 {
		t.Fatalf("merged = %v", modelIDs(merged))
	}
	// Two models claiming to be the default is not a state the picker can render.
	if merged[0].IsDefault {
		t.Fatalf("runtime default was not demoted: %+v", merged[0])
	}
	if !merged[1].IsDefault {
		t.Fatalf("declared default was not applied: %+v", merged[1])
	}
}

func TestMergeProviderModelsReenablesHiddenModel(t *testing.T) {
	cfg := map[string]any{
		"additionalModels": []any{map[string]any{"id": "hidden", "label": "Hidden again"}},
	}
	runtimeModels := []sdk.CatalogModel{{ID: "hidden", Label: "Hidden", IsSelectable: false}}

	merged := MergeProviderModels("pi", cfg, runtimeModels)

	// Naming a model in `additionalModels` is how a compatibility entry that was hidden becomes
	// selectable again; the addition carries no isSelectable of its own.
	if len(merged) != 1 || !merged[0].IsSelectable {
		t.Fatalf("hidden model was not re-enabled: %+v", merged)
	}
}

func TestResolveProviderSpecWithConfigInheritsExtends(t *testing.T) {
	cfg := map[string]any{"extends": "pi", "label": "Diagnostic", "command": []any{"node", "/tmp/fake-pi.mjs"}}

	spec := ResolveProviderSpecWithConfig("diagnostic", cfg)

	// Inheriting the base runtime is what makes a pi profile speak pi's RPC; the generic ACP fallback
	// launched the wrong protocol, so the profile's models existed but no agent could start.
	if spec.Protocol != "pi-rpc" {
		t.Fatalf("protocol = %q, want pi-rpc", spec.Protocol)
	}
	if spec.Label != "Diagnostic" {
		t.Fatalf("label = %q", spec.Label)
	}
	if spec.Binary != "node" {
		t.Fatalf("binary = %q, want the configured interpreter", spec.Binary)
	}
}

func TestConfiguredOMPAndMuseKeepTheirNativeProtocols(t *testing.T) {
	for _, tc := range []struct {
		name     string
		id       string
		protocol sdk.Protocol
		command  []string
		defaults []string
	}{
		{name: "omp", id: "omp", protocol: "omp-rpc", command: []string{"omp"}, defaults: []string{"--mode", "rpc-ui"}},
		{name: "omp explicit rpc-ui", id: "omp", protocol: "omp-rpc", command: []string{"omp", "--mode", "rpc-ui"}, defaults: []string{"--mode", "rpc-ui"}},
		{name: "omp explicit legacy suffix", id: "omp", protocol: "omp-rpc", command: []string{"omp", "--mode", "rpc"}, defaults: []string{"--mode", "rpc-ui"}},
		{name: "omp explicit legacy equals", id: "omp", protocol: "omp-rpc", command: []string{"omp", "--mode=rpc"}, defaults: []string{"--mode", "rpc-ui"}},
		{name: "muse", id: "muse", protocol: "msp", command: []string{"muse"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := map[string]any{"extends": tc.id, "label": tc.id, "command": tc.command}
			spec, argv, err := ProviderSpecForLaunch(tc.id, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if spec.Protocol != tc.protocol || spec.Binary != tc.id {
				t.Fatalf("spec=%+v", spec)
			}
			if !slices.Equal(argv, tc.command) {
				t.Fatalf("argv=%v, want exact configured command %v", argv, tc.command)
			}
			if !slices.Equal(spec.DefaultArgs, tc.defaults) {
				t.Fatalf("default args=%v, want %v", spec.DefaultArgs, tc.defaults)
			}
		})
	}
}

func TestResolveProviderSpecWithConfigACPKeepsGenericTransport(t *testing.T) {
	cfg := map[string]any{"extends": "acp", "command": []any{"my-agent", "--acp"}}

	spec := ResolveProviderSpecWithConfig("my-agent", cfg)

	if spec.Protocol != "acp" {
		t.Fatalf("protocol = %q, want acp", spec.Protocol)
	}
}

// An ACP agent's command names the exact argv that starts its stdio server. The generic spec
// defaults to `--acp`, which is wrong for an agent whose ACP mode is a subcommand (`hermes acp`)
// or whose launcher is a package runner (`npx -y pkg --acp`). The configured tail must replace
// the default, or the agent starts with the wrong arguments and never answers initialize.
func TestResolveProviderSpecWithConfigACPUsesCommandTail(t *testing.T) {
	cases := []struct {
		name    string
		command []any
		want    []string
	}{
		{"subcommand", []any{"hermes", "acp"}, []string{"acp"}},
		{"package runner", []any{"npx", "-y", "@google/gemini-cli", "--acp"}, []string{"-y", "@google/gemini-cli", "--acp"}},
		{"binary only", []any{"cursor-agent"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := map[string]any{"extends": "acp", "command": tc.command}
			spec := ResolveProviderSpecWithConfig("my-agent", cfg)
			if len(spec.DefaultArgs) != len(tc.want) {
				t.Fatalf("DefaultArgs = %v, want %v", spec.DefaultArgs, tc.want)
			}
			for i, arg := range tc.want {
				if spec.DefaultArgs[i] != arg {
					t.Fatalf("DefaultArgs = %v, want %v", spec.DefaultArgs, tc.want)
				}
			}
		})
	}
}

func TestBuildSnapshotEntriesPreservesCustomDiscoveryError(t *testing.T) {
	exe, _ := os.Executable()
	entries := BuildSnapshotEntries(func(id string) ProviderCatalog {
		if id == "broken" {
			return ProviderCatalog{Error: "initialize failed"}
		}
		return ProviderCatalog{}
	}, "", isolatedCatalogConfig(t, map[string]any{"broken": map[string]any{"extends": "acp", "command": []any{exe}, "enabled": true}}))
	for _, entry := range entries {
		if entry["provider"] == "broken" {
			if entry["status"] != "error" || entry["error"] != "initialize failed" {
				t.Fatalf("entry=%#v", entry)
			}
			return
		}
	}
	t.Fatal("broken provider entry missing")
}
func TestBuildSnapshotEntriesDiscoversConfiguredOMPModels(t *testing.T) {
	exe, _ := os.Executable()
	constProviderConfig := map[string]any{"providers": map[string]any{"byomp": map[string]any{"extends": "omp", "command": []any{exe}, "enabled": true}}}
	entries := BuildSnapshotEntries(func(id string) ProviderCatalog {
		if id == "byomp" {
			return ProviderCatalog{Models: []sdk.CatalogModel{{ID: "openai/gpt-5", Label: "GPT-5", Provider: "byomp", IsSelectable: true}}, ModelsProvided: true}
		}
		return ProviderCatalog{}
	}, "", isolatedCatalogConfig(t, constProviderConfig["providers"].(map[string]any)))
	for _, entry := range entries {
		if entry["provider"] == "byomp" {
			models, _ := entry["models"].([]sdk.CatalogModel)
			if len(models) != 1 || models[0].ID != "openai/gpt-5" {
				t.Fatalf("entry=%#v", entry)
			}
			return
		}
	}
	t.Fatal("configured OMP entry missing")
}

func TestProviderSpecForLaunchKeepsCommandTail(t *testing.T) {
	cfg := map[string]any{"extends": "pi", "command": []any{"node", "/tmp/fake-pi.mjs"}}

	_, argv, commandErr := ProviderSpecForLaunch("diagnostic", cfg)
	if commandErr != nil {
		t.Fatal(commandErr)
	}

	// Only the interpreter was kept before, so the provider started `node` with pi's flags and exited.
	if len(argv) != 2 || argv[1] != "/tmp/fake-pi.mjs" {
		t.Fatalf("argv = %v, want the interpreter plus the script", argv)
	}
}

func TestResolveProviderLaunchUsesAliasProtocolAndConfiguredCommand(t *testing.T) {
	spec, command, argv, commandErr := resolveProviderLaunch(LaunchConfig{
		Provider: "codex-alias",
		ProviderConfig: map[string]any{
			"extends": "codex",
			"command": []any{"node", "/tmp/fake-codex.mjs"},
		},
	})
	if commandErr != nil {
		t.Fatal(commandErr)
	}
	if spec.Protocol != "codex-rpc" || len(argv) != 2 || argv[0] != "node" || argv[1] != "/tmp/fake-codex.mjs" {
		t.Fatalf("protocol=%q command=%q argv=%v", spec.Protocol, command, argv)
	}
}

func TestIsConfiguredProvider(t *testing.T) {
	cfg := map[string]any{"providers": map[string]any{"diagnostic": map[string]any{"extends": "pi"}}}

	if !IsConfiguredProvider(cfg, "diagnostic") {
		t.Fatal("configured provider was not reported")
	}
	if IsConfiguredProvider(cfg, "pi") {
		t.Fatal("built-in provider reported as configured")
	}
	if IsConfiguredProvider(nil, "diagnostic") {
		t.Fatal("nil config reported a provider")
	}
}

func TestBuildSnapshotEntriesDiscoversPiDerivedProviderByItsOwnID(t *testing.T) {
	exe, _ := os.Executable()
	derived := map[string]any{"extends": "pi", "command": []any{exe, "--profile", "work"}}
	called := ""
	entries := BuildSnapshotEntries(func(id string) ProviderCatalog {
		called = id
		return ProviderCatalog{Models: []sdk.CatalogModel{{ID: "custom/model", Label: "Custom", Provider: id}}, ModelsProvided: true}
	}, "", isolatedCatalogConfig(t, map[string]any{"work-pi": derived}))
	if called != "work-pi" {
		t.Fatalf("discovery requested %q, want configured derived Provider work-pi", called)
	}
	for _, entry := range entries {
		if entry["provider"] == "work-pi" {
			models, _ := entry["models"].([]sdk.CatalogModel)
			if len(models) != 1 || models[0].ID != "custom/model" {
				t.Fatalf("derived entry=%#v", entry)
			}
			return
		}
	}
	t.Fatal("derived Provider entry missing")
}
