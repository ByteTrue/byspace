package server

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

func newProxyConfigFixture(t *testing.T) *Server {
	t.Helper()
	for _, key := range []string{"BYSPACE_PASSWORD", "BYSPACE_RELAY_ENDPOINT", "BYSPACE_TRUSTED_PROXIES"} {
		t.Setenv(key, "")
	}
	home := t.TempDir()
	if err := store.New(home).SaveDaemonConfig(map[string]any{"trustedProxies": []any{"loopback"}, "relayEndpoints": []any{}}); err != nil {
		t.Fatal(err)
	}
	return newFactoryTestServer(t, home)
}

func TestTrustedProxiesRejectInvalidWrite(t *testing.T) {
	srv := newProxyConfigFixture(t)
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "false")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws, _ := newOwnerTestServer(t, srv).dialAndReadHello(t, ctx, nil)
	path := filepath.Join(srv.HomeDir(), "config.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{42, false, nil, "loopback", map[string]any{}, []any{true}, []any{""}, []any{"loopback", "private-marker/99"}} {
		response := hostRPCRequest(t, ctx, ws, map[string]any{"type": "daemon.config.set.request", "requestId": "reject-proxy", "config": map[string]any{"trustedProxies": value}}, "daemon.config.set.response")
		message, _ := response["error"].(string)
		if !strings.Contains(message, "trustedProxies") {
			t.Fatalf("missing validation error for %T", value)
		}
		if strings.Contains(message, "private-marker") {
			t.Fatal("validation echoed input")
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(before, after) {
			t.Fatal("rejected patch changed config")
		}
	}
}

func TestTrustedProxiesReloadRetainsPolicy(t *testing.T) {
	srv := newProxyConfigFixture(t)
	source := func() string {
		r := httptest.NewRequest("GET", "http://localhost/api/status", nil)
		r.RemoteAddr = "127.0.0.1:9001"
		r.Header.Set("X-Forwarded-For", "127.0.0.2")
		return srv.requestPasswordSource(r)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws, _ := newOwnerTestServer(t, srv).dialAndReadHello(t, ctx, nil)
	reload := func() map[string]any { return reloadConfig(t, ctx, ws) }
	reject := func() {
		t.Helper()
		code, message := hostRPCError(t, ctx, ws, map[string]any{"type": "daemon.config.reload.request", "requestId": "invalid-proxy"})
		if code != "daemon_config_invalid" {
			t.Fatalf("unexpected code %q", code)
		}
		if !strings.Contains(message, "trustedProxies") {
			t.Fatal("missing trustedProxies diagnostic")
		}
		if strings.Contains(message, "private-marker") {
			t.Fatal("reload echoed invalid input")
		}
	}
	save := func(value any) {
		t.Helper()
		if err := srv.Store().SaveDaemonConfig(map[string]any{"trustedProxies": value}); err != nil {
			t.Fatal(err)
		}
	}
	if source() != "ip:127.0.0.2" {
		t.Fatal("initial proxy setting missing")
	}
	save([]any{"private-marker"})
	for range 2 {
		reject()
		if source() != "ip:127.0.0.2" {
			t.Fatal("invalid reload replaced last valid proxy policy")
		}
	}
	save([]any{})
	report := reload()

	applied, _ := report["appliedPaths"].([]any)
	if !slices.Contains(applied, any("daemon.trustedProxies")) {
		t.Fatal("corrected policy missing from report")
	}
	if source() != "ip:127.0.0.1" {
		t.Fatal("empty list did not restore direct pacing")
	}
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "loopback")
	overrides := reload()["overrideControlledPaths"].([]any)
	if !slices.Contains(overrides, any("daemon.trustedProxies")) {
		t.Fatal("effective environment policy not reported")
	}
	if source() != "ip:127.0.0.2" {
		t.Fatal("environment did not override empty list")
	}
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "private-marker")
	reject()
	if source() != "ip:127.0.0.2" {
		t.Fatal("invalid environment replaced active policy")
	}
	t.Setenv("BYSPACE_TRUSTED_PROXIES", " ")
	restored := reload()["appliedPaths"].([]any)
	if !slices.Contains(restored, any("daemon.trustedProxies")) {
		t.Fatal("restored disk policy not reported")
	}
	if source() != "ip:127.0.0.1" {
		t.Fatal("blank environment masked persisted policy")
	}
	path := filepath.Join(srv.HomeDir(), "config.json")
	for _, broken := range []string{`{"daemon":`, `{"daemon":42}`} {
		if err := os.WriteFile(path, []byte(broken), 0600); err != nil {
			t.Fatal(err)
		}
		code, _ := hostRPCError(t, ctx, ws, map[string]any{"type": "daemon.config.reload.request", "requestId": "broken-config"})
		if code != "daemon_config_invalid" {
			t.Fatalf("unexpected code %q", code)
		}
		if source() != "ip:127.0.0.1" {
			t.Fatal("unreadable config replaced direct policy with defaults")
		}
	}
}

func TestTrustedProxiesValidWrites(t *testing.T) {
	srv := newProxyConfigFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws, _ := newOwnerTestServer(t, srv).dialAndReadHello(t, ctx, nil)
	for _, value := range []any{true, []any{}, []any{"loopback", "linklocal", "uniquelocal", "127.0.0.1", "::1/128"}} {
		response := hostRPCRequest(t, ctx, ws, map[string]any{"type": "daemon.config.set.request", "requestId": "set-proxy", "config": map[string]any{"trustedProxies": value}}, "daemon.config.set.response")
		if response["error"] != nil {
			t.Fatalf("valid patch refused: %v", response["error"])
		}
		saved := readDaemonConfig(t, ctx, ws)
		if !valuesEqual(saved["trustedProxies"], value) {
			t.Fatal("config did not round-trip")
		}
	}
}

func TestTrustedProxiesRedactMaskedInvalidSetting(t *testing.T) {
	srv := newProxyConfigFixture(t)
	t.Setenv("BYSPACE_TRUSTED_PROXIES", "false")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws, _ := newOwnerTestServer(t, srv).dialAndReadHello(t, ctx, nil)
	invalid := map[string]any{"private-marker": true}
	if err := srv.Store().SaveDaemonConfig(map[string]any{"trustedProxies": invalid}); err != nil {
		t.Fatal(err)
	}
	report := reloadConfig(t, ctx, ws)
	overrides := report["overrideControlledPaths"].([]any)
	if !slices.Equal(overrides, []any{"daemon.trustedProxies"}) {
		t.Error("override report must name only the setting")
	}
	view := readDaemonConfig(t, ctx, ws)
	if _, present := view["trustedProxies"]; present {
		t.Error("invalid persisted setting returned in config")
	}
	request := map[string]any{"type": "daemon.config.set.request", "requestId": "invalid-masked", "config": map[string]any{"trustedProxies": 42}}
	failed := hostRPCRequest(t, ctx, ws, request, "daemon.config.set.response")
	if failed["error"] == nil {
		t.Fatal("invalid patch accepted")
	}
	config := failed["config"].(map[string]any)
	if _, present := config["trustedProxies"]; present {
		t.Error("invalid persisted setting returned in rejection")
	}
}
