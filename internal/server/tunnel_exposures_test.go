package server

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type orderedTestProvider struct {
	id   string
	open func(ctx context.Context, id string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error)
}

func (p *orderedTestProvider) ID() string          { return p.id }
func (p *orderedTestProvider) PluginID() string    { return "builtin" }
func (p *orderedTestProvider) Label() string       { return "Ordered Test" }
func (p *orderedTestProvider) Description() string { return "" }
func (p *orderedTestProvider) DocsURL() string     { return "" }
func (p *orderedTestProvider) Status(context.Context) map[string]any {
	return map[string]any{"status": "available"}
}
func (p *orderedTestProvider) Open(ctx context.Context, id string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	return p.open(ctx, id, target, events)
}

type noopTunnelHandle struct{}

func (noopTunnelHandle) Close() error { return nil }

func waitForTunnelEvents(t *testing.T, events <-chan tunnelManagerEvent, count int) []tunnelManagerEvent {
	t.Helper()
	out := make([]tunnelManagerEvent, 0, count)
	deadline := time.After(3 * time.Second)
	for len(out) < count {
		select {
		case event := <-events:
			out = append(out, event)
		case <-deadline:
			t.Fatalf("timed out waiting for %d events, got %d: %+v", count, len(out), out)
		}
	}
	return out
}

func TestTunnelExposureEventsAreSerializedInOrder(t *testing.T) {
	manager := newTunnelExposureManager()
	t.Cleanup(manager.close)
	provider := &orderedTestProvider{
		id: "ordered",
		open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			events.OnEvent("ready", "https://ordered.example.test", "ephemeral", "", "")
			events.OnEvent("reconnecting", "", "", "retrying", "")
			events.OnEvent("ready", "https://ordered.example.test", "ephemeral", "", "")
			return noopTunnelHandle{}, nil
		},
	}
	if err := manager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	events := make(chan tunnelManagerEvent, 16)
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	var mu sync.Mutex
	var states []string
	manager.subscribe(func(event tunnelManagerEvent) {
		if event.Kind != "exposure.changed" || event.Exposure == nil {
			return
		}
		current := inFlight.Add(1)
		for {
			seen := maxInFlight.Load()
			if current <= seen || maxInFlight.CompareAndSwap(seen, current) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		state, _ := event.Exposure["state"].(string)
		mu.Lock()
		states = append(states, state)
		mu.Unlock()
		inFlight.Add(-1)
		events <- event
	})
	if _, err := manager.open(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{providerID: "ordered", host: "127.0.0.1", port: 3000, id: "ordered-exposure"}); err != nil {
		t.Fatal(err)
	}
	got := waitForTunnelEvents(t, events, 4)
	if maxInFlight.Load() != 1 {
		t.Fatalf("event listener saw %d concurrent deliveries, want serialized delivery", maxInFlight.Load())
	}
	wantStates := []string{"connecting", "ready", "reconnecting", "ready"}
	mu.Lock()
	defer mu.Unlock()
	if len(states) != len(wantStates) {
		t.Fatalf("states = %v, want %v (events=%+v)", states, wantStates, got)
	}
	for i := range wantStates {
		if states[i] != wantStates[i] {
			t.Fatalf("states = %v, want %v", states, wantStates)
		}
	}
}

func TestTunnelExposureOpenFailureEmitsFinalErrorSnapshot(t *testing.T) {
	manager := newTunnelExposureManager()
	t.Cleanup(manager.close)
	provider := &orderedTestProvider{
		id: "failing",
		open: func(_ context.Context, _ string, _ map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
			events.OnEvent("error", "", "", "", "provider failed early")
			return nil, errors.New("provider failed early")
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
	changed := make(chan struct{}, 4)
	manager.addListener(func() { changed <- struct{}{} })
	if _, err := manager.open(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{providerID: "failing", host: "127.0.0.1", port: 3000, id: "failed-exposure"}); err == nil || err.code != "open_failed" {
		t.Fatalf("open error = %+v, want open_failed", err)
	}
	if manager.getExposure("failed-exposure") != nil {
		t.Fatal("failed exposure must not remain listed")
	}
	// connecting, provider error notification, and the final open-failure snapshot.
	got := waitForTunnelEvents(t, events, 3)
	final := got[len(got)-1]
	if final.ExposureID != "failed-exposure" || final.Exposure["state"] != "error" {
		t.Fatalf("final event = %+v, want error snapshot for failed-exposure", final.Exposure)
	}
	if message, _ := final.Exposure["error"].(string); message != "provider failed early" {
		t.Fatalf("final error = %q, want provider failure", message)
	}
	if final.Error != "provider failed early" {
		t.Fatalf("event error = %q, want provider failure", final.Error)
	}
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("failed open never notified changed listeners")
	}
}
