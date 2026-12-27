package providers

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Keep default-enabled semantics under test while giving unrelated native providers
// literal missing executables. Clearing PATH alone still searches standard install dirs.
func isolatedCatalogConfig(t *testing.T, overrides map[string]any) map[string]any {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("PI_ACP_PI_COMMAND", "")
	missing := filepath.Join(t.TempDir(), "missing-provider")
	config := make(map[string]any)
	for _, spec := range BuiltinProviders() {
		config[spec.ID] = map[string]any{"command": []any{missing}}
	}
	for id, raw := range overrides {
		entry := map[string]any{"command": []any{missing}}
		for key, value := range raw.(map[string]any) {
			entry[key] = value
		}
		config[id] = entry
	}
	for id := range config {
		t.Setenv(strings.ToUpper(strings.ReplaceAll(id, "-", "_"))+"_COMMAND", "")
	}
	return config
}

func TestCatalogUnitFixturesDoNotProbeAmbientProviders(t *testing.T) {
	dir, marker, _ := catalogAvailabilityFixture(t)
	for _, id := range []string{"claude", "codex", "opencode", "pi"} {
		name := id
		if runtime.GOOS == "windows" {
			name += ".cmd"
		}
		t.Setenv(strings.ToUpper(id)+"_COMMAND", filepath.Join(dir, name))
	}
	for name, run := range map[string]func(*testing.T){
		"builtins":      TestBuiltinProvidersCatalog,
		"defaults":      TestBuiltinsStartEnabled,
		"disable":       TestExplicitDisableOverridesTheDefault,
		"discovery":     TestSnapshotUsesDiscoveredModelsOnlyForReadyProviders,
		"claude error":  TestClaudeDiscoveryFailureKeepsCuratedCatalogAndPublishesError,
		"acp error":     TestBuildSnapshotEntriesReportsCustomACPCatalogErrors,
		"acp ready":     TestBuildSnapshotEntriesACPRuntimeCatalogOnlyForReadyProviders,
		"acp merge":     TestBuildSnapshotEntriesACPModelOverridesMergeOnce,
		"acp empty":     TestBuildSnapshotEntriesACPEmptyProbeKeepsFallback,
		"toggle":        TestScriptedProviderRespectsTheEnabledSwitch,
		"once":          TestScriptedProviderAppearsOnce,
		"custom status": TestCustomProviderStatusProbesItsConfiguredCommand,
		"unavailable":   TestUnavailableProvidersCarryNoCatalog,
		"derived error": TestBuildSnapshotEntriesPreservesCustomDiscoveryError,
		"omp":           TestBuildSnapshotEntriesDiscoversConfiguredOMPModels,
		"pi derived":    TestBuildSnapshotEntriesDiscoversPiDerivedProviderByItsOwnID,
		"gateway":       TestClaudeGatewayProfileUsesItsOwnPicker,
	} {
		t.Run(name, run)
	}
	if data, err := os.ReadFile(marker); !os.IsNotExist(err) {
		t.Fatalf("unit catalog fixture probed an ambient command: %q (%v)", data, err)
	}
}
