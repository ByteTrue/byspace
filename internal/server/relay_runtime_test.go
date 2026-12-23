package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

type runtimeTestConnector struct {
	mu     sync.Mutex
	starts map[string]int
	active map[string]int
}

func newRuntimeTestConnector() *runtimeTestConnector {
	return &runtimeTestConnector{starts: map[string]int{}, active: map[string]int{}}
}

func (c *runtimeTestConnector) connect(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error {
	c.mu.Lock()
	c.starts[endpoint.ID]++
	c.active[endpoint.ID]++
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.active[endpoint.ID]--
		c.mu.Unlock()
	}()
	onConnected()
	<-ctx.Done()
	return ctx.Err()
}

func (c *runtimeTestConnector) startsFor(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.starts[id]
}

func (c *runtimeTestConnector) activeFor(id string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active[id]
}

func endpointForRuntime(id, address string, enabled bool) store.RelayEndpoint {
	return store.RelayEndpoint{ID: id, Label: id, Address: address, UseTLS: false, Enabled: enabled}
}

func waitForRuntimeState(t *testing.T, what string, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func stateFor(states []RelayEndpointState, id string) RelayEndpointState {
	for _, state := range states {
		if state.ID == id {
			return state
		}
	}
	return RelayEndpointState{}
}

// Every enabled endpoint attaches concurrently, unchanged entries are left alone, and disabling or
// retargeting one endpoint affects only that endpoint.
func TestRelayRuntimeSupervisesEachEndpointIndependently(t *testing.T) {
	rt := newRelayRuntime()
	connector := newRuntimeTestConnector()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	a := endpointForRuntime("relay_a", "127.0.0.1:1001", true)
	b := endpointForRuntime("relay_b", "127.0.0.1:1002", true)
	rt.Apply(ctx, []store.RelayEndpoint{a, b}, connector.connect)
	waitForRuntimeState(t, "both endpoints to start", func() bool {
		return connector.startsFor("relay_a") == 1 && connector.startsFor("relay_b") == 1
	})
	waitForRuntimeState(t, "both endpoints connected", func() bool {
		states := rt.State()
		return stateFor(states, "relay_a").Status == RelayStatusConnected &&
			stateFor(states, "relay_b").Status == RelayStatusConnected
	})

	// Re-applying the same config, or changing only the label, must not churn the connection.
	renamed := b
	renamed.Label = "Renamed"
	rt.Apply(ctx, []store.RelayEndpoint{a, renamed}, connector.connect)
	time.Sleep(80 * time.Millisecond)
	if starts := connector.startsFor("relay_b"); starts != 1 {
		t.Fatalf("label-only change restarted relay_b: %d starts", starts)
	}
	if state := stateFor(rt.State(), "relay_b"); state.Label != "Renamed" || state.Status != RelayStatusConnected {
		t.Fatalf("relay_b state after rename = %+v", state)
	}

	// Disabling A stops only A; B keeps its live connection and connected-since.
	bBefore := stateFor(rt.State(), "relay_b")
	aDisabled := a
	aDisabled.Enabled = false
	rt.Apply(ctx, []store.RelayEndpoint{aDisabled, renamed}, connector.connect)
	waitForRuntimeState(t, "relay_a to stop", func() bool { return connector.activeFor("relay_a") == 0 })
	if state := stateFor(rt.State(), "relay_a"); state.Status != RelayStatusDisabled || state.ConnectedSince != nil {
		t.Fatalf("relay_a state = %+v", state)
	}
	bAfter := stateFor(rt.State(), "relay_b")
	if connector.startsFor("relay_b") != 1 || bAfter.Status != RelayStatusConnected ||
		bAfter.ConnectedSince == nil || bBefore.ConnectedSince == nil ||
		*bAfter.ConnectedSince != *bBefore.ConnectedSince {
		t.Fatalf("relay_b was disrupted: starts=%d before=%+v after=%+v", connector.startsFor("relay_b"), bBefore, bAfter)
	}

	// Retargeting B restarts only B, and adding C starts C concurrently.
	bMoved := renamed
	bMoved.Address = "127.0.0.1:1003"
	c := endpointForRuntime("relay_c", "127.0.0.1:1004", true)
	rt.Apply(ctx, []store.RelayEndpoint{aDisabled, bMoved, c}, connector.connect)
	waitForRuntimeState(t, "relay_b and relay_c to attach", func() bool {
		return connector.startsFor("relay_b") == 2 && connector.startsFor("relay_c") == 1
	})
	if connector.startsFor("relay_a") != 1 {
		t.Fatalf("disabled relay_a restarted: %d starts", connector.startsFor("relay_a"))
	}
}

func TestRelayRuntimeReportsErrorAndLastErrorAndRecovers(t *testing.T) {
	rt := newRelayRuntime()
	rt.jitter = func(d time.Duration) time.Duration { return time.Millisecond }
	rt.sleep = func(ctx context.Context, d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(time.Millisecond):
			return true
		}
	}
	var mu sync.Mutex
	attempts := 0
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	endpoint := endpointForRuntime("relay_a", "127.0.0.1:1", true)
	connect := func(ctx context.Context, ep store.RelayEndpoint, onConnected func()) error {
		mu.Lock()
		attempts++
		current := attempts
		mu.Unlock()
		if current == 1 {
			return context.DeadlineExceeded
		}
		onConnected()
		<-ctx.Done()
		return ctx.Err()
	}
	rt.Apply(ctx, []store.RelayEndpoint{endpoint}, connect)
	waitForRuntimeState(t, "relay to connect after an error", func() bool {
		return stateFor(rt.State(), "relay_a").Status == RelayStatusConnected
	})
	state := stateFor(rt.State(), "relay_a")
	if state.LastError != nil {
		t.Fatalf("lastError not cleared on connect: %v", *state.LastError)
	}
	if state.ConnectedSince == nil {
		t.Fatal("connected endpoint has no connectedSince")
	}
}

