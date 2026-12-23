package server

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeFakeCLI(t *testing.T, mode string) string {
	t.Helper()
	t.Setenv("BYSPACE_TUNNEL_CLI_HELPER", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func fakeTailscaleOutputCLI(t *testing.T, payload string) string {
	t.Helper()
	t.Setenv("BYSPACE_TAILSCALE_FAKE_OUTPUT", payload)
	return writeFakeCLI(t, "tailscale-output")
}

// runFakeTunnelCLI is the child-process side of the builtin tunnel provider tests.
// It keeps the fixture cross-platform: the test binary itself stands in for the native CLI.
func runFakeTunnelCLI() int {
	mode := os.Getenv("BYSPACE_TUNNEL_CLI_HELPER")
	args := os.Args[1:]
	switch mode {
	case "cloudflared-ready":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		fmt.Println("INF starting tunnel")
		fmt.Println("INF |  https://demo-test.trycloudflare.com  |")
		time.Sleep(30 * time.Second)
	case "cloudflared-ipv6":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		_ = os.WriteFile(os.Getenv("ARGS_FILE"), []byte(strings.Join(args, "\n")+"\n"), 0o600)
		fmt.Println("INF |  https://ipv6-test.trycloudflare.com  |")
		time.Sleep(30 * time.Second)
	case "cloudflared-exit":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		fmt.Println("INF starting tunnel")
		return 1
	case "cloudflared-hang":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		fmt.Println("INF starting tunnel")
		time.Sleep(30 * time.Second)
	case "tailscale-running":
		if len(args) > 0 && args[0] == "status" {
			fmt.Println("{\"BackendState\":\"Running\",\"Self\":{\"DNSName\":\"devbox.tailnet.ts.net.\",\"Capabilities\":[\"funnel\"]}}")
			return 0
		}
		if len(args) > 1 && args[0] == "funnel" && args[1] == "status" {
			fmt.Println("{\"TCP\":{},\"Web\":{},\"AllowFunnel\":{}}")
			return 0
		}
		if len(args) > 0 && args[0] == "funnel" {
			fmt.Println("Available on the internet")
			time.Sleep(30 * time.Second)
		}
	case "tailscale-occupied":
		if len(args) > 0 && args[0] == "status" {
			fmt.Println("{\"BackendState\":\"Running\",\"Self\":{\"DNSName\":\"devbox.tailnet.ts.net.\",\"Capabilities\":[\"funnel\"]}}")
			return 0
		}
		if len(args) > 1 && args[0] == "funnel" && args[1] == "status" {
			fmt.Println("{\"TCP\":{\"443\":{}},\"Web\":{},\"AllowFunnel\":{}}")
			return 0
		}
		if len(args) > 0 && args[0] == "funnel" {
			_ = os.WriteFile(os.Getenv("ARGS_FILE"), []byte(strings.Join(args, "\n")+"\n"), 0o600)
			fmt.Println("Available on the internet")
			time.Sleep(30 * time.Second)
		}
	case "tailscale-output":
		fmt.Println(os.Getenv("BYSPACE_TAILSCALE_FAKE_OUTPUT"))
	}
	return 0
}

func TestBuiltinCloudflaredProviderLifecycle(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-ready")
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
	binary := writeFakeCLI(t, "tailscale-running")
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

func TestBuiltinCloudflaredIPv6TargetAndContextCancellation(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "cloudflared-args.log")
	binary := writeFakeCLI(t, "cloudflared-ipv6")
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", binary)
	t.Setenv("ARGS_FILE", argsFile)
	provider := newCloudflaredTunnelProvider()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	closed := make(chan string, 1)
	handle, err := provider.Open(ctx, "ipv6", map[string]any{"host": "2001:db8::1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
		OnClosed: func(errText string) { closed <- errText },
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case url := <-ready:
		if url != "https://ipv6-test.trycloudflare.com" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not become ready")
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawArgs), "http://[2001:db8::1]:3000") {
		t.Fatalf("cloudflared args = %q, want bracketed IPv6 target URL", rawArgs)
	}
	cancel()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("context cancellation did not terminate the tunnel process")
	}
	if cliHandle, ok := handle.(*tunnelCLIProcessHandle); ok {
		select {
		case <-cliHandle.done:
		case <-time.After(3 * time.Second):
			t.Fatal("tunnel process scanner did not finish after cancellation")
		}
	}
}

func TestBuiltinCloudflaredExitsBeforeReadyReportsClosedError(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-exit")
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", binary)
	provider := newCloudflaredTunnelProvider()
	closed := make(chan string, 1)
	_, err := provider.Open(context.Background(), "early-exit", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnClosed: func(errText string) { closed <- errText },
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case message := <-closed:
		if strings.TrimSpace(message) == "" {
			t.Fatal("early exit closed without an error message")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("early-exit process did not report OnClosed")
	}
}

func TestBuiltinTailscaleFunnelStatusUnavailableReasons(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    string
	}{
		{"not running", `{"BackendState":"Stopped","Self":{"DNSName":"dev.tailnet.ts.net.","Capabilities":["funnel"]}}`, "not connected"},
		{"no magicdns", `{"BackendState":"Running","Self":{"DNSName":"","Capabilities":["funnel"]}}`, "MagicDNS"},
		{"no funnel", `{"BackendState":"Running","Self":{"DNSName":"dev.tailnet.ts.net.","Capabilities":[]}}`, "Funnel is not enabled"},
		{"malformed json", `{not-json`, "Could not read Tailscale status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binary := fakeTailscaleOutputCLI(t, tc.payload)
			t.Setenv("BYSPACE_TAILSCALE_PATH", binary)
			provider := newTailscaleFunnelProvider()
			status := provider.Status(context.Background())
			if status["status"] != "unavailable" || !strings.Contains(status["reason"].(string), tc.want) {
				t.Fatalf("status = %+v, want unavailable reason containing %q", status, tc.want)
			}
			events := make(chan string, 1)
			if _, err := provider.Open(context.Background(), "bad", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
				OnEvent: func(state, _, _, _, errText string) {
					if state == "error" {
						events <- errText
					}
				},
			}); err == nil {
				t.Fatal("Open must fail when Tailscale is unavailable")
			}
			select {
			case errText := <-events:
				if !strings.Contains(errText, tc.want) {
					t.Fatalf("error event = %q, want %q", errText, tc.want)
				}
			default:
				t.Fatal("Open failure did not emit an error event")
			}
		})
	}
}

