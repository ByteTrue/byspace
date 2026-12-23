package server

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// Equal jitter must spread a delay over [d/2, d], not return it unchanged. Daemons that lost the
// same relay would otherwise reconnect on the same tick and hammer it as one fleet.
func TestRelayBackoffJitterSpreadsDelay(t *testing.T) {
	const d = 1000 * time.Millisecond
	seen := make(map[time.Duration]bool)
	for i := 0; i < 200; i++ {
		got := relayJitter(d)
		if got < d/2 || got > d {
			t.Fatalf("relayJitter(%v) = %v, want within [%v, %v]", got, d, d/2, d)
		}
		seen[got] = true
	}
	if len(seen) < 2 {
		t.Fatal("relayJitter returned a single value across 200 calls; no spread")
	}
}

// A connection that lived past the stability threshold resets the backoff; a short one does not.
func TestRelaySuperviseBackoffResetsAfterStableConnection(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt := newRelayRuntime()
	rt.stableAfter = 500 * time.Millisecond
	rt.jitter = func(d time.Duration) time.Duration { return d } // observe the raw policy delay
	var mu sync.Mutex
	var delays []time.Duration
	rt.sleep = func(ctx context.Context, d time.Duration) bool {
		mu.Lock()
		delays = append(delays, d)
		n := len(delays)
		mu.Unlock()
		if n >= 4 {
			cancel()
		}
		return ctx.Err() == nil
	}

	lifetimes := make(chan time.Duration, 4)
	lifetimes <- 10 * time.Millisecond
	lifetimes <- 10 * time.Millisecond
	lifetimes <- 800 * time.Millisecond
	lifetimes <- 10 * time.Millisecond
	close(lifetimes)
	connect := func(ctx context.Context, _ store.RelayEndpoint, onConnected func()) error {
		onConnected()
		life, ok := <-lifetimes
		if !ok {
			life = 0
		}
		select {
		case <-time.After(life):
		case <-ctx.Done():
		}
		return errors.New("connection died")
	}

	endpoint := store.RelayEndpoint{ID: "relay_a", Label: "A", Address: "wss://r", UseTLS: true, Enabled: true}
	entry := &relayEndpointEntry{config: endpoint, status: RelayStatusReconnecting, dialAddress: "wss://r", dialTLS: true}
	// drive supervise directly so the state updates land on the entry we inspect
	rt.entries[endpoint.ID] = entry
	rt.order = []string{endpoint.ID}
	done := make(chan struct{})
	go func() { rt.supervise(ctx, entry, connect); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("supervise did not stop after the fourth delay")
	}

	mu.Lock()
	got := append([]time.Duration(nil), delays...)
	mu.Unlock()
	if len(got) < 4 {
		t.Fatalf("recorded %d delays, want at least 4: %v", len(got), got)
	}
	want := []time.Duration{time.Second, 2 * time.Second, time.Second, 2 * time.Second}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("delay[%d] = %v, want %v (full sequence %v); backoff did not reset after the stable connection", i, got[i], w, got[:4])
		}
	}
}
