package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// Exercise the settings visible to HTTP callers. A successful CORS check
// does not establish which client IP admission uses behind a proxy.
func TestProxyConfigReload(t *testing.T) {
	// Reload treats even an empty environment variable as an override.
	for _, key := range []string{"BYSPACE_CORS_ORIGINS", "BYSPACE_HOSTNAMES", "BYSPACE_ALLOWED_HOSTS", "BYSPACE_TRUSTED_PROXIES", "BYSPACE_RELAY_ENDPOINT", "BYSPACE_LISTEN", "BYSPACE_PASSWORD"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	st := store.New(home)
	sentinel, err := fastDaemonPasswordHash("fixture-private-marker")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetDaemonPasswordHash(sentinel); err != nil {
		t.Fatal(err)
	}
	type settings struct {
		host, origin string
		proxies      []string
	}
	save := func(cfg settings) {
		t.Helper()
		if err := st.SaveDaemonConfig(map[string]any{
			"hostnames":      []string{cfg.host},
			"cors":           map[string]any{"allowedOrigins": []string{cfg.origin}},
			"trustedProxies": cfg.proxies,
			"relayEndpoints": []any{},
			"update":         map[string]any{"autoCheck": false},
		}); err != nil {
			t.Fatal(err)
		}
	}
	const direct = "http://localhost:3001"
	const proxied = "http://localhost:3002"
	save(settings{host: "direct.test", origin: direct, proxies: []string{}})
	srv := newFactoryTestServer(t, home)

	type requestCase struct {
		host, origin string
		viaProxy     bool
		wantStatus   int
		wantOrigin   string
	}
	check := func(tc requestCase) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/health", nil)
		req.RemoteAddr = "127.0.0.1:48001"
		req.Header.Set("Origin", tc.origin)
		if tc.viaProxy {
			req.Header.Set("X-Forwarded-For", "127.0.0.2")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != tc.wantStatus {
			t.Errorf("%s from %s: status %d, want %d", tc.host, tc.origin, w.Code, tc.wantStatus)
		}
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != tc.wantOrigin {
			t.Errorf("%s from %s: CORS %q, want %q", tc.host, tc.origin, got, tc.wantOrigin)
		}
	}
	before := availabilityRPC(t, srv, t.Context(), "daemon.config.get.request", nil)
	check(requestCase{host: "direct.test", origin: direct, viaProxy: false, wantStatus: http.StatusOK, wantOrigin: direct})
	check(requestCase{host: "direct.test", origin: proxied, viaProxy: false, wantStatus: http.StatusOK, wantOrigin: ""})
	check(requestCase{host: "proxy.test", origin: proxied, viaProxy: false, wantStatus: http.StatusForbidden, wantOrigin: ""})
	save(settings{host: "proxy.test", origin: proxied, proxies: []string{"loopback"}})
	check(requestCase{host: "direct.test", origin: direct, viaProxy: false, wantStatus: http.StatusOK, wantOrigin: direct})
	report := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", nil)
	applied, _ := report["appliedPaths"].([]any)
	for _, path := range []string{"daemon.hostnames", "daemon.cors.allowedOrigins"} {
		if !slices.Contains(applied, any(path)) {
			t.Errorf("missing %s in applied paths %v", path, applied)
		}
	}
	check(requestCase{host: "proxy.test", origin: proxied, viaProxy: true, wantStatus: http.StatusOK, wantOrigin: proxied})
	check(requestCase{host: "proxy.test", origin: direct, viaProxy: true, wantStatus: http.StatusOK, wantOrigin: ""})
	check(requestCase{host: "direct.test", origin: direct, viaProxy: false, wantStatus: http.StatusForbidden, wantOrigin: ""})
	view := availabilityRPC(t, srv, t.Context(), "daemon.config.get.request", nil)
	if before["config"] == nil {
		t.Fatal("missing config before reload")
	}
	if view["config"] == nil {
		t.Fatal("missing config after reload")
	}
	if st.DaemonPasswordHash() != sentinel {
		t.Fatal("missing fixture marker")
	}
	out, err := json.Marshal([]any{before, report, view})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), sentinel) {
		t.Fatal("config response included private marker")
	}
}
