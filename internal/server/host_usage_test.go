package server

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHostUsageListsRegisteredSourcesWithoutLaunchingProviders(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	// An unrelated configured native source must never be launched by a list.
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{
		"omp": map[string]any{"command": []any{"must-not-run-usage-fixture"}},
	}})
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "requestId": "sources"}))
	payload := responsePayload(t, sink)
	reports := payload["providers"].([]any)
	want := map[string]string{"claude": "unsupported", "codex": "missing", "copilot": "unsupported", "cursor": "unsupported", "grok": "unsupported", "kimi": "unsupported", "minimax": "unsupported", "omp": "not_fetched", "opencode-go": "unsupported", "openrouter-host": "unsupported", "zai": "unsupported", "antigravity": "missing", "muse": "missing"}
	if len(reports) != len(want) {
		t.Fatalf("registered sources = %d, want %d: %+v", len(reports), len(want), reports)
	}
	for _, raw := range reports {
		report := raw.(map[string]any)
		id := report["sourceId"].(string)
		if report["status"] != want[id] || report["hostId"] != srv.ServerID() {
			t.Fatalf("source %s = %+v, want status %s on this host", id, report, want[id])
		}
		delete(want, id)
	}
	if len(want) != 0 {
		t.Fatalf("missing sources: %+v", want)
	}
}

func TestHostUsageNativeFixture(t *testing.T) {
	if os.Getenv("BYSPACE_HOST_USAGE_FIXTURE") != "1" {
		return
	}
	if _, err := os.Stat(os.Getenv("BYSPACE_HOST_USAGE_FAIL_FILE")); err == nil {
		os.Exit(7)
	}
	_, _ = os.Stdout.WriteString(`{"reports":[{"provider":"openai-codex","metadata":{"accountId":"alice","email":"alice@example.test"},"limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]},{"provider":"openai-codex","metadata":{"accountId":"bob","email":"bob@example.test"},"limits":[{"id":"weekly","amount":{"usedFraction":0.75}}]}]}`)
	os.Exit(0)
}

func TestHostUsageRefreshIsScopedAndRetainsAccountReports(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	failFile := filepath.Join(t.TempDir(), "fail")
	entry := map[string]any{"command": []any{os.Args[0], "-test.run=^TestHostUsageNativeFixture$", "--"}, "env": map[string]any{"BYSPACE_HOST_USAGE_FIXTURE": "1", "BYSPACE_HOST_USAGE_FAIL_FILE": failFile}}
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": entry, "muse": map[string]any{"command": []any{"unrelated-muse-must-not-launch"}}}})
	sink := &recordingSink{}
	srv.SetSinkPermissions(sink, []string{"daemon.read", "daemon.manage"})
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "omp", "refresh": true, "requestId": "explicit"}))
	payload := responsePayload(t, sink)
	reports := payload["providers"].([]any)
	if len(reports) != 2 {
		t.Fatalf("accounts = %+v", reports)
	}
	if reports[0].(map[string]any)["accountLabel"] != "openai-codex · alice@example.test" || reports[1].(map[string]any)["accountLabel"] != "openai-codex · bob@example.test" {
		t.Fatalf("accounts = %+v", reports)
	}
	if err := os.WriteFile(failFile, []byte("fail"), 0600); err != nil {
		t.Fatal(err)
	}
	failed := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(failed) != 2 {
		t.Fatalf("failed = %+v", failed)
	}
	for i, report := range failed {
		if report.Status != "error" || report.LastSuccessful == nil || report.AccountLabel != reports[i].(map[string]any)["accountLabel"] {
			t.Fatalf("lost account last good = %+v", report)
		}
	}
	cached := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(cached) != 2 || cached[0].Status != "error" {
		t.Fatalf("failure must stay visible: %+v", cached)
	}
	entry["command"] = []any{"another-account-launch-must-not-run"}
	srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{"omp": entry}})
	changed := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(changed) != 1 || changed[0].Status != "not_fetched" || changed[0].LastSuccessful != nil {
		t.Fatalf("cross-launch last good = %+v", changed)
	}
	otherHost := newIsolatedTestServer(t, t.TempDir())
	if got := otherHost.providerAccountUsage(t.Context(), "omp", false); got[0].Status != "missing" || got[0].LastSuccessful != nil {
		t.Fatalf("cross-host report = %+v", got)
	}
}
