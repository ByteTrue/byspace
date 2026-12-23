package server

import (
	"context"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
)

func TestDaemonTailscaleStatusAndToggleRPC(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	srv.mu.Lock()
	srv.listenAddr = "127.0.0.1:6777"
	srv.getTailscaleNetwork = func() daemon.TailscaleNetwork {
		return daemon.TailscaleNetwork{Addresses: []string{"100.64.0.1"}, OtherAddresses: map[string]struct{}{}}
	}
	srv.mu.Unlock()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "owner-app")

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "daemon.get_status.request", "requestId": "status_1"})
	status := readUntilSessionType(t, ctx, ws, "daemon.get_status.response", "")
	tailscale, ok := status["tailscale"].(map[string]any)
	if !ok || tailscale["state"] != "off" || tailscale["ip"] != "100.64.0.1" || tailscale["address"] != nil {
		t.Fatalf("initial tailscale status = %+v", status["tailscale"])
	}
	if extra := status["extraListeners"].([]any); len(extra) != 0 {
		t.Fatalf("initial extra listeners = %+v", extra)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.tailscale.set.request", "requestId": "enable_1", "enabled": true,
	})
	enabled := readUntilSessionType(t, ctx, ws, "daemon.tailscale.set.response", "")
	if enabled["confirmationRequired"] != false {
		t.Fatalf("enable response = %+v", enabled)
	}
	tailscale = enabled["tailscale"].(map[string]any)
	if tailscale["state"] != "on" || tailscale["address"] != "100.64.0.1:6777" {
		t.Fatalf("enabled tailscale = %+v", tailscale)
	}
	extra := enabled["extraListeners"].([]any)
	if len(extra) != 1 || extra[0].(map[string]any)["address"] != "100.64.0.1:6777" {
		t.Fatalf("enabled extra listeners = %+v", extra)
	}
	persisted := srv.Store().PersistedListenAddr()
	if persisted != "127.0.0.1:6777,100.64.0.1:6777" {
		t.Fatalf("persisted listen = %q", persisted)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "daemon.get_status.request", "requestId": "status_2"})
	status = readUntilSessionType(t, ctx, ws, "daemon.get_status.response", "")
	tailscale = status["tailscale"].(map[string]any)
	if tailscale["state"] != "on" || tailscale["address"] != "100.64.0.1:6777" {
		t.Fatalf("status after enable = %+v", status)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.tailscale.set.request", "requestId": "disable_1", "enabled": false,
	})
	disabled := readUntilSessionType(t, ctx, ws, "daemon.tailscale.set.response", "")
	tailscale = disabled["tailscale"].(map[string]any)
	if disabled["confirmationRequired"] != false || tailscale["state"] != "off" || tailscale["address"] != nil {
		t.Fatalf("disable response = %+v", disabled)
	}
	if persisted := srv.Store().PersistedListenAddr(); persisted != "127.0.0.1:6777" {
		t.Fatalf("persisted listen after disable = %q", persisted)
	}
}

