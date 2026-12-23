package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/e2ee"
)

func runFakeSSHHelper() int {
	args := os.Args[1:]
	if argsFile := os.Getenv("BYSPACE_TEST_FAKE_SSH_ARGS"); argsFile != "" {
		file, err := os.OpenFile(argsFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintln(file, strings.Join(args, "|"))
			_ = file.Close()
		}
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "ssh: no arguments")
		return 255
	}
	host := args[len(args)-1]
	if strings.Contains(host, "bad-auth") {
		fmt.Fprintln(os.Stderr, "Permission denied (publickey).")
		return 255
	}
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

type testRelayWSAdapter struct {
	ws *websocket.Conn
	mu sync.Mutex
}

func (a *testRelayWSAdapter) SendText(text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ws.Write(ctx, websocket.MessageText, []byte(text))
}

func (a *testRelayWSAdapter) SendBinary(data []byte) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return a.ws.Write(ctx, websocket.MessageBinary, data)
}

func (a *testRelayWSAdapter) Close(code int, reason string) error {
	return a.ws.Close(websocket.StatusCode(code), reason)
}

func TestHostLinkRelayUsesPinnedE2EEAndV3RouteID(t *testing.T) {
	const routeID = "rt-2nrmx77olntinarpfhkhs7win5pheswrd3tjcup6foc3uqkiz4dq"
	keys, err := e2ee.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var gotServerID, gotRole, gotVersion string
	var gotHello map[string]any
	var relayErr string
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotServerID = r.URL.Query().Get("serverId")
		gotRole = r.URL.Query().Get("role")
		gotVersion = r.URL.Query().Get("v")
		mu.Unlock()
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		adapter := &testRelayWSAdapter{ws: ws}
		session := e2ee.NewDaemonSession(adapter, keys)
		for {
			mt, raw, err := ws.Read(r.Context())
			if err != nil {
				return
			}
			plain, err := session.Receive(e2ee.Frame{Data: raw, IsBinary: mt == websocket.MessageBinary})
			if err != nil {
				mu.Lock()
				relayErr = err.Error()
				mu.Unlock()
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
						"status": "server_info", "serverId": "srv_relay_fake", "hostname": "relay-fake",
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

	_, tsA, _ := hostTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(tsA.URL, "http")+"/ws", "relay-owner")
	connection := "relay://" + strings.TrimPrefix(relay.URL, "http://") + "/srv_relay_original?key=" +
		url.QueryEscape(e2ee.ExportKey(keys.PublicKey)) + "&route=" + routeID + "&ssl=false&security=protected"
	hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.add.request", "requestId": "relay_add",
		"input": map[string]any{"connection": connection},
	}, "hosts.add.response")
	online := waitForHost(t, ctx, ws, 0, func(host map[string]any) bool {
		return host["status"] == "online" && host["serverId"] == "srv_relay_fake"
	})
	if online["error"] != nil {
		t.Fatalf("relay host = %+v", online)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotServerID != routeID || gotRole != "client" || gotVersion != "2" {
		t.Fatalf("relay query serverId=%q role=%q v=%q", gotServerID, gotRole, gotVersion)
	}
	if gotHello == nil || gotHello["hostLink"] != true {
		t.Fatalf("decrypted hello = %+v (relay err %q)", gotHello, relayErr)
	}
}
