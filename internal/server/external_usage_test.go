package server

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type externalUsagePeer struct {
	t      *testing.T
	calls  []string
	body   string
	status int
	host   string
}

func (p *externalUsagePeer) RoundTrip(r *http.Request) (*http.Response, error) {
	p.t.Helper()
	host := p.host
	if host == "" {
		host = "openrouter.ai"
	}
	if r.URL.Host != host || r.Method != "GET" {
		p.t.Fatal("unapproved usage request")
	}
	p.calls = append(p.calls, r.URL.Path)
	return &http.Response{StatusCode: p.status, Body: io.NopCloser(strings.NewReader(p.body)), Header: make(http.Header), Request: r}, nil
}
func newExternalUsageFixture(t *testing.T, peer http.RoundTripper) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), UsageTransport: peer, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}
func externalUsageEntry(t *testing.T, meter string) map[string]any {
	t.Helper()
	file := filepath.Join(t.TempDir(), "dedicated-key")
	if err := os.WriteFile(file, []byte("fixture-dedicated-key"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || !filepath.IsAbs(file) || !info.Mode().IsRegular() {
		t.Fatal("invalid credential fixture")
	}
	return map[string]any{"enabled": true, "source": "openrouter-host", "meter": meter, "region": "global", "credentialFile": file, "revision": "fixture-1", "label": "Work " + meter}
}
func usageRPC(t *testing.T, srv *Server, source string, refresh bool, permissions ...string) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	srv.SetSinkPermissions(sink, permissions)
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": source, "refresh": refresh, "requestId": "scoped"}))
	return responsePayload(t, sink)
}
func TestExternalHostUsageSharedWireFixtures(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "web", "src", "provider-settings", "testdata", "authorized-usage.json"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixtures []struct {
		Name, Source, Meter, Region string
		Upstream                    json.RawMessage
		Report                      map[string]any
	}
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range fixtures {
		t.Run(fixture.Name, func(t *testing.T) {
			peer := &externalUsagePeer{t: t, status: 200, body: string(fixture.Upstream)}
			// Only this controlled transport sees the approved fixed URL; no sockets or accounts.
			peerHost := "openrouter.ai"
			if fixture.Source == "minimax" {
				peerHost = "api.minimax.cn"
			}
			peer.host = peerHost
			srv := newExternalUsageFixture(t, peer)
			entry := externalUsageEntry(t, fixture.Meter)
			entry["source"] = fixture.Source
			entry["region"] = fixture.Region
			_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": map[string]any{fixture.Name: entry}})
			if err != nil {
				t.Fatal(err)
			}
			payload := usageRPC(t, srv, "usage:"+fixture.Name, true, "daemon.read", "daemon.manage")
			report := payload["providers"].([]any)[0].(map[string]any)
			for _, field := range []string{"providerId", "status", "planLabel", "windows", "balances", "accountLabel"} {
				if !reflect.DeepEqual(report[field], fixture.Report[field]) {
					t.Fatalf("native wire %s mismatch: got %+v want %+v", field, report[field], fixture.Report[field])
				}
			}
		})
	}
}

func TestExternalHostUsageOptInScopeAndCachedRead(t *testing.T) {
	peer := &externalUsagePeer{t: t, status: 200, body: `{"data":{"usage_daily":0,"usage_weekly":1.25,"usage_monthly":5.5}}`}
	srv := newExternalUsageFixture(t, peer)
	key, credits := externalUsageEntry(t, "key"), externalUsageEntry(t, "credits")
	config := map[string]any{"usageIntegrations": map[string]any{"work-key": key, "billing": credits}}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	read := func(id string, refresh bool) map[string]any {
		payload := usageRPC(t, srv, id, refresh, "daemon.read", "daemon.manage")
		reports, ok := payload["providers"].([]any)
		if !ok || len(reports) != 1 {
			t.Fatalf("expected one selected integration: %+v", payload)
		}
		return reports[0].(map[string]any)
	}
	if report := read("usage:work-key", false); report["status"] != "not_fetched" {
		t.Fatalf("not fetched: %+v", report)
	}
	denied := usageRPC(t, srv, "usage:work-key", true, "daemon.read")
	if denied["status"] != "error" || len(peer.calls) != 0 {
		t.Fatal("read-only principal dispatched external usage")
	}
	report := read("usage:work-key", true)
	if report["status"] != "available" || report["accountLabel"] != "Work key" || len(report["balances"].([]any)) != 3 || len(peer.calls) != 1 || peer.calls[0] != "/api/v1/key" {
		t.Fatalf("scoped report: %+v", report)
	}
	id := report["accountId"]
	if report = read("usage:billing", false); report["status"] != "not_fetched" {
		t.Fatal("separate meter inherited another account")
	}
	_ = usageRPC(t, srv, "", true, "daemon.read", "daemon.manage")
	if cached := read("usage:work-key", false); cached["accountId"] != id || cached["status"] != "available" || len(peer.calls) != 1 {
		t.Fatal("cached list dispatched transport or changed identity")
	}
	// A config revision change clears the previous account without reading the key.
	key["revision"] = "fixture-2"
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	if changed := read("usage:work-key", false); changed["status"] != "not_fetched" || changed["lastSuccessful"] != nil || changed["accountId"] == id {
		t.Fatalf("cross-revision cache: %+v", changed)
	}
	if len(peer.calls) != 1 {
		t.Fatal("configuration listing dispatched external usage")
	}
}

func TestExternalHostUsageInvalidConfigInvalidatesCachedAccount(t *testing.T) {
	peer := &externalUsagePeer{t: t, status: 200, body: `{"data":{"total_credits":10,"total_usage":2}}`}
	srv := newExternalUsageFixture(t, peer)
	entry := externalUsageEntry(t, "credits")
	config := map[string]any{"usageIntegrations": map[string]any{"billing": entry}}
	save := func() {
		t.Helper()
		if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
			t.Fatal(err)
		}
	}
	read := func(refresh bool) map[string]any {
		t.Helper()
		payload := usageRPC(t, srv, "usage:billing", refresh, "daemon.read", "daemon.manage")
		return payload["providers"].([]any)[0].(map[string]any)
	}
	save()
	if read(true)["status"] != "available" {
		t.Fatal("fixture not warm")
	}
	entry["region"] = "unapproved"
	save()
	if bad := read(false); bad["status"] != "error" || bad["lastSuccessful"] != nil {
		t.Fatal("invalid region returned stale account")
	}
	entry["region"] = "global"
	save()
	if restored := read(false); restored["status"] != "not_fetched" {
		t.Fatalf("invalid config left cached account: %+v", restored)
	}
	if len(peer.calls) != 1 {
		t.Fatal("invalid config caused transport request")
	}
	// Observing removal must not allow the same entry to resurrect a cached account.
	if read(true)["status"] != "available" {
		t.Fatal("fixture not warm after restoring config")
	}
	delete(config, "usageIntegrations")
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": nil}); err != nil {
		t.Fatal(err)
	}
	_ = usageRPC(t, srv, "", false, "daemon.read")
	config["usageIntegrations"] = map[string]any{"billing": entry}
	save()
	if restored := read(false); restored["status"] != "not_fetched" {
		t.Fatal("removed integration resurrected an old cached account")
	}
}