func TestTailscaleFunnelPortAllocationReuseAndRelease(t *testing.T) {
	tailscalePortMu.Lock()
	tailscaleReservedPorts = map[int]string{}
	tailscalePortMu.Unlock()
	t.Cleanup(func() {
		tailscalePortMu.Lock()
		tailscaleReservedPorts = map[int]string{}
		tailscalePortMu.Unlock()
	})
	occupied := map[int]bool{443: true}
	first, err := allocateTailscaleFunnelPort(occupied, "exp_a")
	if err != nil || first != 8443 {
		t.Fatalf("first port = %d, %v", first, err)
	}
	second, err := allocateTailscaleFunnelPort(occupied, "exp_b")
	if err != nil || second != 10000 {
		t.Fatalf("second port = %d, %v", second, err)
	}
	if _, err := allocateTailscaleFunnelPort(occupied, "exp_c"); err == nil {
		t.Fatal("all ports occupied; allocation must fail")
	}
	releaseTailscaleFunnelPort(first, "exp_a")
	reused, err := allocateTailscaleFunnelPort(occupied, "exp_c")
	if err != nil || reused != 8443 {
		t.Fatalf("reused port = %d, %v, want 8443", reused, err)
	}
	releaseTailscaleFunnelPort(second, "someone-else")
	if _, err := allocateTailscaleFunnelPort(occupied, "exp_d"); err == nil {
		t.Fatal("release with the wrong owner must not free the port")
	}
}

