package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostUsageAntigravityACPPreset(t *testing.T) {
	for _, provider := range []string{"agy", "antigravity"} {
		t.Run(provider, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			marker := filepath.Join(t.TempDir(), "usage-calls")
			// Same shape as the catalog preset, with only its executable replaced.
			command := []any{os.Args[0], "-test.run=^TestHostUsagePresetFixture$", "--", "acp"}
			if len(command) == 0 || command[0] == "" {
				t.Fatal("the controlled executable must be nonempty before saving config")
			}
			entry := map[string]any{
				"extends": "acp", "label": "Antigravity", "command": command,
				"env": map[string]any{"BYSPACE_PRESET_USAGE_MARKER": marker},
			}
			srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{provider: entry}})
			read := func(source string, refresh bool, permissions []string) map[string]any {
				t.Helper()
				sink := &recordingSink{}
				srv.SetSinkPermissions(sink, permissions)
				srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
					"type": "provider.usage.list.request", "sourceId": source, "refresh": refresh,
				}))
				return responsePayload(t, sink)
			}
			assertReport := func(payload map[string]any, status string) {
				t.Helper()
				reports := payload["providers"].([]any)
				if len(reports) != 1 {
					t.Fatalf("alias duplicated reports: %+v", reports)
				}
				report := reports[0].(map[string]any)
				if report["sourceId"] != "antigravity" || report["status"] != status {
					t.Fatalf("preset report = %+v, want %s", report, status)
				}
			}
			assertCalls := func(want string) {
				t.Helper()
				calls, err := os.ReadFile(marker)
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				if string(calls) != want {
					t.Fatalf("native usage calls = %q, want %q", calls, want)
				}
			}
			reader := []string{"daemon.read"}
			manager := []string{"daemon.read", "daemon.manage"}
			assertReport(read(provider, false, reader), "not_fetched")
			denied := read(provider, true, reader)
			if denied["status"] != "error" || !strings.Contains(denied["error"].(string), "Permission denied") {
				t.Fatalf("explicit refresh bypassed management permission: %+v", denied)
			}
			assertCalls("")
			assertReport(read(provider, true, manager), "available")
			assertReport(read("antigravity", false, reader), "available")
			assertReport(read(provider, false, reader), "available")
			assertCalls("usage\n")
			entry["enabled"] = false
			srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{provider: entry}})
			assertReport(read(provider, true, manager), "missing")
			assertCalls("usage\n")
		})
	}
}

func TestHostUsagePresetFixture(t *testing.T) {
	marker := os.Getenv("BYSPACE_PRESET_USAGE_MARKER")
	if marker == "" {
		return
	}
	if !strings.HasSuffix(strings.Join(os.Args, " "), "-- -p /usage --output-format json") {
		os.Exit(9)
	}
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(10)
	}
	_, _ = file.WriteString("usage\n")
	_ = file.Close()
	_, _ = os.Stdout.WriteString(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Claude models","buckets":[{"id":"weekly","name":"Weekly Remaining","remaining_fraction":0.6}]}]}}}`)
	os.Exit(0)
}
