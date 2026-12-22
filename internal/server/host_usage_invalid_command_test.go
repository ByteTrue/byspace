package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/testutil/providerfixture"
)

func TestHostUsagePersistedMalformedCommandNeverDispatches(t *testing.T) {
	assertNoLaunch := providerfixture.InstallSentinels(t)
	defer assertNoLaunch()
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	defer srv.Close()
	calls := 0
	srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
		calls++
		return []providers.AccountUsage{{Status: "available", AccountID: "old-account", Windows: []providers.AccountUsageWindow{}}}, nil
	}
	path := filepath.Join(home, "config.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk map[string]any
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatal(err)
	}
	configured := disk["agents"].(map[string]any)["providers"].(map[string]any)
	sentinel := os.Getenv("PI_COMMAND")
	persist := func(id string, command any) {
		t.Helper()
		entry := map[string]any{"command": command, "enabled": true}
		if id == "agy" || id == "antigravity" {
			entry["extends"] = "acp"
		}
		configured[id] = entry
		raw, err := json.Marshal(disk)
		if err != nil {
			t.Fatal(err)
		}
		// Simulate an already persisted hand edit, bypassing the RPC write validator.
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string, refresh bool) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
			"type": "provider.usage.list.request", "sourceId": id, "refresh": refresh,
		}))
		reports := responsePayload(t, sink)["providers"].([]any)
		if len(reports) != 1 {
			t.Fatalf("expected one %s report, got %+v", id, reports)
		}
		return reports[0].(map[string]any)
	}
	for _, id := range []string{"omp", "muse", "agy", "antigravity"} {
		t.Setenv(strings.ToUpper(id)+"_COMMAND", sentinel)
		persist(id, []any{sentinel, "acp"})
		if report := read(id, true); report["status"] != "available" {
			t.Fatalf("warm cached report: %+v", report)
		}
		before := calls
		for _, command := range []any{[]any{}, []any{sentinel, "private-argument", ""}, []any{sentinel, 3}, " ", false} {
			persist(id, command)
			for _, refresh := range []bool{false, true} {
				report := read(id, refresh)
				message, _ := report["error"].(string)
				if report["status"] != "error" || !strings.Contains(message, "providers."+id+".command") || strings.Contains(message, "private-argument") || report["lastSuccessful"] != nil || report["accountId"] != nil {
					t.Fatalf("persisted malformed command must replace the old account with a safe error: %+v", report)
				}
			}
			if calls != before {
				t.Fatalf("malformed command reached the native usage reader: %d -> %d", before, calls)
			}
		}
		delete(configured, id)
	}
}
