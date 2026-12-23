package providers

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
)

// Hold both dispatch and result delivery at the transport boundary. In particular,
// delivery is outside ompIdleTransport.Request: its activity has already ended.
// The session operation must remain protected until it publishes the native ACK.
type ompFastApplyGate struct {
	ompTransport
	tracked                         ompTransport
	entered, send, responded, apply chan struct{}
}

func (g *ompFastApplyGate) Request(ctx context.Context, command map[string]any) (map[string]any, error) {
	if command["type"] != "set_fast_mode" {
		return g.ompTransport.Request(ctx, command)
	}
	close(g.entered)
	select {
	case <-g.send:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	result, err := g.tracked.Request(ctx, command)
	close(g.responded)
	select {
	case <-g.apply:
		return result, err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestOMPIdleRetainsFastApplyUntilAcknowledgementSettles(t *testing.T) {
	for _, rejection := range []string{"", "native Fast mode refused"} {
		name := "accepted"
		if rejection != "" {
			name = "rejected"
		}
		t.Run(name, func(t *testing.T) {
			s, path := startIdleOMP(t, false)
			idlenative.Write(t, path, idlenative.Control{State: idlenative.Settled(), FastModeError: rejection})
			s.featureValues = map[string]any{"fast_mode": false}
			tracked := s.transport.(*ompIdleTransport)
			gate := &ompFastApplyGate{ompTransport: tracked.ompTransport, tracked: tracked,
				entered: make(chan struct{}), send: make(chan struct{}), responded: make(chan struct{}), apply: make(chan struct{})}
			s.transport = gate
			send := sync.OnceFunc(func() { close(gate.send) })
			apply := sync.OnceFunc(func() { close(gate.apply) })
			defer send()
			defer apply()
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			completed := make(chan error, 1)
			go func() { completed <- s.ApplyFeatureValues(ctx, map[string]any{"fast_mode": true}) }()
			awaitGate := func(signal <-chan struct{}) {
				t.Helper()
				select {
				case <-signal:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			assertPending := func(phase string) {
				t.Helper()
				select {
				case err := <-completed:
					t.Fatalf("Fast apply returned before native settlement: %v", err)
				default:
				}
				s.mu.Lock()
				value := s.featureValues["fast_mode"]
				s.mu.Unlock()
				if value != false {
					t.Fatalf("unacknowledged Fast value = %v", value)
				}
				if ok, err := s.CanStopRuntime(ctx); err != nil || ok {
					t.Errorf("%s: safe stop = %t, %v; want false, nil", phase, ok, err)
				}
			}
			awaitGate(gate.entered)
			assertPending("before ACK")
			send()
			awaitGate(gate.responded)
			assertPending("after transport, before apply")
			apply()
			var err error
			select {
			case err = <-completed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if rejection == "" && err != nil {
				t.Fatal(err)
			}
			if rejection != "" && (err == nil || !strings.Contains(err.Error(), rejection)) {
				t.Fatalf("rejected Fast apply = %v", err)
			}
			s.mu.Lock()
			value := s.featureValues["fast_mode"]
			s.mu.Unlock()
			if value != (rejection == "") {
				t.Fatalf("settled Fast value = %v", value)
			}
			requireNativeIdle(t, s, true)
		})
	}
}
