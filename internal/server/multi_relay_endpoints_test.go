package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/relay"
	"github.com/ByteTrue/byspace/internal/store"
)

type testRelayInstance struct {
	ts      *httptest.Server
	address string
	once    sync.Once
	mu      sync.Mutex
	sockets []*websocket.Conn
}

func startTestRelayInstance(t *testing.T) *testRelayInstance {
	t.Helper()
	instance := &testRelayInstance{}
	relayServer := relay.NewServer(relay.Options{
		ObserveSocket: func(conn relay.Connection, ws *websocket.Conn) {
			if conn.Role() != "server" {
				return
			}
			instance.mu.Lock()
			instance.sockets = append(instance.sockets, ws)
			instance.mu.Unlock()
		},
	})
	instance.ts = httptest.NewServer(http.HandlerFunc(relayServer.ServeHTTP))
	t.Cleanup(instance.close)
	instance.address = strings.TrimPrefix(instance.ts.URL, "http://")
	return instance
}

func (r *testRelayInstance) close() {
	r.once.Do(func() {
		r.mu.Lock()
		sockets := append([]*websocket.Conn(nil), r.sockets...)
		r.mu.Unlock()
		for _, ws := range sockets {
			_ = ws.CloseNow()
		}
		r.ts.Close()
	})
}

func newOwnerRelayClient(t *testing.T, srv *Server, ctx context.Context) *websocket.Conn {
	t.Helper()
	owner := newOwnerTestServer(t, srv)
	ws, _ := owner.dialAndReadHello(t, ctx, nil)
	return ws
}

func ownerPatchRelayConfig(t *testing.T, ctx context.Context, ws *websocket.Conn, config map[string]any) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "set_daemon_config_request",
		"requestId": "req_relay_patch",
		"config":    config,
	})
	return readUntilSessionType(t, ctx, ws, "set_daemon_config_response", "")
}

func ownerRelayStatus(t *testing.T, ctx context.Context, ws *websocket.Conn) []map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "daemon.get_status.request",
		"requestId": "req_relay_status",
	})
	resp := readUntilSessionType(t, ctx, ws, "daemon.get_status.response", "")
	rawStates, _ := resp["relayEndpoints"].([]any)
	states := make([]map[string]any, 0, len(rawStates))
	for _, raw := range rawStates {
		if state, ok := raw.(map[string]any); ok {
			states = append(states, state)
		}
	}
	return states
}

func ownerRelayConfig(t *testing.T, ctx context.Context, ws *websocket.Conn) map[string]any {
	t.Helper()
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "get_daemon_config_request",
		"requestId": "req_relay_config",
	})
	resp := readUntilSessionType(t, ctx, ws, "get_daemon_config_response", "")
	config, _ := resp["config"].(map[string]any)
	return config
}

