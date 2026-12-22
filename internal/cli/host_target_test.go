package cli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/e2ee"
	"github.com/ByteTrue/byspace/internal/server"
)

func runFakeSSHForCLITest() int {
	args := os.Args[1:]
	target := ""
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-W" {
			target = args[i+1]
		}
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "ssh: missing -W target")
		return 255
	}
	conn, err := net.Dial("tcp", target)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ssh: "+err.Error())
		return 255
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		_ = conn.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(os.Stdout, conn)
	return 0
}

func TestCLIDialsPipeAndTCPHostTargets(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "")

	if runtime.GOOS != "windows" {
		srv, err := server.New(server.Options{HomeDir: t.TempDir(), Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		socketPath := filepath.Join(t.TempDir(), "byspace-cli.sock")
		listener, err := net.Listen("unix", socketPath)
		if err != nil {
			t.Skipf("unix sockets unavailable: %v", err)
		}
		httpServer := &http.Server{Handler: srv}
		go func() { _ = httpServer.Serve(listener) }()
		t.Cleanup(func() {
			_ = httpServer.Close()
			_ = listener.Close()
		})
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ws, err := dialDaemonWS(ctx, "pipe://"+socketPath)
		cancel()
		if err != nil {
			t.Fatalf("dial pipe target: %v", err)
		}
		info := serverInfoFor(ws)
		_ = ws.CloseNow()
		if info == nil || info["serverId"] != srv.ServerID() {
			t.Fatalf("pipe target server_info = %#v", info)
		}
	}

	t.Setenv("BYSPACE_PASSWORD", "cli-secret")
	srv, err := server.New(server.Options{HomeDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	addr := strings.TrimPrefix(ts.URL, "http://")
	t.Setenv("BYSPACE_PASSWORD", "")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	ws, err := dialDaemonWS(ctx, "tcp://"+addr+"?password=cli-secret")
	cancel()
	if err != nil {
		t.Fatalf("dial tcp URI with embedded password: %v", err)
	}
	info := serverInfoFor(ws)
	_ = ws.CloseNow()
	if info == nil || info["serverId"] != srv.ServerID() {
		t.Fatalf("tcp URI server_info = %#v", info)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := dialDaemonWS(ctx, "tcp://"+addr); err == nil || !strings.Contains(err.Error(), "Password required") {
		t.Fatalf("tcp URI without password error = %v", err)
	}
}

func TestCLIDialsSSHHostTarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake ssh is unix-only")
	}
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "ssh-cli-secret")
	dest, err := server.New(server.Options{HomeDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dest.Close() })
	ts := httptest.NewServer(dest)
	t.Cleanup(ts.Close)
	t.Setenv("BYSPACE_PASSWORD", "")

	binDir := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexport BYSPACE_FAKE_SSH_HELPER=1\nexec \"" + exe + "\" \"$@\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "ssh"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	addr := strings.TrimPrefix(ts.URL, "http://")
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ws, err := dialDaemonWS(ctx, "ssh://deploy@127.0.0.1:2222?daemonPort="+port+"&password=ssh-cli-secret")
	if err != nil {
		t.Fatalf("dial ssh target: %v", err)
	}
	info := serverInfoFor(ws)
	_ = ws.CloseNow()
	if info == nil || info["serverId"] != dest.ServerID() {
		t.Fatalf("ssh target server_info = %#v", info)
	}
}

type cliTestRelayAdapter struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func (a *cliTestRelayAdapter) SendText(text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ws.Write(ctx, websocket.MessageText, []byte(text))
}

func (a *cliTestRelayAdapter) SendBinary(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ws.Write(ctx, websocket.MessageBinary, data)
}

func (a *cliTestRelayAdapter) Close(code int, reason string) error {
	return a.ws.Close(websocket.StatusCode(code), reason)
}

func TestCLIDialsRelayOfferWithPinnedE2EEAndV3Route(t *testing.T) {
	const routeID = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "")

	keys, err := e2ee.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var dialedServerID string
	var gotHello map[string]any
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dialedServerID = r.URL.Query().Get("serverId")
		mu.Unlock()
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		adapter := &cliTestRelayAdapter{ws: ws}
		session := e2ee.NewDaemonSession(adapter, keys)
		for {
			mt, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			plain, err := session.Receive(e2ee.Frame{Data: raw, IsBinary: mt == websocket.MessageBinary})
			if err != nil {
				return
			}
			if plain == nil || plain.IsBinary {
				continue
			}
			var envelope map[string]any
			if err := json.Unmarshal(plain.Data, &envelope); err != nil || envelope["type"] != "hello" {
				continue
			}
			mu.Lock()
			gotHello = envelope
			mu.Unlock()
			info, _ := json.Marshal(map[string]any{
				"type": "session",
				"message": map[string]any{
					"type": "status",
					"payload": map[string]any{
						"status": "server_info", "serverId": "srv_cli_relay", "hostname": "relay-host",
						"version": "0.1.0",
						"features": map[string]any{
							"connectedHosts": true, "hostMultiplexing": true,
						},
					},
				},
			})
			if err := session.Send(e2ee.Frame{Data: info}); err != nil {
				return
			}
		}
	}))
	t.Cleanup(relay.Close)

	offer := map[string]any{
		"v": 3, "serverId": "srv_cli_original", "daemonPublicKeyB64": e2ee.ExportKey(keys.PublicKey),
		"relay": map[string]any{
			"endpoint": strings.TrimPrefix(relay.URL, "http://"),
			"useTls":   false,
			"routeId":  routeID,
		},
		"minimumSecurityMode": "protected",
		"invite":              "inv_cli",
	}
	rawOffer, _ := json.Marshal(offer)
	offerURL := "https://app.byspace.cc.cd/#offer=" + base64.RawURLEncoding.EncodeToString(rawOffer)
	// The relay URI path also exercises the v3 route query grammar.
	relayURI := "relay://" + strings.TrimPrefix(relay.URL, "http://") + "/srv_cli_original?key=" +
		url.QueryEscape(e2ee.ExportKey(keys.PublicKey)) + "&route=" + routeID + "&ssl=false&security=protected&invite=inv_cli"

	for _, target := range []string{offerURL, relayURI} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		ws, err := dialDaemonWS(ctx, target)
		cancel()
		if err != nil {
			t.Fatalf("dial relay target %q: %v", target, err)
		}
		info := serverInfoFor(ws)
		_ = ws.CloseNow()
		if info == nil || info["serverId"] != "srv_cli_relay" {
			t.Fatalf("relay target %q server_info = %#v", target, info)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if dialedServerID != routeID {
		t.Fatalf("relay serverId query = %q, want routeId %q", dialedServerID, routeID)
	}
	if gotHello == nil || gotHello["invite"] != "inv_cli" {
		t.Fatalf("decrypted hello = %+v", gotHello)
	}
}
