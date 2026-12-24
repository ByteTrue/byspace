package workspace

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func controlledPollTimer() (chan func(), func(time.Duration, func()) *time.Timer) {
	armed := make(chan func(), 8)
	return armed, func(_ time.Duration, f func()) *time.Timer {
		armed <- f
		return time.NewTimer(time.Hour)
	}
}

func TestPRStatusPollerCloseCancelsAndDrainsScheduledFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &pollClock{now: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)}
		p := newTestPoller(clock)
		armed, afterFunc := controlledPollTimer()
		p.afterFunc = afterFunc

		started := make(chan struct{})
		canceled := make(chan struct{})
		release := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(release) }) }
		defer unblock()

		calls := make(chan struct{}, 4)
		p.fetchStatus = func(ctx context.Context, _ PRPollTarget) (map[string]any, error) {
			calls <- struct{}{}
			close(started)
			select {
			case <-ctx.Done():
				close(canceled)
			case <-release:
			}
			<-release
			return map[string]any{"number": 1}, nil
		}
		notified := make(chan struct{}, 4)
		releaseTarget := p.Retain(
			PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}},
			PRStatusListener{OnStatus: func(map[string]any) { notified <- struct{}{} }},
		)
		defer releaseTarget()

		go (<-armed)()
		<-started

		closeDone := make(chan struct{})
		go func() {
			p.Close()
			close(closeDone)
		}()
		synctest.Wait()

		select {
		case <-closeDone:
			t.Fatal("Close returned while the scheduled flush was still running")
		default:
		}
		select {
		case <-canceled:
		default:
			t.Fatal("Close did not cancel the in-flight query context")
		}

		unblock()
		synctest.Wait()
		select {
		case <-closeDone:
		default:
			t.Fatal("Close did not return after the in-flight flush drained")
		}
		if len(calls) != 1 {
			t.Fatalf("query calls = %d, want 1", len(calls))
		}
		if len(notified) != 0 {
			t.Fatalf("listener notified %d times after Close", len(notified))
		}
	})
}

func TestPRStatusPollerCloseWaitsForListenerCallbackWithoutHoldingLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &pollClock{now: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)}
		p := newTestPoller(clock)
		armed, afterFunc := controlledPollTimer()
		p.afterFunc = afterFunc
		p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
			return map[string]any{"number": 7}, nil
		}

		callbackStarted := make(chan struct{})
		callbackRelease := make(chan struct{})
		callbackFinished := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(callbackRelease) }) }
		defer unblock()

		var releaseTarget func()
		releaseTarget = p.Retain(
			PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}},
			PRStatusListener{OnStatus: func(map[string]any) {
				close(callbackStarted)
				<-callbackRelease
				releaseTarget()
				close(callbackFinished)
			}},
		)
		defer releaseTarget()

		go (<-armed)()
		<-callbackStarted

		closeDone := make(chan struct{})
		go func() {
			p.Close()
			close(closeDone)
		}()
		synctest.Wait()

		select {
		case <-closeDone:
			t.Fatal("Close returned while the listener callback was still running")
		default:
		}

		unblock()
		synctest.Wait()
		select {
		case <-closeDone:
		default:
			t.Fatal("Close did not return after the callback drained")
		}
		select {
		case <-callbackFinished:
		default:
			t.Fatal("listener callback did not finish")
		}
	})
}

func TestPRStatusPollerCloseStopsFurtherDispatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &pollClock{now: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)}
		p := newTestPoller(clock)
		armed, afterFunc := controlledPollTimer()
		p.afterFunc = afterFunc

		resolveStarted := make(chan struct{})
		resolveRelease := make(chan struct{})
		var releaseOnce sync.Once
		unblock := func() { releaseOnce.Do(func() { close(resolveRelease) }) }
		defer unblock()
		p.resolveIdentity = func(context.Context, string) (string, string, error) {
			close(resolveStarted)
			<-resolveRelease
			return "", "", nil
		}

		dispatched := make(chan struct{}, 4)
		p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
			dispatched <- struct{}{}
			return nil, nil
		}
		releaseTarget := p.Retain(
			PRPollTarget{Cwd: "|acme/app", Forge: "github", Lookup: PRLookupTarget{HeadRef: "feature"}},
			PRStatusListener{},
		)
		defer releaseTarget()

		fire := <-armed
		go fire()
		<-resolveStarted

		closeDone := make(chan struct{})
		go func() {
			p.Close()
			close(closeDone)
		}()
		synctest.Wait()

		unblock()
		synctest.Wait()
		select {
		case <-closeDone:
		default:
			t.Fatal("Close did not return after the in-flight flush drained")
		}
		if len(dispatched) != 0 {
			t.Fatalf("poller dispatched %d direct queries after Close", len(dispatched))
		}

		fire()
		synctest.Wait()
		if len(dispatched) != 0 {
			t.Fatalf("late timer callback dispatched %d direct queries after Close", len(dispatched))
		}
	})
}