func TestRelayEndpointsApplyLiveWithIndependentConcurrentAttachments(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, relayTestPassword)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	ws := newOwnerRelayClient(t, srv, ctx)

	relayA := startTestRelayInstance(t)
	relayB := startTestRelayInstance(t)
	relayC := startTestRelayInstance(t)

	patch := func(config map[string]any) map[string]any {
		return ownerPatchRelayConfig(t, ctx, ws, config)
	}
	status := func() []map[string]any {
		return ownerRelayStatus(t, ctx, ws)
	}
	byID := func(states []map[string]any, id string) map[string]any {
		for _, state := range states {
			if state["id"] == id {
				return state
			}
		}
		return nil
	}

	endpointA := map[string]any{
		"id": "relay_a", "label": "Home VPS",
		"address": "relay-a.example.com:443", "useTls": true,
		"internalAddress": relayA.address, "internalUseTls": false,
		"enabled": true,
	}
	endpointB := map[string]any{
		"id": "relay_b", "label": "Work",
		"address": relayB.address, "useTls": false, "enabled": true,
	}
	endpointC := map[string]any{
		"id": "relay_c", "label": "Disabled",
		"address": relayC.address, "useTls": false, "enabled": false,
	}
	resp := patch(map[string]any{"relayEndpoints": []any{endpointA, endpointB, endpointC}})
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("relay endpoints patch rejected: %s", errText)
	}

	waitForRelayCondition(t, "both enabled relays to connect concurrently", 10*time.Second, func() bool {
		states := status()
		a := byID(states, "relay_a")
		b := byID(states, "relay_b")
		c := byID(states, "relay_c")
		return a != nil && a["status"] == string(RelayStatusConnected) &&
			b != nil && b["status"] == string(RelayStatusConnected) &&
			c != nil && c["status"] == string(RelayStatusDisabled)
	}, "relay_a and relay_b connected, relay_c disabled")
	states := status()
	a := byID(states, "relay_a")
	b := byID(states, "relay_b")
	if a["lastError"] != nil || b["lastError"] != nil {
		t.Fatalf("connected endpoints carry lastError: a=%+v b=%+v", a, b)
	}
	if a["connectedSince"] == nil || b["connectedSince"] == nil {
		t.Fatalf("connected endpoints missing connectedSince: a=%+v b=%+v", a, b)
	}
	bConnectedSince := b["connectedSince"]

	// Stopping one relay must turn only that endpoint's status into a failure with its own error;
	// the other relay stays connected with the same connected-since timestamp.
	relayA.close()
	waitForRelayCondition(t, "relay_a to report failure", 10*time.Second, func() bool {
		a := byID(status(), "relay_a")
		return a != nil && a["status"] != string(RelayStatusConnected) && a["lastError"] != nil
	}, "relay_a error status with lastError")
	states = status()
	a = byID(states, "relay_a")
	b = byID(states, "relay_b")
	if b["status"] != string(RelayStatusConnected) || b["connectedSince"] != bConnectedSince {
		t.Fatalf("relay_b was disrupted by relay_a failing: %+v", b)
	}

	// Hot apply: rename B, remove A, keep disabled C, and add D. B must keep its live connection.
	relayD := startTestRelayInstance(t)
	renamedB := map[string]any{
		"id": "relay_b", "label": "Work renamed",
		"address": relayB.address, "useTls": false, "enabled": true,
	}
	endpointD := map[string]any{
		"id": "relay_d", "label": "New relay",
		"address": relayD.address, "useTls": false, "enabled": true,
	}
	resp = patch(map[string]any{"relayEndpoints": []any{renamedB, endpointC, endpointD}})
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("hot apply rejected: %s", errText)
	}
	waitForRelayCondition(t, "relay_d to connect", 10*time.Second, func() bool {
		d := byID(status(), "relay_d")
		return d != nil && d["status"] == string(RelayStatusConnected)
	}, "relay_d connected")
	states = status()
	if byID(states, "relay_a") != nil {
		t.Fatalf("removed relay_a is still reported: %+v", states)
	}
	b = byID(states, "relay_b")
	if b["label"] != "Work renamed" || b["status"] != string(RelayStatusConnected) ||
		b["connectedSince"] != bConnectedSince {
		t.Fatalf("unchanged relay_b was restarted or misreported: %+v (since was %v)", b, bConnectedSince)
	}

	// An unreachable endpoint can be saved; it reports its own error/reconnecting state while the
	// healthy endpoint stays connected.
	unreachable := map[string]any{
		"id": "relay_unreachable", "label": "Not deployed yet",
		"address": "127.0.0.1:1", "useTls": false, "enabled": true,
	}
	resp = patch(map[string]any{"relayEndpoints": []any{renamedB, unreachable}})
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("saving an unreachable endpoint must succeed: %s", errText)
	}
	waitForRelayCondition(t, "unreachable endpoint to report its error", 10*time.Second, func() bool {
		u := byID(status(), "relay_unreachable")
		return u != nil && (u["status"] == string(RelayStatusError) || u["status"] == string(RelayStatusReconnecting)) &&
			u["lastError"] != nil
	}, "unreachable endpoint status with lastError")
	if b := byID(status(), "relay_b"); b == nil || b["status"] != string(RelayStatusConnected) {
		t.Fatalf("healthy relay_b lost its connection while unreachable endpoint failed: %+v", b)
	}
}

