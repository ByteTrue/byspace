package server

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
	case "script-hold":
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
	case "cloudflared-stdin-gated-ready":
		if len(args) > 0 && args[0] == "--version" {
			fmt.Println("cloudflared version 2026.1.0")
			return 0
		}
		if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err != nil {
			return 2
		}
		fmt.Println("INF |  https://stdin-gated-test.trycloudflare.com  |")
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
	t.Cleanup(func() {
		if handle.cmd != nil && handle.cmd.Process != nil {
			_ = handle.cmd.Process.Kill()
		}
		for range 3 {
			_ = closeTunnelHandleAndWait(handle)
		}
	})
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
	if err := closeTunnelHandleAndWait(handle); err != nil {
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

func TestBuiltinTunnelCloseSuppressesCallbacksWhileShutdownInProgress(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-stdin-gated-ready")
	stdinReader, stdinWriter, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := proc.Command(binary)
	cmd.Stdin = stdinReader
	shutdownErr := errors.New("transient shutdown failure")
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseShutdown := func() { releaseOnce.Do(func() { close(release) }) }
	var writerOnce sync.Once
	closeWriter := func() { writerOnce.Do(func() { _ = stdinWriter.Close() }) }
	defer closeWriter()
	defer releaseShutdown()
	var calls atomic.Int32
	shutdown := func(pid int, done <-chan struct{}, identity string) error {
		call := calls.Add(1)
		if call == 1 {
			close(entered)
			<-release
			return shutdownErr
		}
		if call == 2 {
			return nil
		}
		return proc.ShutdownProcessTree(pid, done, identity)
	}
	ready := make(chan string, 1)
	closed := make(chan string, 2)
	closeFailed := make(chan string, 2)
	handle, err := startTunnelCLIProcessWithShutdown(cmd, context.Background(), tunnelExposureProviderEvents{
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
		closeWriter()
		_ = stdinReader.Close()
		t.Fatal(err)
	}
	_ = stdinReader.Close()
	t.Cleanup(func() {
		releaseShutdown()
		closeWriter()
		if handle.cmd != nil && handle.cmd.Process != nil {
			_ = handle.cmd.Process.Kill()
		}
		for range 3 {
			_ = closeTunnelHandleAndWait(handle)
		}
		if handle.done != nil {
			select {
			case <-handle.done:
			case <-time.After(5 * time.Second):
			}
		}
	})
	closeDone := make(chan error, 1)
	go func() { closeDone <- handle.Close() }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("Close never entered process tree shutdown")
	}
	if _, err := stdinWriter.WriteString("go\n"); err != nil {
		t.Fatal(err)
	}
	closeWriter()
	releaseShutdown()
	select {
	case err := <-closeDone:
		if !errors.Is(err, shutdownErr) {
			t.Fatalf("failed Close error = %v, want %v", err, shutdownErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return its shutdown failure")
	}
	select {
	case message := <-closed:
		if message != "" {
			t.Fatalf("natural close callback leaked unexpected error: %q", message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close race dropped the terminal acknowledgement")
	}
	if err := closeTunnelHandleAndWait(handle); err != nil {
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
	select {
	case message := <-closed:
		t.Fatalf("duplicate close callback after retry: %q", message)
	default:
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
	t.Cleanup(func() {
		cancel()
		if handle.cmd != nil && handle.cmd.Process != nil {
			_ = handle.cmd.Process.Kill()
		}
		for range 3 {
			_ = closeTunnelHandleAndWait(handle)
		}
		if handle.done != nil {
			select {
			case <-handle.done:
			case <-time.After(5 * time.Second):
			}
		}
	})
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
	go func() { closeDone <- closeTunnelHandleAndWait(handle) }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("joined Close error = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not join the context watcher after cancellation")
	}
	select {
	case <-handle.watchDone:
	default:
		t.Fatal("CloseAndWait returned before the context watcher exited")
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

func closeTunnelHandleAndWait(handle *tunnelCLIProcessHandle) error {
	if waiter, ok := any(handle).(interface{ CloseAndWait() error }); ok {
		return waiter.CloseAndWait()
	}
	err := handle.Close()
	if err == nil && handle.done != nil {
		<-handle.done
	}
	return err
}

func TestBuiltinTunnelContextWatcherSurfacesCleanupFailureAndRetriesClose(t *testing.T) {
	binary := writeFakeCLI(t, "cloudflared-ready")
	ctx, cancel := context.WithCancel(context.Background())
	shutdownErr := errors.New("context watcher cleanup failed")
	var calls atomic.Int32
	shutdown := func(pid int, done <-chan struct{}, identity string) error {
		if calls.Add(1) == 1 {
			return shutdownErr
		}
		return proc.ShutdownProcessTree(pid, done, identity)
	}
	ready := make(chan string, 1)
	closed := make(chan string, 1)
	closeFailed := make(chan string, 1)
	handle, err := startTunnelCLIProcessWithShutdown(proc.Command(binary), ctx, tunnelExposureProviderEvents{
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
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if handle.cmd != nil && handle.cmd.Process != nil {
			_ = handle.cmd.Process.Kill()
		}
		for range 3 {
			_ = closeTunnelHandleAndWait(handle)
		}
		if handle.done != nil {
			select {
			case <-handle.done:
			case <-time.After(5 * time.Second):
			}
		}
	})
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel CLI did not report ready")
	}
	cancel()
	var message string
	select {
	case message = <-closeFailed:
	case <-time.After(3 * time.Second):
		t.Fatal("context watcher cleanup failure was not surfaced")
	}
	if !strings.Contains(message, shutdownErr.Error()) {
		t.Fatalf("cleanup failure message = %q, want %q", message, shutdownErr.Error())
	}
	select {
	case ordinary := <-closed:
		t.Fatalf("cleanup failure also emitted ordinary OnClosed: %q", ordinary)
	default:
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("shutdown calls before retry = %d, want 1", got)
	}
	if err := closeTunnelHandleAndWait(handle); err != nil {
		t.Fatalf("retry Close error = %v, want nil", err)
	}
	if got := calls.Load(); got < 2 {
		t.Fatalf("shutdown calls after retry = %d, want retry attempt", got)
	}
	select {
	case ordinary := <-closed:
		t.Fatalf("retried close after cleanup failure emitted ordinary OnClosed: %q", ordinary)
	default:
	}
	select {
	case <-handle.watchDone:
	default:
		t.Fatal("retried Close did not join the context watcher")
	}
}

func TestBuiltinTunnelCloseRacePreservesTerminalOutcome(t *testing.T) {
	tests := []struct {
		name       string
		secondErr  error
		wantClosed bool
	}{
		{name: "successful natural cleanup emits closed", wantClosed: true},
		{name: "failed natural cleanup emits close failed", secondErr: errors.New("natural cleanup also failed")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			binary := writeFakeCLI(t, "cloudflared-stdin-gated-ready")
			stdinReader, stdinWriter, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			cmd := proc.Command(binary)
			cmd.Stdin = stdinReader
			shutdownErr := errors.New("explicit close failed")
			var calls atomic.Int32
			shutdownEntered := make(chan struct{})
			releaseShutdown := make(chan struct{})
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(releaseShutdown) }) }
			var writerOnce sync.Once
			closeWriter := func() { writerOnce.Do(func() { _ = stdinWriter.Close() }) }
			defer closeWriter()
			defer release()
			shutdown := func(_ int, _ <-chan struct{}, _ string) error {
				switch calls.Add(1) {
				case 1:
					close(shutdownEntered)
					<-releaseShutdown
					return shutdownErr
				case 2:
					return tc.secondErr
				default:
					return nil
				}
			}
			ready := make(chan string, 1)
			closed := make(chan string, 1)
			closeFailed := make(chan string, 1)
			handle, err := startTunnelCLIProcessWithShutdown(cmd, context.Background(), tunnelExposureProviderEvents{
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
				closeWriter()
				_ = stdinReader.Close()
				t.Fatal(err)
			}
			_ = stdinReader.Close()
			t.Cleanup(func() {
				release()
				closeWriter()
				if handle.cmd != nil && handle.cmd.Process != nil {
					_ = handle.cmd.Process.Kill()
				}
				for range 3 {
					_ = closeTunnelHandleAndWait(handle)
				}
				if handle.done != nil {
					select {
					case <-handle.done:
					case <-time.After(5 * time.Second):
					}
				}
			})
			closeResult := make(chan error, 1)
			go func() { closeResult <- handle.Close() }()
			select {
			case <-shutdownEntered:
			case <-time.After(5 * time.Second):
				t.Fatal("explicit Close never entered process tree shutdown")
			}
			if _, err := stdinWriter.WriteString("go\n"); err != nil {
				t.Fatal(err)
			}
			closeWriter()
			release()
			select {
			case err := <-closeResult:
				if !errors.Is(err, shutdownErr) {
					t.Fatalf("explicit Close error = %v, want %v", err, shutdownErr)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("explicit Close did not return its shutdown error")
			}
			if tc.wantClosed {
				select {
				case message := <-closed:
					if message != "" {
						t.Fatalf("OnClosed message = %q, want empty close acknowledgement", message)
					}
				case <-time.After(3 * time.Second):
					t.Fatal("close race silently dropped the terminal OnClosed callback")
				}
				select {
				case message := <-closeFailed:
					t.Fatalf("successful natural cleanup also emitted OnCloseFailed: %q", message)
				default:
				}
			} else {
				var message string
				select {
				case message = <-closeFailed:
				case <-time.After(3 * time.Second):
					t.Fatal("close race silently dropped the terminal OnCloseFailed callback")
				}
				if !strings.Contains(message, tc.secondErr.Error()) {
					t.Fatalf("close failure message = %q, want %q", message, tc.secondErr.Error())
				}
				select {
				case ordinary := <-closed:
					t.Fatalf("failed natural cleanup also emitted OnClosed: %q", ordinary)
				default:
				}
			}
			if err := closeTunnelHandleAndWait(handle); err != nil {
				t.Fatalf("retry Close error = %v, want nil", err)
			}
			select {
			case <-handle.done:
			default:
				t.Fatal("CloseAndWait did not join the scanner")
			}
			select {
			case <-handle.watchDone:
			default:
				t.Fatal("CloseAndWait did not join the context watcher")
			}
		})
	}
}

func TestBuiltinTunnelCloseAndWaitJoinsBlockedEventCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer writer.Close()
		callbackEntered := make(chan struct{})
		releaseCallback := make(chan struct{})
		var releaseCallbackOnce sync.Once
		releaseCallbackFn := func() { releaseCallbackOnce.Do(func() { close(releaseCallback) }) }
		defer releaseCallbackFn()
		callbackExited := make(chan struct{})
		reentrantResult := make(chan error, 1)
		var handle *tunnelCLIProcessHandle
		handle = &tunnelCLIProcessHandle{
			reader:      reader,
			processDone: make(chan struct{}),
			done:        make(chan struct{}),
			waitDone:    make(chan struct{}),
			watchDone:   make(chan struct{}),
			events: tunnelExposureProviderEvents{
				OnEvent: func(state, _, _, _, _ string) {
					if state != "ready" {
						return
					}
					close(callbackEntered)
					reentrantResult <- handle.Close()
					<-releaseCallback
					close(callbackExited)
				},
			},
		}
		handle.onLine = func(line string) bool {
			match := cloudflaredURLPattern.FindString(line)
			if match == "" {
				return false
			}
			handle.reportReady(match, "ephemeral", "")
			return true
		}
		close(handle.processDone)
		close(handle.waitDone)
		close(handle.watchDone)
		go handle.runScanner(reader)
		go func() {
			_, _ = io.WriteString(writer, "INF |  https://callback-barrier.trycloudflare.com  |\n")
		}()
		<-callbackEntered
		if err := <-reentrantResult; err != nil {
			t.Fatalf("reentrant Close error = %v, want nil", err)
		}
		closeDone := make(chan error, 1)
		go func() { closeDone <- handle.CloseAndWait() }()
		synctest.Wait()
		select {
		case err := <-closeDone:
			t.Fatalf("CloseAndWait returned while the event callback was still blocked: %v", err)
		default:
		}
		releaseCallbackFn()
		if err := <-closeDone; err != nil {
			t.Fatalf("CloseAndWait error = %v, want nil", err)
		}
		select {
		case <-callbackExited:
		default:
			t.Fatal("CloseAndWait returned before the event callback finished")
		}
	})
}

func TestBuiltinTunnelContextWatcherRetrySuccessNotMaskedByStaleNaturalCleanupFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		binary := writeFakeCLI(t, "cloudflared-exit-tail")
		naturalErr := errors.New("natural process-tree cleanup failed")
		attemptOneEntered := make(chan struct{})
		releaseAttemptOne := make(chan struct{})
		attemptTwoEntered := make(chan struct{})
		releaseAttemptTwo := make(chan struct{})
		var releaseOneOnce, releaseTwoOnce sync.Once
		releaseOne := func() { releaseOneOnce.Do(func() { close(releaseAttemptOne) }) }
		releaseTwo := func() { releaseTwoOnce.Do(func() { close(releaseAttemptTwo) }) }
		defer releaseOne()
		defer releaseTwo()
		var calls atomic.Int32
		shutdown := func(int, <-chan struct{}, string) error {
			switch calls.Add(1) {
			case 1:
				close(attemptOneEntered)
				<-releaseAttemptOne
				return naturalErr
			case 2:
				close(attemptTwoEntered)
				<-releaseAttemptTwo
				return nil
			default:
				return nil
			}
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ready := make(chan string, 1)
		closed := make(chan string, 1)
		closeFailed := make(chan string, 1)
		handle, err := startTunnelCLIProcessWithShutdown(proc.Command(binary), ctx, tunnelExposureProviderEvents{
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
		t.Cleanup(func() {
			releaseOne()
			releaseTwo()
			if handle.cmd != nil && handle.cmd.Process != nil {
				_ = handle.cmd.Process.Kill()
			}
			_ = closeTunnelHandleAndWait(handle)
		})
		select {
		case <-ready:
		case <-time.After(5 * time.Second):
			t.Fatal("tunnel CLI did not report ready")
		}
		select {
		case <-attemptOneEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("natural exit cleanup never started")
		}
		cancel()
		releaseOne()
		select {
		case <-attemptTwoEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("context watcher did not retry process-tree cleanup")
		}
		synctest.Wait()
		select {
		case message := <-closeFailed:
			t.Fatalf("stale natural cleanup failure emitted while watcher cleanup was still running: %q", message)
		default:
		}
		releaseTwo()
		synctest.Wait()
		select {
		case message := <-closed:
			if message != "" {
				t.Fatalf("successful watcher retry closed with error message %q", message)
			}
		case message := <-closeFailed:
			t.Fatalf("successful watcher retry still reported cleanup failure: %q", message)
		default:
			t.Fatal("successful watcher retry did not emit the terminal close acknowledgement")
		}
		if err := handle.CloseAndWait(); err != nil {
			t.Fatalf("CloseAndWait error = %v, want nil", err)
		}
		select {
		case <-handle.watchDone:
		default:
			t.Fatal("CloseAndWait returned before the context watcher exited")
		}
		select {
		case message := <-closed:
			t.Fatalf("duplicate terminal close callback: %q", message)
		default:
		}
	})
}

func TestBuiltinTunnelCloseAndWaitJoinsRunningContextWatcher(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		closeErr := errors.New("context watcher cleanup failed")
		var calls atomic.Int32
		callbackEntered := make(chan struct{})
		releaseCallback := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseCallback) }) }
		defer release()
		callbackDone := make(chan string, 1)
		processorDone := make(chan struct{})
		defer close(processorDone)
		waitDone := make(chan struct{})
		close(waitDone)
		done := make(chan struct{})
		watchDone := make(chan struct{})
		cmd := proc.Command("fake-tunnel-cli")
		cmd.Process = &os.Process{Pid: os.Getpid()}
		handle := &tunnelCLIProcessHandle{
			cmd:         cmd,
			context:     ctx,
			processDone: processorDone,
			done:        done,
			waitDone:    waitDone,
			watchDone:   watchDone,
			events: tunnelExposureProviderEvents{
				OnCloseFailed: func(message string) {
					close(callbackEntered)
					<-releaseCallback
					callbackDone <- message
				},
			},
			shutdownProcessTree: func(int, <-chan struct{}, string) error {
				if calls.Add(1) == 1 {
					return closeErr
				}
				return nil
			},
		}
		go handle.watchContext(ctx)
		select {
		case <-callbackEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("context watcher cleanup failure did not enter its terminal callback")
		}
		close(done)
		closeDone := make(chan error, 1)
		go func() { closeDone <- handle.CloseAndWait() }()
		synctest.Wait()
		select {
		case err := <-closeDone:
			t.Fatalf("CloseAndWait returned while the context watcher was still delivering its callback: %v", err)
		default:
		}
		release()
		select {
		case err := <-closeDone:
			if err != nil {
				t.Fatalf("CloseAndWait error = %v, want nil", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("CloseAndWait did not return after the context watcher callback exited")
		}
		select {
		case <-watchDone:
		default:
			t.Fatal("CloseAndWait returned before the context watcher exited")
		}
		select {
		case message := <-callbackDone:
			if !strings.Contains(message, closeErr.Error()) {
				t.Fatalf("close-failed message = %q, want %q", message, closeErr.Error())
			}
		default:
			t.Fatal("context watcher failure callback did not complete")
		}
	})
}

