package providerfixture

import (
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil"
)

// Configure excludes ambient native providers from an ordinary fixture. Explicit
// provider entries and a supplied Pi executable remain owned by the caller.
// Use a disposable home; this helper persists the fixture's normal daemon config.
func Configure(t *testing.T, homeDir, piCommand string) string {
	t.Helper()
	testutil.IsolateAmbientEnv(t)
	st := store.New(homeDir)
	cfg := st.LoadDaemonConfig()
	entries, _ := cfg["providers"].(map[string]any)
	if entries == nil {
		entries = make(map[string]any)
	}
	for _, spec := range providers.BuiltinProviders() {
		missing := filepath.Join(homeDir, "uninstalled-providers", spec.ID)
		if raw, explicit := entries[spec.ID]; explicit {
			entry, _ := raw.(map[string]any)
			// Pi is also probed outside the provider snapshot. Keep that direct
			// probe isolated when reconstructing a home whose Pi is disabled.
			if spec.ID == "pi" && piCommand == "" && entry["enabled"] == false {
				piCommand = missing
			}
			continue
		}
		entry := map[string]any{"enabled": false, "command": []any{missing}}
		if spec.ID == "pi" {
			if piCommand != "" {
				entry = map[string]any{"command": []any{piCommand}}
			} else {
				piCommand = missing
			}
		}
		entries[spec.ID] = entry
	}
	// Persist a patch, not the flattened config: that view also carries the raw
	// agents block, which would become a stale daemon.agents shadow of later edits.
	if _, err := st.SaveDaemonConfigChecked(map[string]any{"providers": entries}); err != nil {
		t.Fatal(err)
	}
	return piCommand
}
