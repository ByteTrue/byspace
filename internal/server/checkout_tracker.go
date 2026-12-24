package server

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"sync/atomic"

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
	cancel context.CancelFunc
	// closing lets callbacks that run outside the task WaitGroup observe shutdown without taking
	// the lifecycle lock.
	closing atomic.Bool

	// mu guards closed, the task WaitGroup gate, and per-subscription sender queues. No I/O or
	// network call runs while it is held.
	mu      sync.Mutex
	closed  bool
	wg      sync.WaitGroup
	senders map[string]*diffSender

	prStatus *prStatusState

	diffSubs       map[string]diffSubscription
	diffGeneration uint64
	diffSent       map[string]map[string]uint64
	// diffEngine computes each checkout comparison once and hands every revision to the panes
	// that asked for it.
	diffEngine *gitdiff.Engine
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

type diffSender struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	queue  []diffDeliveryJob
}

type diffDeliveryJob struct {
	subID      string
	sink       frameSink
	cwd        string
	compare    map[string]any
	key        gitdiff.Key
	generation uint64
	res        gitdiff.Result
	done       chan struct{}
}

func newCheckoutTracker(srv *Server) *checkoutTracker {
	ctx, cancel := context.WithCancel(context.Background())
	t := &checkoutTracker{
		srv:                        srv,
		ctx:                        ctx,
		cancel:                     cancel,
		senders:                    map[string]*diffSender{},
		prStatus:                   newPRStatusState(),
		diffSubs:                   map[string]diffSubscription{},
		diffSent:                   map[string]map[string]uint64{},
		diffEngine:                 gitdiff.New(),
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
	return t == nil || t.closing.Load()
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

// Close cancels observation, invalidation, PR refresh and subscription sends, then waits for the
// real tasks and sends to finish before returning. Repeated calls are safe.
func (t *checkoutTracker) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		t.wg.Wait()
		return
	}
	t.closed = true
	t.closing.Store(true)
	t.cancel()
	for _, sender := range t.senders {
		sender.cancel()
	}
	t.mu.Unlock()

	if t.diffEngine != nil {
		t.diffEngine.Close()
	}
	if t.prStatus != nil && t.prStatus.poller != nil {
		t.prStatus.poller.Close()
	}
	if t.observation != nil {
		t.observation.close()
	}
	t.wg.Wait()
}

func (t *checkoutTracker) closePRStatus() {
	if t == nil || t.prStatus == nil {
		return
	}
	t.prStatus.poller.Close()
}

// enqueueDiffDelivery appends one revision to the subscription's sender queue. Each subscription
// has its own sender, so a blocked sink cannot delay another subscription's frames. The queue
// stays keyed by subscription id across unregister/reregister, preserving frame order between an
// in-flight revision and the replacement's replay.
func (t *checkoutTracker) enqueueDiffDelivery(job diffDeliveryJob) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return false
	}
	sender := t.senders[job.subID]
	if sender == nil || sender.ctx.Err() != nil {
		ctx, cancel := context.WithCancel(t.ctx)
		sender = &diffSender{id: job.subID, ctx: ctx, cancel: cancel}
		t.senders[job.subID] = sender
		t.wg.Add(1)
		go t.runDiffSender(sender)
	}
	sender.queue = append(sender.queue, job)
	t.mu.Unlock()
	return true
}

func closeDiffJob(job diffDeliveryJob) {
	if job.done != nil {
		close(job.done)
	}
}

func (t *checkoutTracker) runDiffSender(sender *diffSender) {
	defer t.wg.Done()
	for {
		t.mu.Lock()
		if sender.ctx.Err() != nil {
			queued := sender.queue
			sender.queue = nil
			if t.senders[sender.id] == sender {
				delete(t.senders, sender.id)
			}
			sender.cancel()
			t.mu.Unlock()
			for _, job := range queued {
				closeDiffJob(job)
			}
			return
		}
		if len(sender.queue) == 0 {
			if t.senders[sender.id] == sender {
				delete(t.senders, sender.id)
			}
			sender.cancel()
			t.mu.Unlock()
			return
		}
		job := sender.queue[0]
		sender.queue = sender.queue[1:]
		t.mu.Unlock()

		t.processDiffJob(sender.ctx, job)
		closeDiffJob(job)
	}
}

// cancelDiffSenders stops senders for subscriptions whose sinks are gone, without waiting: the
// lifecycle Close barrier owns the wait for in-flight sends.
func (t *checkoutTracker) cancelDiffSenders(ids []string) {
	if t == nil || len(ids) == 0 {
		return
	}
	t.mu.Lock()
	for _, id := range ids {
		if sender := t.senders[id]; sender != nil {
			sender.cancel()
		}
	}
	t.mu.Unlock()
}
