package server

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"sync"

	"github.com/ByteTrue/byspace/internal/gitdiff"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// checkoutTracker owns the checkout-scoped state and background work: file observation, git
// invalidation, checkout facts, diff subscriptions, and PR status.
//
// Its lifecycle context cancels every refresh and send, and Close waits for the actual tasks and
// frame deliveries to finish. State transitions stay behind the tracker's methods; the server
// keeps only thin wrappers via the embedded field.
type checkoutTracker struct {
	srv *Server
	ctx context.Context
	// cancel stops observer, invalidation, PR refresh tasks, and subscription senders.
	cancel    context.CancelFunc
	closeOnce sync.Once

	// mu guards closed, the task WaitGroup gate, and per-subscription sender queues. No I/O or
	// network call runs while it is held.
	mu      sync.Mutex
	closed  bool
	wg      sync.WaitGroup
	senders map[diffSenderKey]*diffSender

	prStatus *prStatusState

	diffSubs       map[string]diffSubscription
	diffGeneration uint64
	diffSent       map[string]map[string]uint64
	// diffEngine computes each checkout comparison once and hands every revision to the panes
	// that asked for it.
	diffEngine *gitdiff.Engine
	// initialDiff reads the Git snapshot returned by a subscription request.
	initialDiff func(context.Context, string, map[string]any) []workspace.ParsedDiffFile
	// diffRefreshed names the last revision whose derived facts (dirty push, diff stat) were
	// refreshed, so several panes on one comparison refresh them once.
	diffRefreshed map[gitdiff.Key]uint64

	// checkoutStatusFingerprints remembers the last pushed dirty/branch state per checkout so the
	// poller does not re-broadcast an unchanged status every second.
	checkoutStatusFingerprints map[string]string
	checkoutDiffStats          map[string]*workspace.CheckoutDiffStat
	checkoutGitRuntimes        map[string]map[string]any
	checkoutShortHeadSHAs      map[string]string

	// checkoutSetWake asks the checkout observer to re-read which checkouts it follows.
	checkoutSetWake  chan struct{}
	checkoutObserver *checkoutObserver
	// observation watches working trees and git metadata. Nil on a platform with no backend or
	// when observation is disabled.
	observation *observationService
	// gitInvalidations coalesces classified git metadata changes into refreshes.
	gitInvalidations *gitInvalidationQueue
	// gitRefs answers whether a rewritten ref names a different commit.
	gitRefs *gitRefProbe

	// resolvePRTarget is the PR lookup seam used by syncPRStatusTarget. Production reads the
	// checkout's git facts; tests replace it with a controlled adapter.
	resolvePRTarget func(context.Context, string) *workspace.PRPollTarget
}

type diffSenderKey struct {
	id   string
	sink frameSink
}

type diffSender struct {
	key    diffSenderKey
	ctx    context.Context
	cancel context.CancelFunc
	// pending is the single coalesced revision waiting behind the active frame group. Keeping at
	// most one pending job bounds a slow sink's backlog without blocking other subscriptions.
	pending *diffDeliveryJob
	running bool
}

type diffDeliveryJob struct {
	subID      string
	sink       frameSink
	cwd        string
	compare    map[string]any
	key        gitdiff.Key
	generation uint64
	res        gitdiff.Result
	// regCtx is the registration's connection/RPC context; cancellation aborts this subscription's
	// replay and later sends without relying on disconnect cleanup.
	regCtx     context.Context
	waiters    []chan struct{}
	fullBodies bool
}

func newCheckoutTracker(srv *Server) *checkoutTracker {
	ctx, cancel := context.WithCancel(context.Background())
	t := &checkoutTracker{
		srv:                        srv,
		ctx:                        ctx,
		cancel:                     cancel,
		senders:                    map[diffSenderKey]*diffSender{},
		prStatus:                   newPRStatusState(),
		diffSubs:                   map[string]diffSubscription{},
		diffSent:                   map[string]map[string]uint64{},
		diffEngine:                 gitdiff.New(),
		initialDiff:                checkoutDiffFiles,
		diffRefreshed:              map[gitdiff.Key]uint64{},
		checkoutStatusFingerprints: map[string]string{},
		checkoutDiffStats:          map[string]*workspace.CheckoutDiffStat{},
		checkoutGitRuntimes:        map[string]map[string]any{},
		checkoutShortHeadSHAs:      map[string]string{},
		gitInvalidations:           newGitInvalidationQueue(),
		gitRefs:                    newGitRefProbe(),
	}
	t.resolvePRTarget = t.defaultPRTarget
	return t
}

func (t *checkoutTracker) isClosed() bool {
	return t == nil || t.ctx.Err() != nil
}

// trackerLifecycleContext is canceled when the server's checkout lifecycle closes. It gives the
// slower workspace/PR pollers the same cancellation barrier as the tracker tasks.
func (s *Server) trackerLifecycleContext() context.Context {
	if s != nil && s.checkoutTracker != nil && s.checkoutTracker.ctx != nil {
		return s.checkoutTracker.ctx
	}
	if s != nil && s.bgCtx != nil {
		return s.bgCtx
	}
	return context.Background()
}

func (s *Server) trackerClosed() bool {
	return s != nil && s.checkoutTracker != nil && s.checkoutTracker.isClosed()
}

// goTask starts a background refresh owned by the tracker. It returns false once Close began, so
// no goroutine can be added to the WaitGroup after the close barrier.
func (t *checkoutTracker) goTask(fn func(context.Context)) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return false
	}
	t.wg.Add(1)
	t.mu.Unlock()
	go func() {
		defer t.wg.Done()
		defer func() {
			if recovered := recover(); recovered != nil {
				fmt.Fprintf(os.Stderr, "checkout tracker task panicked: %v\n%s\n", recovered, debug.Stack())
			}
		}()
		fn(t.ctx)
	}()
	return true
}