func TestBuiltinTailscaleFunnelFailedCleanupRetainsPortUntilRetrySucceeds(t *testing.T) {
	binary := writeFakeCLI(t, "tailscale-running")
	t.Setenv("BYSPACE_TAILSCALE_PATH", binary)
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
	handle, err := provider.Open(context.Background(), "exp_tailscale_retry", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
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
	if !ok {
		t.Fatal("tailscale provider did not return a CLI process handle")
	}
	t.Cleanup(func() {
		if cli.cmd != nil && cli.cmd.Process != nil {
			_ = cli.cmd.Process.Kill()
		}
		for range 3 {
			_ = closeTunnelHandleAndWait(cli)
		}
	})
	select {
	case url := <-ready:
		if url != "https://devbox.tailnet.ts.net" {
			t.Fatalf("ready url = %q", url)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Tailscale Funnel did not become ready")
	}
	shutdownErr := errors.New("process tree still alive after forced shutdown")
	var calls atomic.Int32
	cli.shutdownProcessTree = func(int, <-chan struct{}, string) error {
		if calls.Add(1) == 1 {
			return shutdownErr
		}
		return nil
	}
	if err := handle.Close(); !errors.Is(err, shutdownErr) {
		t.Fatalf("failed Close error = %v, want %v", err, shutdownErr)
	}
	tailscalePortMu.Lock()
	_, reservedAfterFailure := tailscaleReservedPorts[443]
	tailscalePortMu.Unlock()
	if !reservedAfterFailure {
		t.Fatal("failed cleanup released Tailscale Funnel port 443")
	}
	otherPort, err := allocateTailscaleFunnelPort(map[int]bool{}, "exp_other")
	if err != nil || otherPort != 8443 {
		t.Fatalf("allocation during failed retry = %d, %v; want 8443 because 443 is still owned", otherPort, err)
	}
	releaseTailscaleFunnelPort(otherPort, "exp_other")
	if err := handle.Close(); err != nil {
		t.Fatalf("successful retry Close error = %v, want nil", err)
	}
	tailscalePortMu.Lock()
	_, reservedAfterRetry := tailscaleReservedPorts[443]
	tailscalePortMu.Unlock()
	if reservedAfterRetry {
		t.Fatal("successful cleanup retry did not release Tailscale Funnel port 443")
	}
	reused, err := allocateTailscaleFunnelPort(map[int]bool{}, "exp_next")
	if err != nil || reused != 443 {
		t.Fatalf("port after successful cleanup = %d, %v; want 443", reused, err)
	}
	releaseTailscaleFunnelPort(reused, "exp_next")
}

func TestBuiltinTailscaleFunnelNaturalCleanupFailureKeepsPortReservedUntilRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		binary := writeFakeCLI(t, "tailscale-running")
		t.Setenv("BYSPACE_TAILSCALE_PATH", binary)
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
		closeFailed := make(chan string, 1)
		handle, err := provider.Open(context.Background(), "exp_ts_natural", map[string]any{"host": "127.0.0.1", "port": 3000}, tunnelExposureProviderEvents{
			OnEvent: func(state, url, _, _, _ string) {
				if state == "ready" {
					ready <- url
				}
			},
			OnCloseFailed: func(message string) { closeFailed <- message },
		})
		if err != nil {
			t.Fatal(err)
		}
		cli := handle.(*tunnelCLIProcessHandle)
		t.Cleanup(func() {
			if cli.cmd != nil && cli.cmd.Process != nil {
				_ = cli.cmd.Process.Kill()
			}
			_ = closeTunnelHandleAndWait(cli)
		})
		select {
		case url := <-ready:
			if url != "https://devbox.tailnet.ts.net" {
				t.Fatalf("ready url = %q", url)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Tailscale Funnel did not become ready")
		}
		shutdownErr := errors.New("natural process-tree cleanup failed")
		cli.shutdownMu.Lock()
		cli.shutdownProcessTree = func(int, <-chan struct{}, string) error { return shutdownErr }
		_ = cli.cmd.Process.Kill()
		cli.shutdownMu.Unlock()
		select {
		case message := <-closeFailed:
			if !strings.Contains(message, shutdownErr.Error()) {
				t.Fatalf("natural cleanup failure message = %q, want %q", message, shutdownErr.Error())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("natural exit cleanup failure was not reported")
		}
		synctest.Wait()
		tailscalePortMu.Lock()
		owner, reserved := tailscaleReservedPorts[443]
		tailscalePortMu.Unlock()
		if !reserved || owner != "exp_ts_natural" {
			t.Fatalf("port 443 after failed natural cleanup: reserved=%v owner=%q, want retained by exp_ts_natural", reserved, owner)
		}
		otherPort, err := allocateTailscaleFunnelPort(map[int]bool{}, "exp_other")
		if err != nil || otherPort != 8443 {
			t.Fatalf("allocation during failed natural retry = %d, %v; want 8443 because 443 is still owned", otherPort, err)
		}
		releaseTailscaleFunnelPort(otherPort, "exp_other")
		cli.shutdownMu.Lock()
		cli.shutdownProcessTree = func(int, <-chan struct{}, string) error { return nil }
		cli.shutdownMu.Unlock()
		if err := handle.Close(); err != nil {
			t.Fatalf("retry Close error = %v, want nil", err)
		}
		tailscalePortMu.Lock()
		_, stillReserved := tailscaleReservedPorts[443]
		tailscalePortMu.Unlock()
		if stillReserved {
			t.Fatal("successful retry did not release port 443")
		}
		reused, err := allocateTailscaleFunnelPort(map[int]bool{}, "exp_next")
		if err != nil || reused != 443 {
			t.Fatalf("port after retry = %d, %v; want 443", reused, err)
		}
		releaseTailscaleFunnelPort(reused, "exp_next")
	})
}