func TestPairingOffersAndConfigValidationUseTheRelayEndpointList(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, relayTestPassword)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws := newOwnerRelayClient(t, srv, ctx)

	patch := func(config map[string]any) map[string]any {
		return ownerPatchRelayConfig(t, ctx, ws, config)
	}
	resp := patch(map[string]any{
		"relayEndpoints": []any{
			map[string]any{"id": "relay_one", "label": "Home VPS", "address": "WSS://Relay-One.Example.com", "useTls": true, "enabled": true},
			map[string]any{"id": "relay_two", "label": "Work", "address": "relay-two.example.com:8080", "useTls": false, "enabled": true},
			map[string]any{"id": "relay_off", "label": "Off", "address": "relay-off.example.com:443", "useTls": true, "enabled": false},
		},
		"app": map[string]any{"baseUrl": "https://web.example.test/"},
	})
	if errText, _ := resp["error"].(string); errText != "" {
		t.Fatalf("config patch rejected: %s", errText)
	}
	config := resp["config"].(map[string]any)
	app, _ := config["app"].(map[string]any)
	if app["baseUrl"] != "https://web.example.test" {
		t.Fatalf("app.baseUrl = %#v, want canonical Web base URL", app)
	}
	endpoints, _ := config["relayEndpoints"].([]any)
	if len(endpoints) != 3 {
		t.Fatalf("config relayEndpoints = %+v", config["relayEndpoints"])
	}
	first := endpoints[0].(map[string]any)
	if first["address"] != "relay-one.example.com:443" || first["useTls"] != true {
		t.Fatalf("normalized endpoint = %+v", first)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "daemon.get_pairing_offer.request", "requestId": "req_pair_offers",
	})
	pairResp := readUntilSessionType(t, ctx, ws, "daemon.get_pairing_offer.response", "")
	offers, _ := pairResp["offers"].([]any)
	if len(offers) != 2 {
		t.Fatalf("offers = %+v, want one per enabled endpoint", pairResp["offers"])
	}
	seenLabels := map[string]bool{}
	for _, raw := range offers {
		offer := raw.(map[string]any)
		label, _ := offer["label"].(string)
		seenLabels[label] = true
		urlText, _ := offer["url"].(string)
		if !strings.HasPrefix(urlText, "https://web.example.test/#offer=") {
			t.Fatalf("offer url = %q, want canonical web base URL", urlText)
		}
		if _, present := offer["qr"]; present {
			t.Fatalf("offer carries removed qr field: %+v", offer)
		}
		index := strings.Index(urlText, "#offer=")
		decoded, err := base64.RawURLEncoding.DecodeString(urlText[index+len("#offer="):])
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			Label string `json:"label"`
			Relay struct {
				Endpoint string `json:"endpoint"`
				UseTLS   bool   `json:"useTls"`
			} `json:"relay"`
		}
		if err := json.Unmarshal(decoded, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Label != label {
			t.Fatalf("offer payload label = %q, want %q", payload.Label, label)
		}
		if label == "Home VPS" && (payload.Relay.Endpoint != "relay-one.example.com:443" || !payload.Relay.UseTLS) {
			t.Fatalf("Home VPS offer relay = %+v", payload.Relay)
		}
		if label == "Work" && (payload.Relay.Endpoint != "relay-two.example.com:8080" || payload.Relay.UseTLS) {
			t.Fatalf("Work offer relay = %+v", payload.Relay)
		}
	}
	if seenLabels["Home VPS"] != true || seenLabels["Work"] != true || seenLabels["Off"] {
		t.Fatalf("offer labels = %v, want enabled labels only", seenLabels)
	}

	// Invalid and duplicate normalized addresses are rejected and leave the config unchanged.
	for _, badEndpoints := range [][]any{
		{map[string]any{"id": "relay_bad", "label": "Bad", "address": "not a host"}},
		{
			map[string]any{"id": "relay_dup_one", "label": "One", "address": "relay.example.com:443", "useTls": true},
			map[string]any{"id": "relay_dup_two", "label": "Two", "address": "wss://RELAY.example.com", "useTls": true},
		},
	} {
		badResp := patch(map[string]any{"relayEndpoints": badEndpoints})
		if badResp["error"] == nil {
			t.Fatalf("invalid/duplicate endpoints accepted: %+v", badEndpoints)
		}
		cfg := ownerRelayConfig(t, ctx, ws)
		remaining, _ := cfg["relayEndpoints"].([]any)
		if len(remaining) != 3 {
			t.Fatalf("rejected patch mutated relayEndpoints: %+v", cfg["relayEndpoints"])
		}
	}
}

