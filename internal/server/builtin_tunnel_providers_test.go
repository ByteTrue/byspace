package server

import (
	"context"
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
