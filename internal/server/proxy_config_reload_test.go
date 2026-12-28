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
	const sentinel = "fixture-private-marker"
	if err := st.SetDaemonPasswordHash(sentinel); err != nil {
		t.Fatal(err)
	}
	save := func(host, origin string, proxies []string) {
		t.Helper()
		if err := st.SaveDaemonConfig(map[string]any{
			"hostnames":      []string{host},
			"cors":           map[string]any{"allowedOrigins": []string{origin}},
			"trustedProxies": proxies,
			"relayEndpoints": []any{},
			"update":         map[string]any{"autoCheck": false},
		}); err != nil {
			t.Fatal(err)
		}
	}
	const direct = "http://localhost:3001"
	const proxied = "http://localhost:3002"
	save("direct.test", direct, []string{})
	srv := newFactoryTestServer(t, home)

	check := func(host, origin string, proxy bool, status int, wantOrigin string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://"+host+"/health", nil)
		req.RemoteAddr = "127.0.0.1:48001"
		req.Header.Set("Origin", origin)
		if proxy {
			req.Header.Set("X-Forwarded-For", "127.0.0.2")
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if got := w.Header().Get("Access-Control-Allow-Origin"); w.Code != status || got != wantOrigin {
			t.Errorf("%s from %s: got %d CORS %q, want %d CORS %q", host, origin, w.Code, got, status, wantOrigin)
		}
	}
	before := availabilityRPC(t, srv, t.Context(), "daemon.config.get.request", nil)
	check("direct.test", direct, false, http.StatusOK, direct)
	check("direct.test", proxied, false, http.StatusOK, "")
	check("proxy.test", proxied, false, http.StatusForbidden, "")
	save("proxy.test", proxied, []string{"loopback"})
	check("direct.test", direct, false, http.StatusOK, direct)
	report := availabilityRPC(t, srv, t.Context(), "daemon.config.reload.request", nil)
	applied, _ := report["appliedPaths"].([]any)
	for _, path := range []string{"daemon.hostnames", "daemon.cors.allowedOrigins"} {
		if !slices.Contains(applied, any(path)) {
			t.Errorf("missing %s in applied paths %v", path, applied)
		}
	}
	check("proxy.test", proxied, true, http.StatusOK, proxied)
	check("proxy.test", direct, true, http.StatusOK, "")
	check("direct.test", direct, false, http.StatusForbidden, "")
	view := availabilityRPC(t, srv, t.Context(), "daemon.config.get.request", nil)
	if before["config"] == nil || view["config"] == nil || st.DaemonPasswordHash() != sentinel {
		t.Fatal("missing config or fixture marker")
	}
	out, err := json.Marshal([]any{before, report, view})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), sentinel) {
		t.Fatal("config response included private marker")
	}
}
