package server

import (
	"context"
	"sync"
	"testing"
	"time"
)

// The provider refresh schedule dispatches its probes on its own goroutines. Server.Close owns
// them: it cancels the probe through bgCtx and waits for the probe to return before finishing.
func TestServerCloseCancelsAndWaitsForProviderRefreshProbe(t *testing.T) {
	srv := newCoordinatedCatalogServer(t)
	clock := &catalogScheduleClock{now: time.Unix(0, 0)}
	started := make(chan struct{})
	canceled := make(chan struct{})
	exited := make(chan struct{})
	release := make(chan struct{})
	var startOnce, cancelOnce, releaseOnce sync.Once
	releaseProbe := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseProbe)

	refresh := func(ctx context.Context, _ string) {
		defer close(exited)
		startOnce.Do(func() { close(started) })
		<-ctx.Done()
		cancelOnce.Do(func() { close(canceled) })
		<-release
	}
	schedule := newProviderRefreshSchedule(srv.backgroundContext(), 30*time.Minute, clock, refresh)
	srv.providerCatalogSchedule = schedule
	schedule.setProviders([]string{"pi"})
	clock.advance(30 * time.Minute)
	awaitCatalogSignal(t, started)

	closeDone := make(chan error, 1)
	go func() {
		err := srv.Close()
		select {
		case <-exited:
		default:
			t.Error("Close returned before the canceled provider probe exited")
		}
		closeDone <- err
	}()
	awaitCatalogSignal(t, canceled)
	releaseProbe()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return after the provider refresh probe stopped")
	}
}