func TestHealthReportsPerEndpointLiveState(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connect := func(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error {
		onConnected()
		<-ctx.Done()
		return ctx.Err()
	}
	srv.relay.Apply(ctx, []store.RelayEndpoint{{
		ID: "relay_a", Label: "Home", Address: "relay.example.com:443", UseTLS: true, Enabled: true,
	}}, connect)
	waitForRuntimeState(t, "connected", func() bool {
		return len(srv.relay.State()) == 1 && srv.relay.State()[0].Status == RelayStatusConnected
	})

	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET /health = %d", recorder.Code)
	}
	var body struct {
		Relay struct {
			Enabled   bool `json:"enabled"`
			Connected bool `json:"connected"`
			Endpoints []struct {
				ID             string `json:"id"`
				Label          string `json:"label"`
				Address        string `json:"address"`
				Status         string `json:"status"`
				ConnectedSince string `json:"connectedSince"`
			} `json:"endpoints"`
		} `json:"relay"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Relay.Enabled || !body.Relay.Connected || len(body.Relay.Endpoints) != 1 {
		t.Fatalf("health relay = %+v", body.Relay)
	}
	got := body.Relay.Endpoints[0]
	if got.ID != "relay_a" || got.Label != "Home" || got.Address != "relay.example.com:443" ||
		got.Status != string(RelayStatusConnected) || got.ConnectedSince == "" {
		t.Fatalf("health endpoint = %+v", got)
	}
}

func TestRelayMissingPasswordWarningIsLoggedOnce(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.store.SaveDaemonConfig(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id": "relay_plain", "label": "Plain",
				"address": "127.0.0.1:1", "useTls": false, "enabled": true,
			},
		},
	})
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.ApplyRelayConfig(ctx)
	srv.ApplyRelayConfig(ctx)
	srv.ApplyRelayConfig(ctx)
	if count := strings.Count(logs.String(), "relay stays off"); count != 1 {
		t.Fatalf("missing-password warning count = %d, want 1; logs: %s", count, logs.String())
	}
}

func TestRelayEndpointStateMarshalsFlatInternalDialTarget(t *testing.T) {
	state := RelayEndpointState{
		ID:        "relay_a",
		Label:     "Home",
		Address:   "relay.example.com:443",
		UseTLS:    true,
		Internal:  &store.RelayDialTarget{Address: "10.0.0.5:8787", UseTLS: false},
		Enabled:   true,
		Status:    RelayStatusConnected,
		LastError: nil,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["internalAddress"] != "10.0.0.5:8787" || wire["internalUseTls"] != false {
		t.Fatalf("marshaled state = %+v, want flat internalAddress/internalUseTls", wire)
	}
	withoutInternal, err := json.Marshal(RelayEndpointState{ID: "relay_b", Status: RelayStatusDisabled})
	if err != nil {
		t.Fatal(err)
	}
	var wireWithout map[string]any
	if err := json.Unmarshal(withoutInternal, &wireWithout); err != nil {
		t.Fatal(err)
	}
	if wireWithout["internalAddress"] != nil || wireWithout["internalUseTls"] != nil {
		t.Fatalf("marshaled state without internal target = %+v, want nulls", wireWithout)
	}
}