func TestTailscaleAttachedListenerTransportAndDisconnectConfirmation(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	network := daemon.TailscaleNetwork{Addresses: []string{"::1"}, OtherAddresses: map[string]struct{}{}}
	networkGetter := func() daemon.TailscaleNetwork { return network }
	main := daemon.ListenTarget{Kind: "tcp", Host: "127.0.0.1", Port: port}
	startup := "127.0.0.1:" + strconv.Itoa(port)
	listeners := daemon.NewDaemonListeners(srv, startup, false, func() daemon.ListenTarget { return main }, networkGetter, 25*time.Millisecond)
	srv.SetListeners(listeners)
	srv.mu.Lock()
	srv.listenAddr = startup
	srv.getTailscaleNetwork = networkGetter
	srv.mu.Unlock()
	t.Cleanup(listeners.Stop)

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	mainWS := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "main-app")
	sendSessionFrame(t, ctx, mainWS, map[string]any{
		"type": "daemon.tailscale.set.request", "requestId": "enable_1", "enabled": true,
	})
	enabled := readUntilSessionType(t, ctx, mainWS, "daemon.tailscale.set.response", "")
	address := "[::1]:" + strconv.Itoa(port)
	tailscale := enabled["tailscale"].(map[string]any)
	if tailscale["state"] != "on" || tailscale["address"] != address {
		t.Fatalf("enabled = %+v", enabled)
	}

	tailscaleWS := dialOpenSession(t, ctx, "ws://"+address+"/ws", "tailscale-app")
	sendSessionFrame(t, ctx, mainWS, map[string]any{"type": "daemon.clients.list.request", "requestId": "clients_1"})
	clients := readUntilSessionType(t, ctx, mainWS, "daemon.clients.list.response", "")
	foundTailscale := false
	for _, raw := range clients["sessions"].([]any) {
		session := raw.(map[string]any)
		if session["transport"] == "tailscale" {
			foundTailscale = true
		}
	}
	if !foundTailscale {
		t.Fatalf("no tailscale transport in clients: %+v", clients)
	}

	sendSessionFrame(t, ctx, tailscaleWS, map[string]any{"type": "daemon.get_status.request", "requestId": "status_ts"})
	tsStatus := readUntilSessionType(t, ctx, tailscaleWS, "daemon.get_status.response", "")
	if tsStatus["tailscale"].(map[string]any)["disconnectsCurrentConnection"] != true {
		t.Fatalf("tailscale status = %+v", tsStatus["tailscale"])
	}

	sendSessionFrame(t, ctx, tailscaleWS, map[string]any{
		"type": "daemon.tailscale.set.request", "requestId": "disable_1", "enabled": false,
	})
	confirm := readUntilSessionType(t, ctx, tailscaleWS, "daemon.tailscale.set.response", "")
	if confirm["confirmationRequired"] != true {
		t.Fatalf("unconfirmed disable = %+v", confirm)
	}
	if srv.Store().PersistedListenAddr() != startup+","+address {
		t.Fatalf("persisted after refusal = %q", srv.Store().PersistedListenAddr())
	}
	sendSessionFrame(t, ctx, tailscaleWS, map[string]any{
		"type": "daemon.tailscale.set.request", "requestId": "disable_2", "enabled": false, "confirmed": true,
	})
	disabled := readUntilSessionType(t, ctx, tailscaleWS, "daemon.tailscale.set.response", "")
	if disabled["confirmationRequired"] != false || disabled["tailscale"].(map[string]any)["state"] != "off" {
		t.Fatalf("confirmed disable = %+v", disabled)
	}
	if srv.Store().PersistedListenAddr() != startup {
		t.Fatalf("persisted after disable = %q", srv.Store().PersistedListenAddr())
	}
}

func TestDaemonGetStatusForceRefreshRetriesWaitingListeners(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	blocker, err := net.Listen("tcp", "127.0.0.2:"+strconv.Itoa(port))
	if err != nil {
		t.Skipf("cannot bind 127.0.0.2: %v", err)
	}
	startup := "127.0.0.1:" + strconv.Itoa(port)
	extra := "127.0.0.2:" + strconv.Itoa(port)
	network := daemon.TailscaleNetwork{Addresses: []string{"127.0.0.2"}, OtherAddresses: map[string]struct{}{}}
	main := daemon.ListenTarget{Kind: "tcp", Host: "127.0.0.1", Port: port}
	srv := newIsolatedTestServer(t, t.TempDir())
	listeners := daemon.NewDaemonListeners(srv, startup, false, func() daemon.ListenTarget { return main }, func() daemon.TailscaleNetwork { return network }, 25*time.Millisecond)
	srv.SetListeners(listeners)
	srv.mu.Lock()
	srv.listenAddr = startup
	srv.getTailscaleNetwork = func() daemon.TailscaleNetwork { return network }
	srv.mu.Unlock()
	t.Cleanup(listeners.Stop)
	if _, _, err := listeners.Apply(startup + "," + extra); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "tailscale-force")

	statusState := func(forceRefresh bool, requestID string) string {
		t.Helper()
		request := map[string]any{"type": "daemon.get_status.request", "requestId": requestID}
		if forceRefresh {
			request["forceRefresh"] = true
		}
		sendSessionFrame(t, ctx, ws, request)
		response := readUntilSessionType(t, ctx, ws, "daemon.get_status.response", "")
		state, _ := response["tailscale"].(map[string]any)["state"].(string)
		return state
	}

	if state := statusState(false, "status_waiting"); state != "waiting" {
		t.Fatalf("initial state = %q, want waiting", state)
	}
	_ = blocker.Close()
	if state := statusState(false, "status_fast"); state != "waiting" {
		t.Fatalf("default status retried the waiting listener: %q, want waiting", state)
	}
	if state := statusState(true, "status_force"); state != "on" {
		t.Fatalf("forceRefresh state = %q, want on", state)
	}
}
