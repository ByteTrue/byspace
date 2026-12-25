package providers

import (
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Provider refresh policy follows the resolved runtime so derived native providers refresh on the
// same background schedule while generic ACP providers remain on demand.
func TestCatalogScopeFollowsResolvedProviderRuntime(t *testing.T) {
	for _, test := range []struct {
		id, extends string
		global      bool
	}{
		{"claude", "", true}, {"codex", "", true}, {"pi", "", false}, {"opencode", "", false},
		{"derived-codex", "codex", true}, {"derived-pi", "pi", false},
		{"custom-acp", "acp", false}, {"hoplite", "acp", false},
	} {
		t.Run(test.id, func(t *testing.T) {
			spec := ResolveProviderSpecWithConfig(test.id, map[string]any{"extends": test.extends})
			if got := spec.CatalogIsGlobal(); got != test.global {
				t.Fatalf("global scope = %v, want %v", got, test.global)
			}
		})
	}
	if (ProviderSpec{Protocol: "msp"}).CatalogIsGlobal() != true || (ProviderSpec{Protocol: "omp-rpc"}).CatalogIsGlobal() != false {
		t.Fatal("optional native catalog scopes differ from their provider contracts")
	}
}

func TestCatalogRefreshPolicyFollowsResolvedProviderRuntime(t *testing.T) {
	acp := ResolveProviderSpecWithConfig("custom-acp", map[string]any{"extends": "acp"})
	if acp.CatalogRefreshPolicy() != CatalogRefreshOnDemand {
		t.Fatalf("generic ACP refresh policy = %q, want on-demand", acp.CatalogRefresh)
	}

	derived := ResolveProviderSpecWithConfig("custom-codex", map[string]any{"extends": "codex"})
	if derived.CatalogRefreshPolicy() != CatalogRefreshBackground {
		t.Fatalf("native derived Provider unexpectedly uses on-demand discovery: %+v", derived)
	}
}

func TestBuiltinsStartEnabled(t *testing.T) {
	entries := BuildSnapshotEntries(nil, "", isolatedCatalogConfig(t, nil))
	byID := make(map[string]bool, len(entries))
	for _, entry := range entries {
		id, _ := entry["provider"].(string)
		enabled, _ := entry["enabled"].(bool)
		byID[id] = enabled
	}

	for _, spec := range BuiltinProviders() {
		enabled, present := byID[spec.ID]
		if !present {
			t.Fatalf("%s is missing from the catalog", spec.ID)
		}
		if !enabled {
			t.Fatalf("%s starts disabled; every built-in is on by default", spec.ID)
		}
	}
}

// An explicit user switch still wins over the default.
func TestExplicitDisableOverridesTheDefault(t *testing.T) {
	overrides := map[string]any{"pi": map[string]any{"enabled": false}}
	entries := BuildSnapshotEntries(nil, "", isolatedCatalogConfig(t, overrides))
	for _, entry := range entries {
		if entry["provider"] != "pi" {
			continue
		}
		if entry["enabled"] != false {
			t.Fatal("turning pi off in config did not disable it")
		}
		return
	}
	t.Fatal("pi is missing from the catalog")
}

// A ready provider's runtime catalog replaces the static spec list; a disabled one is not probed
// at all, because that would spawn a CLI the user switched off.
func TestSnapshotUsesDiscoveredModelsOnlyForReadyProviders(t *testing.T) {
	probed := make(map[string]bool)
	entries := BuildSnapshotEntries(func(providerID string) ProviderCatalog {
		probed[providerID] = true
		if providerID == "pi" {
			return ProviderCatalog{Models: []sdk.CatalogModel{{ID: "probe/one", Label: "Probe One", Provider: "pi"}}}
		}
		return ProviderCatalog{}
	}, mustTestExecutable(t), isolatedCatalogConfig(t, map[string]any{"codex": map[string]any{"enabled": false}}))

	if !probed["pi"] {
		t.Fatal("pi was not probed although its override makes it available")
	}
	if probed["codex"] {
		t.Fatal("codex was probed although the user switched it off")
	}

	for _, entry := range entries {
		if entry["provider"] != "pi" {
			continue
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		if len(models) != 1 || models[0].ID != "probe/one" {
			t.Fatalf("pi models = %+v, want the discovered catalog", models)
		}
		return
	}
	t.Fatal("pi is missing from the snapshot")
}

func TestClaudeDiscoveryFailureKeepsCuratedCatalogAndPublishesError(t *testing.T) {
	entries := BuildSnapshotEntries(func(providerID string) ProviderCatalog {
		if providerID == "claude" {
			return ProviderCatalog{
				Models:         ClaudeModelsWithSettingsVersion(nil, "2.1.321", map[string]struct{}{}),
				ModelsProvided: true,
				Error:          "Claude model discovery timed out",
			}
		}
		return ProviderCatalog{}
	}, "", isolatedCatalogConfig(t, map[string]any{"claude": map[string]any{"command": []any{mustTestExecutable(t)}}}))
	for _, entry := range entries {
		if entry["provider"] != "claude" {
			continue
		}
		if entry["status"] != "error" || entry["error"] != "Claude model discovery timed out" {
			t.Fatalf("Claude discovery error was not published: %#v", entry)
		}
		models, _ := entry["models"].([]sdk.CatalogModel)
		if len(models) == 0 {
			t.Fatalf("failed discovery discarded the curated catalog: %#v", entry)
		}
		for _, model := range models {
			if strings.HasPrefix(model.ID, "claude-mythos-") {
				t.Fatalf("curated fallback exposed an unverified model %q", model.ID)
			}
		}
		return
	}
	t.Fatal("Claude is missing from the snapshot")
}

func mustTestExecutable(t *testing.T) string {
	t.Helper()
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return path
}
