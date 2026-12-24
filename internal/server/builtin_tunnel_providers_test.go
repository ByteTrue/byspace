package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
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

func tunnelTestEnv(mode string, extra ...string) []string {
	env := make([]string, 0, len(os.Environ())+1+len(extra))
	for _, entry := range os.Environ() {
		name := entry
		if idx := strings.IndexByte(entry, '='); idx >= 0 {
			name = entry[:idx]
		}
		if strings.EqualFold(name, "BYSPACE_TUNNEL_CLI_HELPER") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, "BYSPACE_TUNNEL_CLI_HELPER="+mode)
	return append(env, extra...)
}

func parseTunnelPIDFile(raw []byte) (int, string) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return 0, ""
	}
	pid, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || pid <= 0 {
		return 0, ""
	}
	identity := strings.TrimSpace(lines[1])
	if identity == "" {
		return 0, ""
	}
	return pid, identity
}

func writeTunnelPIDFileAtomically(path string, pid int) {
	if path == "" {
		return
	}
	identity := proc.CaptureProcessIdentity(pid)
	content := strconv.Itoa(pid) + "\n" + identity + "\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func waitForTunnelPIDFileInHelper(path string, timeout time.Duration) bool {
	if path == "" {
		return false
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			if pid, identity := parseTunnelPIDFile(raw); pid > 0 && identity != "" {
				return true
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// runFakeTunnelCLI is the child-process side of the builtin tunnel provider tests.
// It keeps the fixture cross-platform: the test binary itself stands in for the native CLI.
func runFakeTunnelCLI() int {
	mode := os.Getenv("BYSPACE_TUNNEL_CLI_HELPER")
	args := os.Args[1:]
	switch mode {
	case "cloudflared-tree":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		fmt.Println("INF |  https://tree-test.trycloudflare.com  |")
		exe, err := os.Executable()
		if err != nil {
			return 2
		}
		child := proc.Command(exe)
		child.Env = tunnelTestEnv("cloudflared-leaf")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			return 2
		}
		if !waitForTunnelPIDFileInHelper(os.Getenv("BYSPACE_TUNNEL_LEAF_PID_FILE"), 5*time.Second) {
			return 2
		}
		if os.Getenv("BYSPACE_TUNNEL_ROOT_STAY") == "1" {
			time.Sleep(30 * time.Second)
		}
		// Natural exit while the descendant keeps running and holds the output pipe open.
		return 0
	case "cloudflared-leaf":
		ignoreTunnelGracefulTermination()
		writeTunnelPIDFileAtomically(os.Getenv("BYSPACE_TUNNEL_LEAF_PID_FILE"), os.Getpid())
		time.Sleep(30 * time.Second)
	case "tunnel-holder":
		ignoreTunnelGracefulTermination()
		writeTunnelPIDFileAtomically(os.Getenv("BYSPACE_TUNNEL_LEAF_PID_FILE"), os.Getpid())
		time.Sleep(30 * time.Second)
	case "tunnel-holder-spawner":
		exe, err := os.Executable()
		if err != nil {
			return 2
		}
		child := proc.Command(exe)
		child.Env = tunnelTestEnv("tunnel-holder")
		child.Stdout = os.Stdout
		child.Stderr = os.Stderr
		if err := child.Start(); err != nil {
			return 2
		}
		return 0
	case "tunnel-sentinel":
		time.Sleep(30 * time.Second)
	case "tailscale-detached":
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
			exe, err := os.Executable()
			if err != nil {
				return 2
			}
			if err := startDetachedTunnelHolder(exe); err != nil {
				return 2
			}
			if !waitForTunnelPIDFileInHelper(os.Getenv("BYSPACE_TUNNEL_LEAF_PID_FILE"), 5*time.Second) {
				return 2
			}
			return 0
		}
	case "cloudflared-ready":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		fmt.Println("INF starting tunnel")
		fmt.Println("INF |  https://demo-test.trycloudflare.com  |")
		time.Sleep(30 * time.Second)
	case "cloudflared-gated-ready":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		gate := os.Getenv("BYSPACE_TUNNEL_GATE_FILE")
		marker := os.Getenv("BYSPACE_TUNNEL_MARKER_FILE")
		deadline := time.Now().Add(10 * time.Second)
		for {
			if _, err := os.Stat(gate); err == nil {
				break
			}
			if time.Now().After(deadline) {
				return 2
			}
			time.Sleep(5 * time.Millisecond)
		}
		fmt.Println("INF |  https://gated-test.trycloudflare.com  |")
		if marker != "" {
			_ = os.WriteFile(marker, []byte("printed\n"), 0o600)
		}
		return 1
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
	case "cloudflared-exit-tail":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		fmt.Println("INF |  https://tail-test.trycloudflare.com  |")
		for i := 0; i < 64; i++ {
			fmt.Printf("filler %02d\n", i)
		}
		fmt.Println("TRAILING-OUTPUT")
		return 0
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

func TestBuiltinTailscaleFunnelNaturalExitReleasesPortWhenOutputPipeHeld(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "holder.pid")
	t.Setenv("BYSPACE_TUNNEL_LEAF_PID_FILE", pidFile)
	t.Setenv("BYSPACE_TAILSCALE_PATH", writeFakeCLI(t, "tailscale-detached"))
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
	closed := make(chan string, 1)
	handle, err := provider.Open(context.Background(), "exp_detached", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
		OnClosed: func(message string) { closed <- message },
	})
	if err != nil {
		t.Fatal(err)
	}
	holderPID, holderIdentity := waitForTunnelPIDFile(t, pidFile)
	killTunnelTestProcess(t, holderPID, holderIdentity)
	select {
	case url := <-ready:
		if url != "https://devbox.tailnet.ts.net" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("detached tailscale provider did not become ready")
	}
	select {
	case message := <-closed:
		if message != "Tunnel process exited" {
			t.Fatalf("OnClosed message = %q, want natural process exit", message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("detached output holder kept Tailscale OnClosed stuck")
	}
	cli, ok := handle.(*tunnelCLIProcessHandle)
	if !ok {
		t.Fatal("tailscale provider did not return a CLI process handle")
	}
	select {
	case <-cli.done:
	case <-time.After(5 * time.Second):
		t.Fatal("detached output holder kept Tailscale scanner from finishing")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		tailscalePortMu.Lock()
		_, reserved := tailscaleReservedPorts[443]
		tailscalePortMu.Unlock()
		if !reserved {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Tailscale port stayed reserved after the CLI exited with its output pipe held open")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !proc.ProcessStillMatches(holderPID, holderIdentity) {
		t.Fatal("tunnel lifecycle signalled the detached non-group output holder")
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

func waitForTunnelPIDFile(t *testing.T, path string) (int, string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			if pid, identity := parseTunnelPIDFile(raw); pid > 0 && identity != "" {
				return pid, identity
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("descendant PID file %s was not written with its identity", path)
	return 0, ""
}

func waitForTunnelProcessExit(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !proc.ProcessAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d was still alive after %s", pid, timeout)
}

func killTunnelTestProcess(t *testing.T, pid int, identity string) {
	t.Helper()
	if pid <= 0 || identity == "" {
		t.Fatalf("safe tunnel test cleanup requires pid and identity (pid=%d identity=%q)", pid, identity)
	}
	t.Cleanup(func() {
		if !proc.ProcessStillMatches(pid, identity) {
			return
		}
		process, err := os.FindProcess(pid)
		if err == nil {
			_ = process.Kill()
		}
	})
}

func startTunnelSentinel(t *testing.T) int {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := proc.Command(exe)
	cmd.Env = tunnelTestEnv("tunnel-sentinel")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	if !proc.ProcessAlive(cmd.Process.Pid) {
		t.Fatal("sentinel process did not start")
	}
	return cmd.Process.Pid
}

func TestTunnelCLIProcessNaturalExitCleanupFailureSurfacesAndRetriesClose(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-exit-tail")
	shutdownErr := errors.New("process tree still alive after forced shutdown")
	type shutdownAttempt struct {
		pid        int
		identity   string
		doneClosed bool
	}
	var attemptsMu sync.Mutex
	var attempts []shutdownAttempt
	shutdown := func(pid int, done <-chan struct{}, identity string) error {
		processWaited := false
		select {
		case <-done:
			processWaited = true
		default:
		}
		attemptsMu.Lock()
		attempts = append(attempts, shutdownAttempt{pid: pid, identity: identity, doneClosed: processWaited})
		attempt := len(attempts)
		attemptsMu.Unlock()
		if attempt == 1 {
			return shutdownErr
		}
		return nil
	}
	ready := make(chan string, 1)
	closed := make(chan string, 1)
	closeFailed := make(chan string, 1)
	handle, err := startTunnelCLIProcessWithShutdown(proc.Command(binary), context.Background(), tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
		OnClosed:      func(message string) { closed <- message },
		OnCloseFailed: func(message string) { closeFailed <- message },
	}, func(handle *tunnelCLIProcessHandle, line string) bool {
		match := cloudflaredURLPattern.FindString(line)
		if match == "" {
			return false
		}
		handle.reportReady(match, "ephemeral", "")
		return true
	}, shutdown)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case url := <-ready:
		if url != "https://tail-test.trycloudflare.com" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel CLI did not report ready")
	}
	select {
	case message := <-closeFailed:
		if !strings.Contains(message, shutdownErr.Error()) {
			t.Fatalf("close-failed message = %q, want %q", message, shutdownErr.Error())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("natural exit cleanup failure did not surface visibly")
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("retry Close error = %v, want nil", err)
	}
	select {
	case message := <-closed:
		t.Fatalf("cleanup failure also reported ordinary OnClosed: %q", message)
	default:
	}
	attemptsMu.Lock()
	got := append([]shutdownAttempt(nil), attempts...)
	attemptsMu.Unlock()
	if len(got) != 2 {
		t.Fatalf("shutdown attempts = %+v, want natural attempt and Close retry", got)
	}
	if got[0].pid <= 0 || got[0].identity == "" || !got[0].doneClosed {
		t.Fatalf("natural shutdown attempt = %+v, want process wait complete with pid and tree identity", got[0])
	}
	if got[1].pid != got[0].pid || got[1].identity != got[0].identity || !got[1].doneClosed {
		t.Fatalf("retry shutdown attempt = %+v, want same process tree ownership as %+v", got[1], got[0])
	}
}

func waitForTunnelFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("file %s was not written before timeout", path)
}

func TestBuiltinTunnelCloseSuppressesCallbacksWhileShutdownInProgress(t *testing.T) {
	gateFile := filepath.Join(t.TempDir(), "gate")
	markerFile := filepath.Join(t.TempDir(), "printed")
	t.Setenv("BYSPACE_TUNNEL_GATE_FILE", gateFile)
	t.Setenv("BYSPACE_TUNNEL_MARKER_FILE", markerFile)
	binary := writeFakeCLI(t, "cloudflared-gated-ready")
	shutdownErr := errors.New("transient shutdown failure")
	entered := make(chan struct{})
	release := make(chan struct{})
	var callsMu sync.Mutex
	calls := 0
	shutdown := func(_ int, _ <-chan struct{}, _ string) error {
		callsMu.Lock()
		calls++
		call := calls
		callsMu.Unlock()
		if call == 1 {
			close(entered)
			<-release
			return shutdownErr
		}
		return nil
	}
	ready := make(chan string, 1)
	closed := make(chan string, 2)
	closeFailed := make(chan string, 2)
	handle, err := startTunnelCLIProcessWithShutdown(proc.Command(binary), context.Background(), tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
		OnClosed:      func(message string) { closed <- message },
		OnCloseFailed: func(message string) { closeFailed <- message },
	}, func(handle *tunnelCLIProcessHandle, line string) bool {
		match := cloudflaredURLPattern.FindString(line)
		if match == "" {
			return false
		}
		handle.reportReady(match, "ephemeral", "")
		return true
	}, shutdown)
	if err != nil {
		t.Fatal(err)
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- handle.Close() }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Close never entered process tree shutdown")
	}
	if err := os.WriteFile(gateFile, []byte("go\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	waitForTunnelFile(t, markerFile, 5*time.Second)
	close(release)
	select {
	case err := <-closeDone:
		if !errors.Is(err, shutdownErr) {
			t.Fatalf("failed Close error = %v, want %v", err, shutdownErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return its shutdown failure")
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("retry Close error = %v, want nil", err)
	}
	select {
	case url := <-ready:
		t.Fatalf("ready callback leaked while closing: %q", url)
	default:
	}
	select {
	case message := <-closeFailed:
		t.Fatalf("cleanup failure callback leaked while closing: %q", message)
	default:
	}
	for {
		select {
		case message := <-closed:
			if message != "" {
				t.Fatalf("natural exit callback leaked while closing: %q", message)
			}
		default:
			return
		}
	}
}

func TestBuiltinTunnelContextWatcherAndReentrantCallbackCloseJoinWithoutDeadlock(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-ready")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	closeResult := make(chan error, 1)
	var handle *tunnelCLIProcessHandle
	handle, err := startTunnelCLIProcess(proc.Command(binary), ctx, tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
		OnClosed: func(string) { closeResult <- handle.Close() },
	}, func(handle *tunnelCLIProcessHandle, line string) bool {
		match := cloudflaredURLPattern.FindString(line)
		if match == "" {
			return false
		}
		handle.reportReady(match, "ephemeral", "")
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel CLI did not report ready")
	}
	cancel()
	select {
	case err := <-closeResult:
		if err != nil {
			t.Fatalf("reentrant callback Close error = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("context watcher and reentrant callback Close deadlocked")
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- handle.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("joined Close error = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not join the context watcher after cancellation")
	}
}

func TestBuiltinTunnelNaturalExitCleanupFailureRetainsHandleThroughManager(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-exit-tail")
	shutdownErr := errors.New("process tree still alive after forced shutdown")
	var callsMu sync.Mutex
	calls := 0
	shutdown := func(_ int, _ <-chan struct{}, _ string) error {
		callsMu.Lock()
		calls++
		call := calls
		callsMu.Unlock()
		if call == 1 {
			return shutdownErr
		}
		return nil
	}
	manager := newTunnelExposureManager()
	t.Cleanup(func() { _ = manager.close() })
	provider := &orderedTestProvider{
		id: "builtin-natural-failure",
		open: func(ctx context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			return startTunnelCLIProcessWithShutdown(proc.Command(binary), ctx, events, func(handle *tunnelCLIProcessHandle, line string) bool {
				match := cloudflaredURLPattern.FindString(line)
				if match == "" {
					return false
				}
				handle.reportReady(match, "ephemeral", "")
				return true
			}, shutdown)
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	events := make(chan tunnelManagerEvent, 16)
	manager.subscribe(func(event tunnelManagerEvent) {
		if event.Kind == "exposure.changed" && event.Exposure != nil {
			events <- event
		}
	})
	openTestTunnelExposure(t, manager, "builtin-natural-failure", "builtin-natural")
	failed := waitForTunnelExposureState(t, events, "error")
	if message, _ := failed.Exposure["error"].(string); !strings.Contains(message, shutdownErr.Error()) {
		t.Fatalf("visible error = %q, want process tree failure %q", message, shutdownErr.Error())
	}
	if current := manager.getExposure("builtin-natural"); current == nil || current["state"] != "error" {
		t.Fatalf("exposure after natural cleanup failure = %+v, want retained retryable record", current)
	}
	if _, err := manager.closeExposure(context.Background(), "builtin-natural"); err != nil {
		t.Fatalf("retry close after natural failure = %v, want nil", err)
	}
	callsMu.Lock()
	gotCalls := calls
	callsMu.Unlock()
	if gotCalls != 2 {
		t.Fatalf("shutdown calls = %d, want natural attempt plus Close retry", gotCalls)
	}
	if manager.getExposure("builtin-natural") != nil {
		t.Fatal("successful retry left the exposure listed")
	}
}

func TestBuiltinCloudflaredCloseReapsTreeAfterRootNaturalExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "leaf.pid")
	t.Setenv("BYSPACE_TUNNEL_LEAF_PID_FILE", pidFile)
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", writeFakeCLI(t, "cloudflared-tree"))
	provider := newCloudflaredTunnelProvider()
	ready := make(chan string, 1)
	handle, err := provider.Open(context.Background(), "tree-natural", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cli, ok := handle.(*tunnelCLIProcessHandle)
	if !ok || cli.cmd == nil || cli.cmd.Process == nil {
		t.Fatal("builtin tunnel did not expose its CLI process handle")
	}
	rootPID := cli.cmd.Process.Pid
	killTunnelTestProcess(t, rootPID, cli.identity)
	select {
	case url := <-ready:
		if url != "https://tree-test.trycloudflare.com" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tree provider did not become ready")
	}
	leafPID, leafIdentity := waitForTunnelPIDFile(t, pidFile)
	killTunnelTestProcess(t, leafPID, leafIdentity)
	waitForTunnelProcessExit(t, rootPID, 5*time.Second)
	sentinelPID := startTunnelSentinel(t)

	var wg sync.WaitGroup
	closeErrs := make(chan error, 3)
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			closeErrs <- handle.Close()
		}()
	}
	closed := make(chan struct{})
	go func() {
		wg.Wait()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(12 * time.Second):
		t.Fatal("repeated tunnel Close exceeded the shutdown budget")
	}
	close(closeErrs)
	for closeErr := range closeErrs {
		if closeErr != nil {
			t.Fatalf("Close error: %v", closeErr)
		}
	}
	waitForTunnelProcessExit(t, leafPID, 5*time.Second)
	if !proc.ProcessAlive(sentinelPID) {
		t.Fatal("tunnel Close killed an unrelated process")
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("repeated Close after shutdown: %v", err)
	}
	if !proc.ProcessAlive(sentinelPID) {
		t.Fatal("repeated Close killed an unrelated process")
	}
	select {
	case <-cli.done:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel scanner did not finish after tree shutdown")
	}
}

func TestBuiltinCloudflaredCloseKillsLiveTreeAndDescendant(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "leaf.pid")
	t.Setenv("BYSPACE_TUNNEL_LEAF_PID_FILE", pidFile)
	t.Setenv("BYSPACE_TUNNEL_ROOT_STAY", "1")
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", writeFakeCLI(t, "cloudflared-tree"))
	provider := newCloudflaredTunnelProvider()
	ready := make(chan string, 1)
	handle, err := provider.Open(context.Background(), "tree-live", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
		OnEvent: func(state, url, _, _, _ string) {
			if state == "ready" {
				ready <- url
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cli, ok := handle.(*tunnelCLIProcessHandle)
	if !ok || cli.cmd == nil || cli.cmd.Process == nil {
		t.Fatal("builtin tunnel did not expose its CLI process handle")
	}
	rootPID := cli.cmd.Process.Pid
	killTunnelTestProcess(t, rootPID, cli.identity)
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("tree provider did not become ready")
	}
	leafPID, leafIdentity := waitForTunnelPIDFile(t, pidFile)
	killTunnelTestProcess(t, leafPID, leafIdentity)
	sentinelPID := startTunnelSentinel(t)

	if err := handle.Close(); err != nil {
		t.Fatalf("Close error: %v", err)
	}
	waitForTunnelProcessExit(t, rootPID, 5*time.Second)
	waitForTunnelProcessExit(t, leafPID, 5*time.Second)
	if !proc.ProcessAlive(sentinelPID) {
		t.Fatal("tunnel Close killed an unrelated process")
	}
	select {
	case <-cli.done:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel scanner did not finish after tree shutdown")
	}
}

func TestBuiltinCloudflaredCloseRetriesFailedShutdown(t *testing.T) {
	t.Setenv("BYSPACE_CLOUDFLARED_PATH", writeFakeCLI(t, "cloudflared-hang"))
	provider := newCloudflaredTunnelProvider()
	handle, err := provider.Open(context.Background(), "tree-timeout", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{})
	if err != nil {
		t.Fatal(err)
	}
	cli, ok := handle.(*tunnelCLIProcessHandle)
	if !ok || cli.cmd == nil || cli.cmd.Process == nil {
		t.Fatal("builtin tunnel did not expose its CLI process handle")
	}
	rootPID := cli.cmd.Process.Pid
	t.Cleanup(func() {
		if proc.ProcessAlive(rootPID) {
			_ = cli.cmd.Process.Kill()
		}
		select {
		case <-cli.done:
		case <-time.After(5 * time.Second):
		}
	})
	timeoutErr := errors.New("process tree still alive after forced shutdown")
	var calls atomic.Int32
	cli.shutdownProcessTree = func(pid int, done <-chan struct{}, identity string) error {
		call := calls.Add(1)
		if pid != rootPID || identity == "" {
			return fmt.Errorf("unexpected shutdown ownership pid=%d identity=%q", pid, identity)
		}
		if call < 3 {
			return timeoutErr
		}
		_ = cli.cmd.Process.Kill()
		return nil
	}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := handle.Close(); !errors.Is(err, timeoutErr) {
			t.Fatalf("Close attempt %d error = %v, want %v", attempt, err, timeoutErr)
		}
		if int(calls.Load()) != attempt {
			t.Fatalf("shutdown calls after attempt %d = %d, want %d", attempt, calls.Load(), attempt)
		}
		if !proc.ProcessAlive(rootPID) {
			t.Fatal("failed shutdown unexpectedly killed the tunnel process")
		}
		select {
		case <-cli.done:
			t.Fatal("failed Close declared the tunnel finished while the process tree was still alive")
		default:
		}
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("retry Close error = %v, want nil", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("shutdown calls after retry = %d, want 3", calls.Load())
	}
	if err := handle.Close(); err != nil {
		t.Fatalf("Close after success error = %v, want nil", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("successful shutdown was not cached: calls = %d, want 3", calls.Load())
	}
	select {
	case <-cli.done:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel scanner did not finish after successful retry Close")
	}
}

func TestTunnelCLIProcessBoundedDrainPreservesTrailingOutputWhenPipeHeld(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-exit-tail")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = writer.Close()
		_ = reader.Close()
	})

	ready := make(chan string, 1)
	closed := make(chan string, 1)
	var linesMu sync.Mutex
	var lines []string
	handle := &tunnelCLIProcessHandle{
		cmd:     proc.Command(binary),
		context: context.Background(),
		events: tunnelExposureProviderEvents{
			OnEvent: func(state, url, _, _, _ string) {
				if state == "ready" {
					ready <- url
				}
			},
			OnClosed: func(message string) { closed <- message },
		},
		processDone:         make(chan struct{}),
		done:                make(chan struct{}),
		shutdownProcessTree: proc.ShutdownProcessTree,
	}
	handle.onLine = func(line string) bool {
		linesMu.Lock()
		lines = append(lines, line)
		linesMu.Unlock()
		match := cloudflaredURLPattern.FindString(line)
		if match == "" {
			return false
		}
		handle.reportReady(match, "ephemeral", "")
		return true
	}
	handle.cmd.Stdout = writer
	handle.cmd.Stderr = writer
	handle.cmd.SysProcAttr = proc.OwnProcessGroup(handle.cmd.SysProcAttr)
	if err := handle.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	handle.reader = reader
	handle.identity = proc.CaptureProcessIdentity(handle.cmd.Process.Pid)
	if handle.identity == "" {
		_ = handle.cmd.Process.Kill()
		t.Fatal("could not capture tunnel CLI identity")
	}
	// Keep writer open in the test process as an unrelated holder of the output pipe.
	go handle.waitProcess()
	go handle.runScanner(reader)

	select {
	case url := <-ready:
		if url != "https://tail-test.trycloudflare.com" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not become ready")
	}
	select {
	case message := <-closed:
		if message != "Tunnel process exited" {
			t.Fatalf("OnClosed message = %q, want natural process exit", message)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel CLI did not report OnClosed while an unrelated writer held the output pipe")
	}
	select {
	case <-handle.done:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel CLI scanner did not finish after bounded output drain")
	}
	linesMu.Lock()
	got := strings.Join(lines, "\n")
	linesMu.Unlock()
	if !strings.Contains(got, "TRAILING-OUTPUT") {
		t.Fatalf("trailing output before process exit was lost: %q", got)
	}
	if _, err := writer.Stat(); err != nil {
		t.Fatalf("unrelated writer was closed: %v", err)
	}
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
