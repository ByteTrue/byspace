package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

func TestHostUsageRefreshRequiresManagementBeforeDispatch(t *testing.T) {
	for _, source := range []string{"omp", "muse", "antigravity", "agy", "work-omp", "work-muse", "work-agy"} {
		t.Run(source, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			marker := filepath.Join(t.TempDir(), "dispatched")
			srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{
				source: map[string]any{"command": []any{os.Args[0], "-test.run=^TestDeniedUsageFixture$", "--"}, "env": map[string]any{"BYSPACE_DENIED_USAGE_MARKER": marker}},
			}})
			sink := &recordingSink{}
			srv.SetSinkPermissions(sink, []string{"daemon.read"})
			srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": source, "refresh": true, "requestId": "denied"}))
			payload := responsePayload(t, sink)
			message, _ := payload["error"].(string)
			if payload["requestId"] != "denied" || payload["status"] != "error" || !strings.Contains(message, "Permission denied") {
				t.Fatalf("refresh must fail visibly: %+v", payload)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("refresh dispatched without management permission: %v", err)
			}
			sink = &recordingSink{}
			srv.SetSinkPermissions(sink, []string{"daemon.read"})
			srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": source, "requestId": "cached"}))
			if payload := responsePayload(t, sink); payload["requestId"] != "cached" || payload["providers"] == nil {
				t.Fatalf("cached reads remain allowed: %+v", payload)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Fatalf("cached read dispatched a native command: %v", err)
			}
		})
	}
}

func TestHostUsageUnknownAccountIsOpaqueAndHostLocal(t *testing.T) {
	entry := map[string]any{"command": []any{os.Args[0], "-test.run=^TestUnknownUsageFixture$", "--"}, "env": map[string]any{"BYSPACE_UNKNOWN_USAGE_FIXTURE": "1"}}
	read := func(srv *Server, refresh bool) string {
		t.Helper()
		sink := &recordingSink{}
		srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "omp", "refresh": refresh}))
		reports := responsePayload(t, sink)["providers"].([]any)
		return reports[0].(map[string]any)["accountId"].(string)
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": entry}})
	id := read(srv, true)
	scope, err := usageScope(providers.LaunchConfig{Provider: "omp", ProviderConfig: entry})
	if err != nil {
		t.Fatal(err)
	}
	if id == "" || id == scope {
		t.Fatalf("public identity must not expose the private launch scope: %q", id)
	}
	if again := read(srv, true); again != id {
		t.Fatalf("refresh changed opaque identity: %s -> %s", id, again)
	}
	other := newIsolatedTestServer(t, t.TempDir())
	other.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": entry}})
	if otherID := read(other, true); otherID == id {
		t.Fatalf("unidentified accounts on different hosts were conflated: %q", id)
	}
}

func TestUnknownUsageFixture(t *testing.T) {
	if os.Getenv("BYSPACE_UNKNOWN_USAGE_FIXTURE") == "1" {
		_, _ = os.Stdout.WriteString(`{"reports":[{"provider":"openai-codex","limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]}]}`)
		os.Exit(0)
	}
}

func TestHostUsageFindsAntigravityAndDerivedLaunches(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	entry := map[string]any{"extends": "acp", "command": []any{"never-run", "acp"}}
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{
		"agy":       entry,
		"work-agy":  map[string]any{"extends": "agy", "label": "Work Antigravity", "command": []any{"never-run", "acp"}},
		"work-omp":  map[string]any{"extends": "omp"},
		"work-muse": map[string]any{"extends": "muse"},
	}})
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request"}))
	found := map[string]string{}
	for _, raw := range responsePayload(t, sink)["providers"].([]any) {
		report := raw.(map[string]any)
		found[report["sourceId"].(string)] = report["status"].(string)
	}
	for _, id := range []string{"antigravity", "work-agy", "work-omp", "work-muse"} {
		if found[id] != "not_fetched" {
			t.Fatalf("configured source %s unavailable: %+v", id, found)
		}
	}
	sink = &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "agy"}))
	reports := responsePayload(t, sink)["providers"].([]any)
	if len(reports) != 1 || reports[0].(map[string]any)["sourceId"] != "antigravity" {
		t.Fatalf("agy must address the Antigravity source: %+v", reports)
	}
}

func TestHostUsageNewestRefreshWins(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": map[string]any{}}})
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
		calls++
		plan := "new"
		if calls == 1 {
			close(started)
			<-release
			plan = "old"
		}
		return []providers.AccountUsage{{Status: "available", PlanLabel: &plan, Windows: []providers.AccountUsageWindow{}}}, nil
	}
	first := &recordingSink{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleSessionMessage(t.Context(), first, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "omp", "refresh": true}))
	}()
	<-started
	second := &recordingSink{}
	srv.handleSessionMessage(t.Context(), second, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "omp", "refresh": true}))
	close(release)
	<-done
	for _, sink := range []*recordingSink{first, second} {
		report := responsePayload(t, sink)["providers"].([]any)[0].(map[string]any)
		if report["planLabel"] != "new" {
			t.Fatalf("superseded refresh escaped onto the wire: %+v", report)
		}
	}
}

func TestHostUsageConfigChangeDiscardsInFlightReport(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": map[string]any{}}})
	started, release := make(chan struct{}), make(chan struct{})
	srv.fetchAccountUsageReports = func(context.Context, providers.LaunchConfig) ([]providers.AccountUsage, error) {
		close(started)
		<-release
		return []providers.AccountUsage{{Status: "available", AccountID: "old-account", Windows: []providers.AccountUsageWindow{}}}, nil
	}
	sink := &recordingSink{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "omp", "refresh": true}))
	}()
	<-started
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": map[string]any{"command": []any{"new-account-must-not-run"}}}})
	close(release)
	<-done
	report := responsePayload(t, sink)["providers"].([]any)[0].(map[string]any)
	if report["status"] != "not_fetched" || report["accountId"] != nil || report["lastSuccessful"] != nil {
		t.Fatalf("old launch returned after configuration changed: %+v", report)
	}
}

func TestDeniedUsageFixture(t *testing.T) {
	if marker := os.Getenv("BYSPACE_DENIED_USAGE_MARKER"); marker != "" {
		_ = os.WriteFile(marker, []byte("dispatched"), 0600)
		os.Exit(0)
	}
}