func TestBuiltinTailscaleFunnelOccupiedPortAndReleaseOnClose(t *testing.T) {
	argsFile := filepath.Join(t.TempDir(), "tailscale-args.log")
	binary := writeFakeCLI(t, "tailscale-occupied")
	t.Setenv("BYSPACE_TAILSCALE_PATH", binary)
	t.Setenv("ARGS_FILE", argsFile)
	tailscalePortMu.Lock()
	tailscaleReservedPorts = map[int]string{}
	tailscalePortMu.Unlock()
	t.Cleanup(func() {
		tailscalePortMu.Lock()
		tailscaleReservedPorts = map[int]string{}
		tailscalePortMu.Unlock()
	})
	provider := newTailscaleFunnelProvider()
	ready := make(chan string, 1)
	handle, err := provider.Open(context.Background(), "exp_ts", map[string]any{"host": "::1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case url := <-ready:
		if url != "https://devbox.tailnet.ts.net:8443" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("funnel did not become ready")
	}
	rawArgs, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	args := string(rawArgs)
	if !strings.Contains(args, "--https=8443") || !strings.Contains(args, "http://[::1]:3000") {
		t.Fatalf("tailscale args = %q, want 8443 and bracketed IPv6 URL", args)
	}
	_ = handle.Close()
	deadline := time.Now().Add(3 * time.Second)
	for {
		tailscalePortMu.Lock()
		_, reserved := tailscaleReservedPorts[8443]
		tailscalePortMu.Unlock()
		if !reserved {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("closing the funnel did not release port 8443")
		}
		time.Sleep(10 * time.Millisecond)
	}
	reused, err := allocateTailscaleFunnelPort(map[int]bool{443: true}, "exp_next")
	if err != nil || reused != 8443 {
		t.Fatalf("reused port = %d, %v, want 8443", reused, err)
	}
}

func TestWorkspaceScriptTunnelEventsPushScriptStatus(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "byspace.json"), []byte(`{"scripts":{"web":{"command":"echo web","type":"service"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	_, workspace, err := srv.store.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	srv.mu.Lock()
	srv.workspaceScripts[srv.scriptKey(workspace.WorkspaceID, "web")] = &workspaceScript{
		WorkspaceID: workspace.WorkspaceID, Name: "web", Status: "running", IsService: true, Port: port, terminalID: "term_web",
	}
	srv.mu.Unlock()

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "script-tunnel-owner")

	script, err := srv.openWorkspaceScriptTunnel(ctx, workspace.WorkspaceID, "web", "script-test")
	if err != nil {
		t.Fatal(err)
	}
	if tunnel, _ := script["tunnel"].(map[string]any); tunnel == nil || tunnel["state"] != "ready" {
		t.Fatalf("opened script tunnel = %+v", script)
	}
	waitTunnelState := func(requestID, want string) map[string]any {
		t.Helper()
		for {
			event := readUntilSessionType(t, ctx, ws, "script_status_update", "")
			rows, _ := event["scripts"].([]any)
			var tunnel map[string]any
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				if row["scriptName"] == "web" {
					tunnel, _ = row["tunnel"].(map[string]any)
				}
			}
			if want == "" {
				if tunnel == nil {
					return event
				}
				continue
			}
			if tunnel != nil && tunnel["state"] == want {
				return event
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: timed out waiting for script tunnel state %q (last tunnel %+v)", requestID, want, tunnel)
			default:
			}
		}
	}
	waitTunnelState("ready", "ready")

	(*provider.events).OnEvent("reconnecting", "", "", "retrying", "")
	waitTunnelState("reconnecting", "reconnecting")
	(*provider.events).OnEvent("error", "", "", "", "connection lost")
	event := waitTunnelState("error", "error")
	rows, _ := event["scripts"].([]any)
	foundError := false
	for _, raw := range rows {
		row, _ := raw.(map[string]any)
		tunnel, _ := row["tunnel"].(map[string]any)
		if row["scriptName"] == "web" && tunnel != nil && tunnel["error"] == "connection lost" {
			foundError = true
		}
	}
	if !foundError {
		t.Fatalf("error script_status_update = %+v", event)
	}
	(*provider.events).OnClosed("process exited")
	waitTunnelState("closed", "")
}

func TestBuiltinCloudflaredCancelBeforeReadyStopsProcess(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-hang")
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", binary)
	provider := newCloudflaredTunnelProvider()
	ctx, cancel := context.WithCancel(context.Background())
	closed := make(chan struct{}, 1)
	handle, err := provider.Open(ctx, "cancel-before-ready", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnClosed: func(string) { closed <- struct{}{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled tunnel did not close before becoming ready")
	}
	if cliHandle, ok := handle.(*tunnelCLIProcessHandle); ok {
		select {
		case <-cliHandle.done:
		case <-time.After(3 * time.Second):
			t.Fatal("cancelled tunnel process did not exit")
		}
	}
}
