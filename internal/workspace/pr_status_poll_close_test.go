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

func TestPRStatusPollerCloseWaitsForCachedStatusReplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newTestPoller(&pollClock{now: time.Now()})
		armed, after := controlledPollTimer()
		p.afterFunc = after
		p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
			return map[string]any{"number": 7}, nil
		}
		target := PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}}
		release := p.Retain(target, PRStatusListener{})
		defer release()
		(<-armed)()

		replayed := make(chan any, 1)
		finish := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(finish) })
		defer unblock()
		releaseSecond := p.Retain(target, PRStatusListener{OnStatus: func(status map[string]any) {
			replayed <- status["number"]
			<-finish
			release()
		}})
		defer releaseSecond()
		if number := <-replayed; number != 7 {
			t.Fatalf("cached PR number = %v, want 7", number)
		}
		closed := make(chan struct{})
		go func() { p.Close(); close(closed) }()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("Close returned while the second listener was replaying cached status")
		default:
		}
		unblock()
		<-closed
	})
}

func TestPRStatusPollerCloseStopsListenerFanout(t *testing.T) {
	for _, result := range []string{"success", "error"} {
		t.Run(result, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newTestPoller(&pollClock{now: time.Now()})
				armed, after := controlledPollTimer()
				p.afterFunc = after
				p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
					if result == "error" {
						return nil, context.DeadlineExceeded
					}
					return map[string]any{"number": 7}, nil
				}
				// Either listener can run first. Hold it while Close stops the poller.
				started := make(chan struct{}, 2)
				finish := make(chan struct{})
				block := func() { started <- struct{}{}; <-finish }
				listener := PRStatusListener{
					OnStatus: func(map[string]any) { block() },
					OnError:  func(error) { block() },
				}
				target := PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}}
				defer p.Retain(target, listener)()
				defer p.Retain(target, listener)()
				go (<-armed)()
				<-started
				closed := make(chan struct{})
				go func() { p.Close(); close(closed) }()
				synctest.Wait()
				close(finish)
				<-closed
				if len(started) != 0 {
					t.Fatal("another listener was invoked after shutdown started")
				}
			})
		})
	}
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

func TestPRStatusPollerCloseStopsFanoutBeforeCancel(t *testing.T) {
	for _, result := range []string{"success", "error"} {
		t.Run(result, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newTestPoller(&pollClock{now: time.Now()})
				armed, after := controlledPollTimer()
				p.afterFunc = after
				p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
					if result == "error" {
						return nil, context.DeadlineExceeded
					}
					return map[string]any{"number": 7}, nil
				}

				// Hold Close between marking the poller closed and canceling its context, so
				// dispatch must consult the closed state rather than ctx.Err alone.
				cancelReached := make(chan struct{})
				releaseCancel := make(chan struct{})
				var releaseCancelOnce sync.Once
				unblockCancel := func() { releaseCancelOnce.Do(func() { close(releaseCancel) }) }
				defer unblockCancel()
				originalCancel := p.cancel
				p.cancel = func() {
					close(cancelReached)
					<-releaseCancel
					originalCancel()
				}

				started := make(chan struct{}, 2)
				finish := make(chan struct{})
				block := func() {
					started <- struct{}{}
					<-finish
				}
				listener := PRStatusListener{
					OnStatus: func(map[string]any) { block() },
					OnError:  func(error) { block() },
				}
				target := PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}}
				defer p.Retain(target, listener)()
				defer p.Retain(target, listener)()
				go (<-armed)()
				<-started

				closed := make(chan struct{})
				go func() { p.Close(); close(closed) }()
				<-cancelReached
				close(finish)
				synctest.Wait()
				if len(started) != 0 {
					t.Fatalf("listener callbacks after Close marked closed = %d, want none", len(started))
				}
				unblockCancel()
				<-closed
			})
		})
	}
}

func TestPRStatusPollerRetainAfterCloseDoesNotAdmitListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newTestPoller(&pollClock{now: time.Now()})
		armed, after := controlledPollTimer()
		p.afterFunc = after
		p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
			return map[string]any{"number": 7}, nil
		}
		target := PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}}
		release := p.Retain(target, PRStatusListener{})
		(<-armed)()
		release()
		p.Close()

		called := make(chan struct{}, 1)
		releaseLate := p.Retain(target, PRStatusListener{
			OnStatus: func(map[string]any) { called <- struct{}{} },
		})
		releaseLate()
		releaseLate()
		synctest.Wait()
		select {
		case <-called:
			t.Fatal("a listener admitted after Close was notified")
		default:
		}
	})
}

func TestPRStatusPollerFanoutStopsForReleasedListeners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newTestPoller(&pollClock{now: time.Now()})
		armed, after := controlledPollTimer()
		p.afterFunc = after
		p.fetchStatus = func(context.Context, PRPollTarget) (map[string]any, error) {
			return map[string]any{"number": 7}, nil
		}
		started := make(chan struct{}, 2)
		finish := make(chan struct{})
		listener := PRStatusListener{OnStatus: func(map[string]any) {
			started <- struct{}{}
			<-finish
		}}
		target := PRPollTarget{Cwd: "/repo", Forge: "gitlab", Lookup: PRLookupTarget{HeadRef: "feature"}}
		releaseFirst := p.Retain(target, listener)
		releaseSecond := p.Retain(target, listener)
		defer releaseFirst()
		defer releaseSecond()
		go (<-armed)()
		<-started

		releaseFirst()
		releaseSecond()
		close(finish)
		synctest.Wait()
		if len(started) != 0 {
			t.Fatalf("released listeners still invoked = %d, want none", len(started))
		}
	})
}