func TestExternalHostUsageMissingFileAndUnsupportedFailClosed(t *testing.T) {
	peer := &externalUsagePeer{t: t, status: 200, body: `{"private":"must-not-appear"}`}
	srv := newExternalUsageFixture(t, peer)
	entry := externalUsageEntry(t, "key")
	path := entry["credentialFile"].(string)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": map[string]any{"absent": entry}})
	if err != nil {
		t.Fatal(err)
	}
	cached := usageRPC(t, srv, "usage:absent", false, "daemon.read")
	if cached["providers"].([]any)[0].(map[string]any)["status"] != "not_fetched" {
		t.Fatal("cached read accessed a missing key file")
	}
	failed := usageRPC(t, srv, "usage:absent", true, "daemon.read", "daemon.manage")
	report := failed["providers"].([]any)[0].(map[string]any)
	if report["status"] != "error" || report["lastSuccessful"] != nil || len(peer.calls) != 0 {
		t.Fatal("missing key dispatched or retained unrelated usage")
	}
	encoded, _ := json.Marshal(failed)
	if strings.Contains(string(encoded), path) || strings.Contains(string(encoded), "fixture-dedicated-key") {
		t.Fatal("authorization material leaked onto the wire")
	}
	for _, source := range []string{"grok", "kimi", "opencode-go", "zai"} {
		entry["source"] = source
		_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": map[string]any{"absent": entry}})
		if err != nil {
			t.Fatal(err)
		}
		payload := usageRPC(t, srv, "usage:absent", true, "daemon.read", "daemon.manage")
		report := payload["providers"].([]any)[0].(map[string]any)
		if report["status"] != "unsupported" || report["refresh"] != "unsupported" || report["error"] == nil || len(peer.calls) != 0 {
			t.Fatalf("unsupported source did not fail closed: %+v", report)
		}
	}
	entry["source"] = "openrouter-host"
	entry["unexpectedOption"] = "fixture-unknown-field"
	_, err = srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": map[string]any{"absent": entry}})
	if err != nil {
		t.Fatal(err)
	}
	invalid := usageRPC(t, srv, "usage:absent", true, "daemon.read", "daemon.manage")
	encoded, _ = json.Marshal(invalid)
	if strings.Contains(string(encoded), "fixture-unknown-field") || len(peer.calls) != 0 {
		t.Fatal("unknown configuration field escaped validation")
	}
}