// whileOpen tracks work that may originate outside the tracker's owned tasks (for example a
// poller callback) so a broadcast or send cannot outlive Close. It returns false once closed.
func (t *checkoutTracker) whileOpen(fn func()) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return false
	}
	t.wg.Add(1)
	t.mu.Unlock()
	defer t.wg.Done()
	fn()
	return true
}

// mergeContext returns a context canceled when either parent or the tracker closes.
func (t *checkoutTracker) mergeContext(parent context.Context) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	if t == nil {
		return ctx, cancel
	}
	stop := context.AfterFunc(t.ctx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// stop prevents new tasks and cancels existing work, including any replay
// that an inbound registration is waiting for. It never waits for a handler.
func (t *checkoutTracker) stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.closed = true
	t.mu.Unlock()
	t.cancel()
}

// Close joins both the underlying services and the per-subscription senders.
func (t *checkoutTracker) Close() {
	if t == nil {
		return
	}
	t.stop()
	t.closeOnce.Do(func() {
		t.diffEngine.Close()
		t.prStatus.poller.Close()
		if t.observation != nil {
			t.observation.close()
		}
		t.wg.Wait()
	})
}

// enqueueDiffDelivery adds one revision to the sender for this sink and subscription. One pending
// slot coalesces a slow sink's backlog; the active frame group stays untouched. Senders are keyed
// by sink as well as subscription so a reconnect on another connection replays immediately instead
// of waiting behind the old sink's blocked send.
func (t *checkoutTracker) enqueueDiffDelivery(job diffDeliveryJob) bool {
	if t == nil {
		return false
	}
	if job.regCtx == nil {
		job.regCtx = context.Background()
	}
	s := t.srv
	s.mu.Lock()
	ds, ok := t.diffSubs[job.subID]
	if !ok || ds.sink != job.sink || ds.generation != job.generation {
		s.mu.Unlock()
		return false
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		s.mu.Unlock()
		return false
	}
	key := diffSenderKey{id: job.subID, sink: job.sink}
	sender := t.senders[key]
	if sender != nil && sender.ctx.Err() != nil {
		delete(t.senders, key)
		sender = nil
	}
	if sender == nil {
		ctx, cancel := context.WithCancel(t.ctx)
		sender = &diffSender{key: key, ctx: ctx, cancel: cancel}
		t.senders[key] = sender
	}
	var dropped []chan struct{}
	if pending := sender.pending; pending != nil {
		if pending.generation == job.generation && pending.sink == job.sink {
			// Skip intermediate revisions: sending every current body is correct even though
			// Result.Changed only describes what moved since the immediately previous revision.
			waiters := make([]chan struct{}, 0, len(pending.waiters)+len(job.waiters))
			waiters = append(waiters, pending.waiters...)
			waiters = append(waiters, job.waiters...)
			job.waiters = waiters
			job.fullBodies = true
			*pending = job
		} else {
			dropped = append(dropped, pending.waiters...)
			pending.waiters = nil
			copyJob := job
			sender.pending = &copyJob
		}
	} else {
		copyJob := job
		sender.pending = &copyJob
	}
	if !sender.running {
		sender.running = true
		t.wg.Add(1)
		go t.runDiffSender(sender)
	}
	t.mu.Unlock()
	s.mu.Unlock()
	closeDiffWaiters(dropped)
	return true
}

func closeDiffWaiters(waiters []chan struct{}) {
	for _, done := range waiters {
		if done != nil {
			close(done)
		}
	}
}

func (t *checkoutTracker) runDiffSender(sender *diffSender) {
	defer t.wg.Done()
	for {
		t.mu.Lock()
		if sender.ctx.Err() != nil || t.closed {
			pending := sender.pending
			sender.pending = nil
			if t.senders[sender.key] == sender {
				delete(t.senders, sender.key)
			}
			sender.running = false
			t.mu.Unlock()
			sender.cancel()
			if pending != nil {
				closeDiffWaiters(pending.waiters)
			}
			return
		}
		pending := sender.pending
		if pending == nil {
			if t.senders[sender.key] == sender {
				delete(t.senders, sender.key)
			}
			sender.running = false
			t.mu.Unlock()
			sender.cancel()
			return
		}
		sender.pending = nil
		t.mu.Unlock()

		job := *pending
		t.processDiffJob(sender, job)
		closeDiffWaiters(job.waiters)
	}
}

// dropPendingDiffJob removes a superseded generation's queued revision without canceling the
// sender context used by an in-flight write (which is shared with the connection). Waiters are
// closed by the caller after the lock is released.
func (t *checkoutTracker) dropPendingDiffJob(sink frameSink, subID string, generation uint64) []chan struct{} {
	if t == nil || sink == nil {
		return nil
	}
	t.mu.Lock()
	sender := t.senders[diffSenderKey{id: subID, sink: sink}]
	var waiters []chan struct{}
	if sender != nil && sender.pending != nil && sender.pending.generation == generation {
		waiters = sender.pending.waiters
		sender.pending = nil
	}
	t.mu.Unlock()
	return waiters
}

func takeDiffSenderPendingLocked(sender *diffSender) []chan struct{} {
	if sender == nil || sender.pending == nil {
		return nil
	}
	waiters := sender.pending.waiters
	sender.pending.waiters = nil
	sender.pending = nil
	return waiters
}
