package server

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon/awake"
)

// The local-host stop function owns both background workers: it cancels them and waits for them
// to exit before returning. Repeated stops are harmless.
func TestStartLocalHostJobsStopWaitsForWorkers(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseWorkers := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseWorkers)
	keepAwake := func(ctx context.Context, _ func() awake.Level, _ func() awake.State) {
		started <- struct{}{}
		<-ctx.Done()
		<-release
	}
	startBackup := func(ctx context.Context, _ string) {
		started <- struct{}{}
		<-ctx.Done()
		<-release
	}

	stop := startLocalHostJobs(t.TempDir(), nil, keepAwake, startBackup)
	for index := 0; index < 2; index++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("worker %d did not start", index)
		}
	}

	stopped := make(chan struct{})
	go func() {
		stop()
		close(stopped)
	}()
	select {
	case <-stopped:
		t.Fatal("stop returned before the workers unwound")
	case <-time.After(100 * time.Millisecond):
	}
	releaseWorkers()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not return after the workers were released")
	}
	repeat := make(chan struct{})
	go func() {
		stop()
		close(repeat)
	}()
	select {
	case <-repeat:
	case <-time.After(2 * time.Second):
		t.Fatal("repeated stop blocked")
	}
}
