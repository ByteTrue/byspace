package server

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/ByteTrue/byspace/internal/daemon/awake"
)

// The local-host stop function owns both background workers: it cancels them and waits for them
// to exit before returning. Repeated stops are harmless.
func TestStartLocalHostJobsStopWaitsForWorkers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		canceled := make(chan struct{}, 2)
		release := make(chan struct{})
		worker := func(ctx context.Context) {
			<-ctx.Done()
			canceled <- struct{}{}
			<-release
		}
		stop := startLocalHostJobs(t.TempDir(), nil,
			func(ctx context.Context, _ func() awake.Level, _ func() awake.State) { worker(ctx) },
			func(ctx context.Context, _ string) { worker(ctx) },
		)
		stopped := make(chan struct{})
		go func() {
			stop()
			close(stopped)
		}()
		<-canceled
		<-canceled
		synctest.Wait()
		select {
		case <-stopped:
			t.Error("stop returned before both workers unwound")
		default:
		}
		close(release)
		<-stopped
		stop()
	})
}
