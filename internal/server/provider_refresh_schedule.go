package server

import (
	"context"
	"slices"
	"sync"
	"time"
)

const providerCatalogRefreshInterval = 30 * time.Minute
const providerRefreshTimerSlack = time.Second

// The clock seam keeps scheduling independent of probe duration and wall-clock tests.
type providerRefreshTimers interface {
	Now() time.Time
	AfterFunc(time.Duration, func()) func()
}
type systemProviderRefreshTimers struct{}

func (systemProviderRefreshTimers) Now() time.Time { return time.Now() }
func (systemProviderRefreshTimers) AfterFunc(delay time.Duration, run func()) func() {
	timer := time.AfterFunc(delay, run)
	return func() { timer.Stop() }
}

type providerRefreshSchedule struct {
	mu             sync.Mutex
	ctx            context.Context
	interval       time.Duration
	timers         providerRefreshTimers
	refresh        func(context.Context, string)
	providers      []string
	refreshedAt    map[string]time.Time
	running        map[string]bool
	cancelTick     func()
	tickGeneration uint64
	stopped        bool
	// wg tracks dispatched refresh probes. stop does not wait because callers cancel the
	// context first; wait lets Server.Close join them before tearing down shared state.
	wg sync.WaitGroup
}

func newProviderRefreshSchedule(ctx context.Context, interval time.Duration, timers providerRefreshTimers, refresh func(context.Context, string)) *providerRefreshSchedule {
	return &providerRefreshSchedule{ctx: ctx, interval: interval, timers: timers, refresh: refresh, refreshedAt: make(map[string]time.Time), running: make(map[string]bool)}
}
func (s *providerRefreshSchedule) setProviders(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped || slices.Equal(s.providers, ids) {
		return
	}
	next := make(map[string]time.Time, len(ids))
	order := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, exists := next[id]; exists {
			continue
		}
		last, exists := s.refreshedAt[id]
		if !exists {
			last = s.timers.Now()
		}
		next[id] = last
		order = append(order, id)
	}
	s.providers = order
	s.refreshedAt = next
	s.scheduleTickLocked()
}
func (s *providerRefreshSchedule) recordRefresh(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if _, exists := s.refreshedAt[id]; exists {
			s.refreshedAt[id] = s.timers.Now()
		}
	}
}
func (s *providerRefreshSchedule) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopped = true
	s.tickGeneration++
	if s.cancelTick != nil {
		s.cancelTick()
		s.cancelTick = nil
	}
}

// wait blocks until every dispatched refresh probe has returned. Call it after stop and after the
// schedule context has been canceled so a probe cannot block on that context.
func (s *providerRefreshSchedule) wait() {
	s.wg.Wait()
}
func (s *providerRefreshSchedule) scheduleTickLocked() {
	s.tickGeneration++
	if s.cancelTick != nil {
		s.cancelTick()
		s.cancelTick = nil
	}
	if s.stopped || len(s.providers) == 0 {
		return
	}
	generation := s.tickGeneration
	s.cancelTick = s.timers.AfterFunc(s.interval/time.Duration(len(s.providers)), func() { s.tick(generation) })
}
func (s *providerRefreshSchedule) tick(generation uint64) {
	s.mu.Lock()
	if s.stopped || s.ctx.Err() != nil || generation != s.tickGeneration {
		s.mu.Unlock()
		return
	}
	s.scheduleTickLocked()
	dueBefore := s.timers.Now().Add(-s.interval + providerRefreshTimerSlack)
	provider := ""
	var oldest time.Time
	for _, id := range s.providers {
		last := s.refreshedAt[id]
		if s.running[id] || last.After(dueBefore) {
			continue
		}
		if provider == "" || last.Before(oldest) {
			provider = id
			oldest = last
		}
	}
	if provider == "" {
		s.mu.Unlock()
		return
	}
	s.refreshedAt[provider] = s.timers.Now()
	s.running[provider] = true
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer func() { s.mu.Lock(); delete(s.running, provider); s.mu.Unlock() }()
		if s.ctx.Err() == nil {
			s.refresh(s.ctx, provider)
		}
	}()
}