func TestStartupRelayOverrideReplacesTheEndpointSetForThatLaunch(t *testing.T) {
	homeDir := t.TempDir()
	if _, err := store.New(homeDir).SaveDaemonConfigChecked(map[string]any{
		"relayEndpoints": []any{
			map[string]any{"id": "relay_stored", "label": "Stored", "address": "127.0.0.1:1", "useTls": false, "enabled": true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	override := startTestRelayInstance(t)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir, Version: "test", RelayOverride: override.address}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	setDaemonPassword(t, srv, relayTestPassword)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws := newOwnerRelayClient(t, srv, ctx)
	srv.ApplyRelayConfig(ctx)
	waitForRelayCondition(t, "override relay to connect", 10*time.Second, func() bool {
		states := ownerRelayStatus(t, ctx, ws)
		return len(states) == 1 && states[0]["id"] == relayOverrideEndpointID &&
			states[0]["status"] == string(RelayStatusConnected)
	}, "single override endpoint connected")

	sendSessionFrame(t, ctx, ws, map[string]any{"type": "daemon.get_pairing_offer.request", "requestId": "req_override_offers"})
	pairResp := readUntilSessionType(t, ctx, ws, "daemon.get_pairing_offer.response", "")
	offers, _ := pairResp["offers"].([]any)
	if len(offers) != 1 {
		t.Fatalf("override offers = %+v, want only the override endpoint", pairResp["offers"])
	}
	if offers[0].(map[string]any)["address"] != override.address {
		t.Fatalf("override offer address = %+v", offers[0])
	}
	cfg := ownerRelayConfig(t, ctx, ws)
	stored, _ := cfg["relayEndpoints"].([]any)
	if len(stored) != 1 || stored[0].(map[string]any)["id"] != "relay_stored" {
		t.Fatalf("override rewrote persisted config: %+v", cfg["relayEndpoints"])
	}
}

func TestStartupRelayEnvOverrideReplacesTheEndpointSet(t *testing.T) {
	override := startTestRelayInstance(t)
	t.Setenv("BYSPACE_RELAY_ENDPOINT", override.address)
	srv := newIsolatedTestServer(t, t.TempDir())
	setDaemonPassword(t, srv, relayTestPassword)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ws := newOwnerRelayClient(t, srv, ctx)
	srv.ApplyRelayConfig(ctx)
	waitForRelayCondition(t, "env override relay to connect", 10*time.Second, func() bool {
		states := ownerRelayStatus(t, ctx, ws)
		return len(states) == 1 && states[0]["id"] == relayOverrideEndpointID &&
			states[0]["status"] == string(RelayStatusConnected)
	}, "single env override endpoint connected")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "daemon.get_pairing_offer.request", "requestId": "req_env_offers"})
	pairResp := readUntilSessionType(t, ctx, ws, "daemon.get_pairing_offer.response", "")
	offers, _ := pairResp["offers"].([]any)
	if len(offers) != 1 || offers[0].(map[string]any)["address"] != override.address {
		t.Fatalf("env override offers = %+v", pairResp["offers"])
	}
}

func waitForRelayCondition(t *testing.T, desc string, timeout time.Duration, check func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s (%s)", desc, what)
}
