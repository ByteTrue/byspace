package gitdiff

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestCloseJoinsCanceledComparisonWithoutPublishingOrRescheduling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := New()
		started := make(chan struct{})
		canceled := make(chan struct{})
		release := make(chan struct{})
		var computes, deliveries atomic.Int32
		e.compute = func(ctx context.Context, _ Key, _ map[string]cachedFile) (Result, map[string]cachedFile) {
			if computes.Add(1) == 1 {
				close(started)
				<-ctx.Done()
				close(canceled)
				<-release
			}
			return Result{}, nil
		}
		key := Key{Cwd: "shared"}
		deliver := func(Result) { deliveries.Add(1) }
		e.Subscribe(key, deliver)
		<-started
		e.Invalidate(key)
		closed := make(chan struct{})
		go func() { e.Close(); close(closed) }()
		<-canceled
		synctest.Wait()
		select {
		case <-closed:
			t.Error("Close returned while the canceled comparison was still running")
		default:
		}
		close(release)
		<-closed
		late := e.Subscribe(key, deliver)
		defer late.Unsubscribe()
		e.Invalidate(key)
		synctest.Wait()
		if targets, listeners := e.SubscriptionCounts(); targets != 0 || listeners != 0 {
			t.Errorf("closed engine retained %d targets and %d listeners", targets, listeners)
		}
		e.Close()
		if computes.Load() != 1 || deliveries.Load() != 0 {
			t.Errorf("closed engine recomputed or published: computations=%d deliveries=%d", computes.Load(), deliveries.Load())
		}
	})
}

func TestCloseJoinsDiffListeners(t *testing.T) {
	for _, phase := range []string{"refresh", "replay"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := New()
				e.compute = func(context.Context, Key, map[string]cachedFile) (Result, map[string]cachedFile) {
					return Result{}, nil
				}
				key := Key{Cwd: "one"}
				entered, release := make(chan struct{}), make(chan struct{})
				if phase == "replay" {
					first := make(chan struct{})
					e.Subscribe(key, func(Result) { close(first) })
					<-first
				}
				go e.Subscribe(key, func(Result) {
					close(entered)
					<-release
				})
				<-entered
				closed := make(chan struct{})
				go func() { e.Close(); close(closed) }()
				synctest.Wait()
				select {
				case <-closed:
					t.Error("Close returned with a listener in flight")
				default:
				}
				close(release)
				<-closed
			})
		})
	}
}
