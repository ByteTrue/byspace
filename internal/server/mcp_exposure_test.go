package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func exposureRPC(t *testing.T, srv *Server) func(string, map[string]any) map[string]any {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "owner-app")
	return func(action string, patch map[string]any) map[string]any {
		t.Helper()
		patch["type"] = "mcp_server." + action + ".request"
		patch["requestId"] = action
		sendSessionFrame(t, ctx, ws, patch)
		return readUntilSessionType(t, ctx, ws, "mcp_server."+action+".response", "")["status"].(map[string]any)
	}
}

func TestMCPExposureClear(t *testing.T) {
	home := t.TempDir()
	check := func(t *testing.T, status map[string]any) {
		t.Helper()
		if slices.Contains(status["mcpUrls"].([]any), any("http://127.0.0.1:34567/mcp")) || status["enabled"] != true || status["auth"].(map[string]any)["oauth"] != true || status["publicUrl"] != nil || status["tunnel"] != nil {
			t.Errorf("after clearing: %+v", status)
		}
	}
	t.Run("configure", func(t *testing.T) {
		rpc := exposureRPC(t, newIsolatedTestServer(t, home))
		const manual = "http://127.0.0.1:34567"
		status := rpc("configure", map[string]any{"enabled": true, "tunnelProviderId": "fixture-missing", "publicUrl": manual, "auth": map[string]any{"oauth": true, "bearerTokens": true}})
		if status["publicUrl"] != manual || status["tunnel"] == nil {
			t.Fatal(status)
		}
		status = rpc("configure", map[string]any{"tunnelProviderId": nil})
		if status["publicUrl"] != manual || status["tunnel"] != nil {
			t.Errorf("clear provider: %+v", status)
		}
		check(t, rpc("configure", map[string]any{"publicUrl": nil}))
		check(t, rpc("get_status", map[string]any{}))
	})
	t.Run("restart", func(t *testing.T) {
		check(t, exposureRPC(t, newIsolatedTestServer(t, home))("get_status", map[string]any{}))
	})
}

type loopbackExposure struct {
	*httptest.Server
	target string
	events tunnelExposureProviderEvents
}

func (e *loopbackExposure) Close() error { e.Server.Close(); return nil }
func (e *loopbackExposure) ready()       { e.events.OnEvent("ready", e.URL, "ephemeral", "", "") }

func TestMCPExposureReplacement(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rpc := exposureRPC(t, srv)
	opened := make(chan *loopbackExposure, 8)
	receive := func() *loopbackExposure {
		t.Helper()
		select {
		case e := <-opened:
			return e
		case <-time.After(3 * time.Second):
			t.Fatal("provider did not open")
			return nil
		}
	}
	for _, id := range []string{"first", "failed", "second", "sibling"} {
		if err := srv.tunnelManager.registerProvider(&orderedTestProvider{id: id, open: func(_ context.Context, _ string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			u := &url.URL{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%v", target["port"])}
			e := &loopbackExposure{httptest.NewServer(httputil.NewSingleHostReverseProxy(u)), u.Host, events}
			if id == "first" || id == "sibling" {
				e.ready()
			}
			opened <- e
			return e, nil
		}}); err != nil {
			t.Fatal(err)
		}
	}
	siblingTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(siblingTarget.Close)
	_, err := srv.tunnelManager.open(t.Context(), struct {
		providerID, host string
		port             int
		id, label, slug  string
	}{providerID: "sibling", host: "127.0.0.1", port: siblingTarget.Listener.Addr().(*net.TCPAddr).Port})
	if err != nil {
		t.Fatal(err)
	}
	sibling := receive()
	probe := func(e *loopbackExposure, want int) {
		t.Helper()
		client := &http.Client{Timeout: 2 * time.Second}
		resp, err := client.Post(e.URL+"/mcp", "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s returned %d, want %d", e.URL, resp.StatusCode, want)
		}
	}
	retired := func(e *loopbackExposure) {
		t.Helper()
		for _, addr := range []string{e.target, strings.TrimPrefix(e.URL, "http://")} {
			if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
				c.Close()
				t.Fatalf("old listener %s still reachable", addr)
			}
		}
	}
	status := func() map[string]any { return rpc("get_status", map[string]any{}) }
	waitReady := func(e *loopbackExposure) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			s := status()
			tunnel, _ := s["tunnel"].(map[string]any)
			if tunnel["state"] == "ready" && tunnel["url"] == e.URL && slices.Contains(s["mcpUrls"].([]any), any(e.URL+"/mcp")) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("expected ready %s, got %+v", e.URL, s)
			}
			time.Sleep(10 * time.Millisecond)
		}
		probe(e, 401)
		probe(sibling, 204)
	}
	rpc("configure", map[string]any{"enabled": true, "tunnelProviderId": "first"})
	first := receive()
	waitReady(first)
	rpc("configure", map[string]any{"tunnelProviderId": "failed"})
	failed := receive()
	probe(first, 401)
	failed.events.OnEvent("error", "", "", "", "fixture failed")
	waitReady(first)
	retired(failed)
	rpc("configure", map[string]any{"tunnelProviderId": "second"})
	second := receive()
	probe(first, 401)
	second.ready()
	waitReady(second)
	retired(first)
	first.ready()
	failed.ready()
	waitReady(second)
	rpc("configure", map[string]any{"tunnelProviderId": nil})
	second.ready()
	if s := status(); s["tunnel"] != nil || slices.Contains(s["mcpUrls"].([]any), any(second.URL+"/mcp")) {
		t.Fatal(s)
	}
	retired(second)
	probe(sibling, 204)
}
