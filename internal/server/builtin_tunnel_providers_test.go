package server

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeCLI(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-cli")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestBuiltinCloudflaredProviderLifecycle(t *testing.T) {
	binary := writeFakeCLI(t, `if [ "$1" = "--version" ]; then echo "cloudflared version 2026.1.0"; exit 0; fi
echo "INF starting tunnel"
echo "INF |  https://demo-test.trycloudflare.com  |"
sleep 30`)
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", binary)
	provider := newCloudflaredTunnelProvider()
	status := provider.Status(context.Background())
	if status["status"] != "available" || !strings.Contains(status["detail"].(string), "2026.1.0") {
		t.Fatalf("status = %+v", status)
	}
	ready := make(chan string, 1)
	handle, err := provider.Open(context.Background(), "e1", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, stability, detail, errText string) {
			if state == "ready" {
				ready <- url + "|" + stability
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ready:
		if got != "https://demo-test.trycloudflare.com|ephemeral" {
			t.Fatalf("ready = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not report ready")
	}
	_ = handle.Close()

	t.Setenv("BYSPACE_CLOUDFLARED_PATH", "definitely-missing-cloudflared-binary")
	unavailable := provider.Status(context.Background())
	if unavailable["status"] != "unavailable" || unavailable["installUrl"] == nil || unavailable["fixHint"] == nil {
		t.Fatalf("unavailable = %+v", unavailable)
	}
}

func TestBuiltinTailscaleFunnelProviderLifecycle(t *testing.T) {
	binary := writeFakeCLI(t, `if [ "$1" = "status" ]; then
  echo '{"BackendState":"Running","Self":{"DNSName":"devbox.tailnet.ts.net.","Capabilities":["funnel"]}}'
  exit 0
fi
if [ "$1" = "funnel" ] && [ "$2" = "status" ]; then
  echo '{"TCP":{},"Web":{},"AllowFunnel":{}}'
  exit 0
fi
if [ "$1" = "funnel" ]; then
  echo "Available on the internet"
  sleep 30
fi`)
	t.Setenv("BYSPACE_TAILSCALE_PATH", binary)
	provider := newTailscaleFunnelProvider()
	status := provider.Status(context.Background())
	if status["status"] != "available" || status["detail"] != "devbox.tailnet.ts.net" {
		t.Fatalf("status = %+v", status)
	}
	ready := make(chan string, 1)
	handle, err := provider.Open(context.Background(), "e2", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, stability, detail, errText string) {
			if state == "ready" {
				ready <- url + "|" + stability
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ready:
		if got != "https://devbox.tailnet.ts.net|stable" {
			t.Fatalf("ready = %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("funnel provider did not report ready")
	}
	_ = handle.Close()
}

type scriptTunnelPendingProvider struct {
	events *tunnelExposureProviderEvents
	closed bool
}

func (p *scriptTunnelPendingProvider) ID() string          { return "script-test" }
func (p *scriptTunnelPendingProvider) PluginID() string    { return "builtin" }
func (p *scriptTunnelPendingProvider) Label() string       { return "Script Test" }
func (p *scriptTunnelPendingProvider) Description() string { return "" }
func (p *scriptTunnelPendingProvider) DocsURL() string     { return "" }
func (p *scriptTunnelPendingProvider) Status(context.Context) map[string]any {
	return map[string]any{"status": "available"}
}
func (p *scriptTunnelPendingProvider) Open(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	p.events = &events
	go events.OnEvent("ready", "https://script.example.test", "ephemeral", "", "")
	return &scriptTunnelHandle{provider: p}, nil
}

type scriptTunnelHandle struct{ provider *scriptTunnelPendingProvider }

func (h *scriptTunnelHandle) Close() error {
	h.provider.closed = true
	return nil
}

func TestWorkspaceScriptTunnelLifecycle(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port
	provider := &scriptTunnelPendingProvider{}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	key := srv.scriptKey("ws_1", "web")
	srv.mu.Lock()
	srv.workspaceScripts[key] = &workspaceScript{
		WorkspaceID: "ws_1", Name: "web", Status: "running", IsService: true, Port: port, terminalID: "term_1",
	}
	srv.mu.Unlock()
	script, err := srv.openWorkspaceScriptTunnel(context.Background(), "ws_1", "web", "script-test")
	if err != nil {
		t.Fatal(err)
	}
	tunnel, _ := script["tunnel"].(map[string]any)
	if tunnel == nil || tunnel["url"] != "https://script.example.test" || tunnel["state"] != "ready" {
		t.Fatalf("script tunnel = %+v", script)
	}
	srv.closeWorkspaceScriptTunnel("ws_1", "web")
	if !provider.closed || srv.tunnelManager.getExposure(scriptTunnelExposureID("ws_1", "web")) != nil {
		t.Fatal("closing script tunnel did not remove exposure/provider")
	}
}
