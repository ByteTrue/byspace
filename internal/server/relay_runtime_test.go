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

func TestPasswordlessRelayConfigAttachesWithoutPassword(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	relayInstance := startTestRelayInstance(t)
	srv.store.SaveDaemonConfig(map[string]any{
		"relayEndpoints": []any{
			map[string]any{
				"id": "relay_plain", "label": "Plain",
				"address": relayInstance.address, "useTls": false, "enabled": true,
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
	waitForRuntimeState(t, "passwordless relay to connect", func() bool {
		state := stateFor(srv.relay.State(), "relay_plain")
		return state.Status == RelayStatusConnected
	})
	if strings.Contains(logs.String(), "relay stays off") {
		t.Fatalf("passwordless relay was blocked: %s", logs.String())
	}
}

// Stop cancels every endpoint, including one waiting to reconnect, and waits for all supervisors to
// exit before returning. A stopped runtime refuses further Apply calls, and Stop is repeatable.
func TestRelayRuntimeStopDrainsAllEndpointsAndRejectsNewApplies(t *testing.T) {
	rt := newRelayRuntime()
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	defer cancelRuntime()
	connectorStarted := make(chan string, 3)
	connectorExiting := make(chan string, 3)
	releaseExits := make(chan struct{})
	var releaseExitsOnce sync.Once
	releaseAll := func() { releaseExitsOnce.Do(func() { close(releaseExits) }) }
	defer releaseAll()
	var mu sync.Mutex
	active := map[string]int{}
	connect := func(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error {
		connectorStarted <- endpoint.ID
		mu.Lock()
		active[endpoint.ID]++
		mu.Unlock()
		defer func() {
			mu.Lock()
			active[endpoint.ID]--
			mu.Unlock()
		}()
		if endpoint.ID == "relay_down" {
			return context.DeadlineExceeded
		}
		onConnected()
		<-ctx.Done()
		connectorExiting <- endpoint.ID
		<-releaseExits
		return ctx.Err()
	}
	rt.sleep = func(ctx context.Context, _ time.Duration) bool {
		connectorExiting <- "relay_down"
		<-ctx.Done()
		return false
	}

	a := endpointForRuntime("relay_a", "127.0.0.1:1001", true)
	b := endpointForRuntime("relay_b", "127.0.0.1:1002", true)
	down := endpointForRuntime("relay_down", "127.0.0.1:1003", true)
	rt.Apply(runtimeCtx, []store.RelayEndpoint{a, b, down}, connect)

	started := map[string]bool{}
	for len(started) < 3 {
		select {
		case id := <-connectorStarted:
			started[id] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("endpoint supervisors started %v, want all three", started)
		}
	}
	waitForRuntimeState(t, "connected and failing endpoints", func() bool {
		states := rt.State()
		return stateFor(states, "relay_a").Status == RelayStatusConnected &&
			stateFor(states, "relay_b").Status == RelayStatusConnected &&
			stateFor(states, "relay_down").Status == RelayStatusError
	})

	stopDone := make(chan struct{})
	go func() {
		rt.Stop()
		close(stopDone)
	}()

	exiting := map[string]bool{}
	for len(exiting) < 3 {
		select {
		case id := <-connectorExiting:
			exiting[id] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("endpoints exiting %v, want cancellation delivered to all three", exiting)
		}
	}
	select {
	case <-stopDone:
		t.Fatal("Stop returned while endpoint supervisors were still running")
	default:
	}
	releaseAll()
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return after endpoint supervisors exited")
	}
	mu.Lock()
	for id, count := range active {
		if count != 0 {
			mu.Unlock()
			t.Fatalf("endpoint %s still has %d active connections after Stop", id, count)
		}
	}
	mu.Unlock()

	for _, state := range rt.State() {
		if !state.Enabled || state.Status != RelayStatusDisabled || state.ConnectedSince != nil || state.LastError != nil {
			t.Fatalf("Stop must preserve configuration but clear the live state: %+v", state)
		}
	}
	rt.Apply(context.Background(), []store.RelayEndpoint{endpointForRuntime("relay_after_stop", "127.0.0.1:1004", true)}, connect)
	select {
	case id := <-connectorStarted:
		t.Fatalf("Apply after Stop started endpoint %s", id)
	case <-time.After(100 * time.Millisecond):
	}
	if len(rt.State()) != 3 {
		t.Fatalf("Apply after Stop changed endpoint state: %+v", rt.State())
	}

	repeatDone := make(chan struct{})
	go func() {
		rt.Stop()
		close(repeatDone)
	}()
	select {
	case <-repeatDone:
	case <-time.After(2 * time.Second):
		t.Fatal("repeated relay Stop blocked")
	}
}

// A supervisor replaced by a live Apply retarget is still owned by the runtime: Stop drains it too.
func TestRelayRuntimeStopWaitsForReplacedEndpointSupervisor(t *testing.T) {
	rt := newRelayRuntime()
	runtimeCtx, cancelRuntime := context.WithCancel(context.Background())
	defer cancelRuntime()
	oldStarted := make(chan struct{})
	oldCanceled := make(chan struct{})
	releaseOld := make(chan struct{})
	var releaseOldOnce sync.Once
	releaseOldJob := func() { releaseOldOnce.Do(func() { close(releaseOld) }) }
	defer releaseOldJob()
	oldExited := make(chan struct{})
	newStarted := make(chan struct{})
	newCanceled := make(chan struct{})
	connect := func(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error {
		if endpoint.Address == "old.example:1" {
			close(oldStarted)
			onConnected()
			<-ctx.Done()
			close(oldCanceled)
			<-releaseOld
			close(oldExited)
			return ctx.Err()
		}
		close(newStarted)
		onConnected()
		<-ctx.Done()
		close(newCanceled)
		return ctx.Err()
	}

	rt.Apply(runtimeCtx, []store.RelayEndpoint{endpointForRuntime("relay_a", "old.example:1", true)}, connect)
	<-oldStarted
	rt.Apply(runtimeCtx, []store.RelayEndpoint{endpointForRuntime("relay_a", "new.example:1", true)}, connect)
	<-oldCanceled
	<-newStarted

	stopDone := make(chan struct{})
	go func() {
		rt.Stop()
		close(stopDone)
	}()
	<-newCanceled
	select {
	case <-stopDone:
		t.Fatal("Stop returned while a replaced endpoint supervisor was still running")
	default:
	}
	releaseOldJob()
	<-oldExited
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Stop did not return after the replaced supervisor exited")
	}
}

// Server.Close already calls Stop for the multi-endpoint runtime from #355; prove that this single
// path cancels every endpoint and waits for each supervisor to finish instead of starting another
// shutdown path or recreating supervisors. This fake connector isolates the runtime WaitGroup;
// the real supervisors, replacement data sockets and socket drain are covered by
// TestServerCloseDrainsRealMultiEndpointRelayReplacementSockets.
func TestServerCloseDrainsAllRelayEndpoints(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan string, 2)
	exiting := make(chan string, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseExits := func() { releaseOnce.Do(func() { close(release) }) }
	var mu sync.Mutex
	starts := map[string]int{}
	active := map[string]int{}
	connect := func(ctx context.Context, endpoint store.RelayEndpoint, onConnected func()) error {
		started <- endpoint.ID
		mu.Lock()
		starts[endpoint.ID]++
		active[endpoint.ID]++
		mu.Unlock()
		defer func() {
			mu.Lock()
			active[endpoint.ID]--
			mu.Unlock()
		}()
		onConnected()
		<-ctx.Done()
		exiting <- endpoint.ID
		<-release
		return ctx.Err()
	}

	closeDone := make(chan error, 1)
	closeFinished := make(chan struct{})
	var closeOnce sync.Once
	closeStarted := false
	startClose := func() {
		closeOnce.Do(func() {
			closeStarted = true
			go func() {
				err := srv.Close()
				closeDone <- err
				close(closeFinished)
			}()
		})
	}
	t.Cleanup(func() {
		releaseExits()
		if !closeStarted {
			startClose()
		}
		<-closeFinished
	})

	endpoints := []store.RelayEndpoint{
		endpointForRuntime("relay_a", "127.0.0.1:1001", true),
		endpointForRuntime("relay_b", "127.0.0.1:1002", true),
	}
	srv.relay.Apply(srv.bgCtx, endpoints, connect)
	startedIDs := map[string]bool{}
	for len(startedIDs) < 2 {
		select {
		case id := <-started:
			startedIDs[id] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("relay endpoints started %v, want both", startedIDs)
		}
	}
	waitForRuntimeState(t, "both relay endpoints to connect", func() bool {
		states := srv.relay.State()
		return stateFor(states, "relay_a").Status == RelayStatusConnected &&
			stateFor(states, "relay_b").Status == RelayStatusConnected
	})

	startClose()
	exitingIDs := map[string]bool{}
	for len(exitingIDs) < 2 {
		select {
		case id := <-exiting:
			exitingIDs[id] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("relay endpoints exiting %v, want both canceled", exitingIDs)
		}
	}
	select {
	case <-closeFinished:
		t.Fatal("Server.Close returned while relay endpoint supervisors were still running")
	default:
	}
	releaseExits()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Server.Close did not return after relay endpoints stopped")
	}

	mu.Lock()
	for _, id := range []string{"relay_a", "relay_b"} {
		if starts[id] != 1 {
			mu.Unlock()
			t.Fatalf("%s started %d times, want one supervisor", id, starts[id])
		}
		if active[id] != 0 {
			mu.Unlock()
			t.Fatalf("%s still active %d after Close", id, active[id])
		}
	}
	mu.Unlock()

	repeatDone := make(chan error, 1)
	go func() { repeatDone <- srv.Close() }()
	select {
	case err := <-repeatDone:
		if err != nil {
			t.Fatalf("repeated Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("repeated server Close blocked")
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