type orderedUsagePeer struct {
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (p *orderedUsagePeer) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"data":{"total_credits":10,"total_usage":2}}`
	if p.calls.Add(1) == 1 {
		close(p.started)
		<-p.release
		body = `{"data":{"total_credits":10,"total_usage":1}}`
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: r}, nil
}
func TestExternalHostUsageNewestRefreshWins(t *testing.T) {
	peer := &orderedUsagePeer{started: make(chan struct{}), release: make(chan struct{})}
	srv := newExternalUsageFixture(t, peer)
	_, err := srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": map[string]any{"ordered": externalUsageEntry(t, "credits")}})
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan map[string]any, 1)
	go func() { first <- usageRPC(t, srv, "usage:ordered", true, "daemon.read", "daemon.manage") }()
	<-peer.started
	second := usageRPC(t, srv, "usage:ordered", true, "daemon.read", "daemon.manage")
	close(peer.release)
	for _, payload := range []map[string]any{<-first, second} {
		report := payload["providers"].([]any)[0].(map[string]any)
		if report["balances"].([]any)[0].(map[string]any)["remaining"] != float64(8) {
			t.Fatalf("superseded external response leaked: %+v", report)
		}
	}
	if peer.calls.Load() != 2 {
		t.Fatal("superseded refresh caused another request")
	}
}

func TestExternalHostUsageConfigChangeDiscardsInFlightReport(t *testing.T) {
	peer := &orderedUsagePeer{started: make(chan struct{}), release: make(chan struct{})}
	entry := externalUsageEntry(t, "credits")
	srv := newExternalUsageFixture(t, peer)
	config := map[string]any{"usageIntegrations": map[string]any{"changing": entry}}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	first := make(chan map[string]any, 1)
	go func() { first <- usageRPC(t, srv, "usage:changing", true, "daemon.read", "daemon.manage") }()
	<-peer.started
	entry["revision"] = "replacement-account"
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	close(peer.release)
	report := (<-first)["providers"].([]any)[0].(map[string]any)
	if report["status"] != "not_fetched" || report["balances"] != nil || report["lastSuccessful"] != nil || peer.calls.Load() != 1 {
		t.Fatalf("configuration change returned prior account: %+v", report)
	}
}

func TestExternalHostUsageFailureReplacesPreviousBalance(t *testing.T) {
	peer := &externalUsagePeer{t: t, status: 200, body: `{"data":{"total_credits":10,"total_usage":2}}`}
	entry := externalUsageEntry(t, "credits")
	srv := newExternalUsageFixture(t, peer)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"usageIntegrations": map[string]any{"billing": entry}}); err != nil {
		t.Fatal(err)
	}
	_ = usageRPC(t, srv, "usage:billing", true, "daemon.read", "daemon.manage")
	peer.status = 401
	peer.body = `{"error":"private upstream diagnostic"}`
	payload := usageRPC(t, srv, "usage:billing", true, "daemon.read", "daemon.manage")
	report := payload["providers"].([]any)[0].(map[string]any)
	if report["status"] != "unavailable" || report["lastSuccessful"] != nil || report["balances"] != nil {
		t.Fatalf("authorization failure retained old account money: %+v", report)
	}
	encoded, _ := json.Marshal(payload)
	if strings.Contains(string(encoded), "private upstream diagnostic") {
		t.Fatal("upstream diagnostic leaked")
	}
}
