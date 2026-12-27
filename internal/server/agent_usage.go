package server

import (
	"context"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// A runtime owns at most one current sampler. The server owns the lifetime of
// every worker (including a canceled worker still unwinding a provider call).
type usageSample struct {
	cancel context.CancelFunc
	final  bool
	done   chan struct{} // this worker only; usageDrained joins the entire runtime
}

func (mp *managedAgent) startUsagePolling(s *Server, sess providers.ManagedSession) {
	mp.startUsageSample(s, sess, false)
}

// Pi rejects get_session_stats while streaming, so take a last sample after
// completion. Don't start an old lookup underneath a newer turn.
func (s *Server) startFinalUsage(mp *managedAgent, sess providers.ManagedSession, turnSeq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mp.turnSeq == turnSeq && s.agents[mp.recordSnapshot().ID] == mp {
		mp.startUsageSample(s, sess, true)
	}
}

func (mp *managedAgent) startUsageSample(s *Server, sess providers.ManagedSession, final bool) {
	mp.usageMu.Lock()
	// Repeated starts for model steps must not restart the 3s ticker. A new
	// turn can supersede an idle lookup; the reverse is never allowed.
	previous := mp.usage
	if mp.closing.Load() || (previous != nil && (!previous.final || final)) || !s.registerBackgroundGoroutine() {
		mp.usageMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(s.backgroundContext())
	sample := &usageSample{cancel: cancel, final: final, done: make(chan struct{})}
	mp.usage = sample
	if mp.usageWorkers == 0 {
		mp.usageDrained = make(chan struct{})
	}
	mp.usageWorkers++
	mp.usageMu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	go func() {
		defer s.bgWg.Done()
		defer close(sample.done)
		defer mp.endUsageSample(sample)
		if final {
			s.captureFinalUsage(ctx, mp, sess)
			return
		}
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				request, stop := context.WithTimeout(ctx, 5*time.Second)
				usage := sess.Usage(request)
				stop()
				if usage != nil {
					s.publishAgentUsage(ctx, mp, usage)
				}
			}
		}
	}()
}

// Cancellation must reach Usage itself, not just the next ticker iteration.
func (mp *managedAgent) stopUsagePolling() { mp.endUsageSample(nil) }

func (mp *managedAgent) endUsageSample(finished *usageSample) {
	mp.usageMu.Lock()
	current := mp.usage
	if current != nil && (finished == nil || finished == current) {
		mp.usage = nil
		current.cancel()
	}
	if finished != nil {
		mp.usageWorkers--
		if mp.usageWorkers == 0 {
			close(mp.usageDrained)
			mp.usageDrained = nil
		}
	}
	mp.usageMu.Unlock()
}

// Once closing is set no new sampler can register. Also join canceled workers
// superseded by a later turn, not just the current lookup.
func (mp *managedAgent) stopAndDrainUsage() {
	mp.stopUsagePolling()
	if done := mp.usageDrain(); done != nil {
		<-done
	}
}

func (mp *managedAgent) usageDrain() <-chan struct{} {
	mp.usageMu.Lock()
	defer mp.usageMu.Unlock()
	return mp.usageDrained
}

// A switch may follow WaitForFinish while the final lookup is delivering
// its last frame. Cancel that lookup and join the delivery before testing
// the source's settlement reservations. Never interrupt a running sampler.
func (mp *managedAgent) drainFinalUsage(ctx context.Context) error {
	mp.usageMu.Lock()
	current := mp.usage
	mp.usageMu.Unlock()
	if current == nil || !current.final {
		return nil
	}
	current.cancel()
	return waitUsageDrain(ctx, current.done)
}

func (mp *managedAgent) waitForUsage(ctx context.Context) error {
	return waitUsageDrain(ctx, mp.usageDrain())
}

func waitUsageDrain(ctx context.Context, done <-chan struct{}) error {
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (mp *managedAgent) usagePollingActive() bool {
	mp.usageMu.Lock()
	defer mp.usageMu.Unlock()
	return mp.usage != nil && !mp.usage.final
}

func (s *Server) captureFinalUsage(parent context.Context, mp *managedAgent, sess providers.ManagedSession) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	for attempt := 0; attempt < 3 && ctx.Err() == nil; attempt++ {
		if attempt > 0 {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
				return
			}
		}
		if usage := sess.Usage(ctx); usage != nil {
			s.publishAgentUsage(ctx, mp, usage)
			return
		}
	}
}

func (s *Server) publishAgentUsage(ctx context.Context, mp *managedAgent, usage *sdk.AgentUsage) {
	s.mu.Lock()
	if ctx.Err() != nil || s.agents[mp.recordSnapshot().ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return
	}
	mp.settlingTurns++
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) { rec.Usage = usage })
	s.mu.Unlock()
	defer s.releaseAgentSettlement(mp)
	// Turn cancellation must not cancel a write on a shared socket. Only
	// server shutdown owns the transport lifetime of this broadcast.
	s.broadcastAgentUpdateContext(s.backgroundContext(), recCopy)
}
