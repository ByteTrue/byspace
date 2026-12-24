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
}

func (mp *managedPi) startUsagePolling(s *Server, sess providers.ManagedSession) {
	mp.startUsageSample(s, sess, false)
}

// Pi rejects get_session_stats while streaming, so take a last sample after
// completion. Don't start an old lookup underneath a newer turn.
func (s *Server) startFinalUsage(mp *managedPi, sess providers.ManagedSession, turnSeq int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mp.turnSeq == turnSeq && s.agents[mp.recordSnapshot().ID] == mp {
		mp.startUsageSample(s, sess, true)
	}
}

func (mp *managedPi) startUsageSample(s *Server, sess providers.ManagedSession, final bool) {
	mp.usageMu.Lock()
	// Repeated starts for model steps must not restart the 3s ticker. A new
	// turn can supersede an idle lookup; the reverse is never allowed.
	previous := mp.usage
	if mp.closing.Load() || (previous != nil && (!previous.final || final)) || !s.registerBackgroundGoroutine() {
		mp.usageMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(s.backgroundContext())
	sample := &usageSample{cancel: cancel, final: final}
	mp.usage = sample
	mp.usageMu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	go func() {
		defer s.bgWg.Done()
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
func (mp *managedPi) stopUsagePolling() { mp.endUsageSample(nil) }

func (mp *managedPi) endUsageSample(finished *usageSample) {
	mp.usageMu.Lock()
	current := mp.usage
	if current != nil && (finished == nil || finished == current) {
		mp.usage = nil
		current.cancel()
	}
	mp.usageMu.Unlock()
}

func (mp *managedPi) usagePollingActive() bool {
	mp.usageMu.Lock()
	defer mp.usageMu.Unlock()
	return mp.usage != nil
}

func (s *Server) captureFinalUsage(parent context.Context, mp *managedPi, sess providers.ManagedSession) {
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

func (s *Server) publishAgentUsage(ctx context.Context, mp *managedPi, usage *sdk.AgentUsage) {
	s.mu.Lock()
	if ctx.Err() != nil || s.agents[mp.recordSnapshot().ID] != mp || mp.closing.Load() {
		s.mu.Unlock()
		return
	}
	mp.settlingTurns++
	recCopy := mp.mutateRecord(func(rec *store.AgentRecord) { rec.Usage = usage })
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		mp.settlingTurns--
		s.mu.Unlock()
	}()
	// Turn cancellation must not cancel a write on a shared socket. Only
	// server shutdown owns the transport lifetime of this broadcast.
	s.broadcastAgentUpdateContext(s.backgroundContext(), recCopy)
}
