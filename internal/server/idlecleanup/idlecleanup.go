// Package idlecleanup owns the clocks, eligibility and sweep lifetime of idle runtime cleanup.
//
// The module knows nothing about agents: the daemon supplies the candidate snapshot, an
// eligibility predicate and a close lane. Only a candidate that exposes a provider safety probe
// can ever be collected, so a provider without one keeps its runtime and protects its family.
package idlecleanup

import (
	"context"
	"sync"
	"time"
)

const (
	// IdlePeriod is how long a runtime must sit without activity, a veto or a probe failure
	// before it may be collected.
	IdlePeriod = time.Hour
	// SweepInterval is how often the daemon asks for a sweep.
	SweepInterval = time.Minute
	// ProbeTimeout bounds one provider safety probe.
	ProbeTimeout = 10 * time.Second
)

// Candidate is one live runtime as the sweep sees it.
type Candidate struct {
	// Identity is the runtime's in-memory identity: it must be comparable, and a new runtime for
	// the same agent is a new candidate that starts from a fresh clock.
	Identity any
	// AgentID and ParentAgentID place the runtime in the family tree. A child protects its
	// parent: a parent is collected only when every member of its family allows it.
	AgentID       string
	ParentAgentID string
	// SessionID is the durable session the runtime will resume into. A candidate without one
	// is never collected.
	SessionID      string
	LastActivityAt time.Time
	// Eligible is the host's baseline veto, read live at every check.
	Eligible func() bool
	// CanStopRuntime asks the provider whether it owns any work. A candidate without a probe
	// is never collected.
	CanStopRuntime func(context.Context) (bool, error)
	// CloseIfEligible runs the close lane. It must re-check revalidate inside the lane and
	// report whether the runtime was released; false keeps ownership.
	CloseIfEligible func(revalidate func() bool) bool
}

// Options configures a Cleanup. Now and After default to the wall clock and time.After.
type Options struct {
	Enabled  func() bool
	Runtimes func() []Candidate
	Now      func() time.Time
	After    func(time.Duration) <-chan time.Time
}

// stamp records when the idle clock of one runtime was last restarted, and whether the restart
// came from a veto.
type stamp struct {
	at        time.Time
	protected bool
}

type Cleanup struct {
	enabled  func() bool
	runtimes func() []Candidate
	now      func() time.Time
	after    func(time.Duration) <-chan time.Time

	mu       sync.Mutex
	stamps   map[any]stamp
	stopped  bool
	inFlight chan struct{}
}

// New builds a Cleanup. The daemon owns the sweep cadence; Sweep can be called at any time.
func New(opts Options) *Cleanup {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	after := opts.After
	if after == nil {
		after = time.After
	}
	return &Cleanup{
		enabled:  opts.Enabled,
		runtimes: opts.Runtimes,
		now:      now,
		after:    after,
		stamps:   map[any]stamp{},
	}
}

// Sweep walks the snapshot once and collects every runtime that has been idle for the full
// period and whose whole family allows it. A sweep that arrives while another one is running
// waits for that one instead of starting a second.
func (c *Cleanup) Sweep() {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	if c.inFlight != nil {
		inFlight := c.inFlight
		c.mu.Unlock()
		<-inFlight
		return
	}
	done := make(chan struct{})
	c.inFlight = done
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.inFlight = nil
		c.mu.Unlock()
		close(done)
	}()

	if !c.enabled() {
		return
	}
	timestamp := c.now()
	runtimes := c.runtimes()
	c.forgetRuntimesGoneFrom(runtimes)
	for _, runtime := range runtimes {
		if !c.isCurrent() {
			return
		}
		if runtime.SessionID == "" {
			continue
		}
		family := familyOf(runtime, runtimes)
		if !c.allows(family) {
			if !c.isCurrent() {
				return
			}
			c.setStamp(runtime.Identity, stamp{at: timestamp, protected: true})
			continue
		}
		if c.stampOf(runtime.Identity).protected {
			c.setStamp(runtime.Identity, stamp{at: timestamp})
		}
		idleSince := runtime.LastActivityAt
		if at := c.stampOf(runtime.Identity).at; at.After(idleSince) {
			idleSince = at
		}
		if timestamp.Sub(idleSince) < IdlePeriod {
			continue
		}
		if !runtime.CloseIfEligible(c.revalidate(runtime, family)) && c.isCurrent() {
			c.setStamp(runtime.Identity, stamp{at: timestamp, protected: true})
		}
	}
}

// Close stops every later sweep and waits for a sweep that is already running: a close that
// started keeps going.
func (c *Cleanup) Close() {
	c.mu.Lock()
	c.stopped = true
	inFlight := c.inFlight
	c.mu.Unlock()
	if inFlight != nil {
		<-inFlight
	}
}

// isCurrent reports whether this sweep may still act. Turning the host switch off invalidates
// the sweep wherever it is, and an invalidated sweep never restarts a clock.
func (c *Cleanup) isCurrent() bool {
	c.mu.Lock()
	stopped := c.stopped
	c.mu.Unlock()
	return !stopped && c.enabled()
}

func (c *Cleanup) allows(family []Candidate) bool {
	for _, member := range family {
		if !member.Eligible() {
			return false
		}
	}
	for _, member := range family {
		if member.CanStopRuntime == nil {
			return false
		}
		if ok, err := c.probe(member); err != nil || !ok {
			return false
		}
		if !c.isCurrent() {
			return false
		}
	}
	return true
}

func (c *Cleanup) probe(member Candidate) (bool, error) {
	type outcome struct {
		ok  bool
		err error
	}
	ctx, cancel := context.WithTimeout(context.Background(), ProbeTimeout)
	defer cancel()
	done := make(chan outcome, 1)
	go func() {
		ok, err := member.CanStopRuntime(ctx)
		done <- outcome{ok: ok, err: err}
	}()
	select {
	case result := <-done:
		return result.ok, result.err
	case <-c.after(ProbeTimeout):
		return false, context.DeadlineExceeded
	}
}

// revalidate re-checks, inside the close lane, that the family still has the captured shape and
// still passes the baseline.
func (c *Cleanup) revalidate(runtime Candidate, family []Candidate) func() bool {
	return func() bool {
		if !c.isCurrent() {
			return false
		}
		current := familyOf(runtime, c.runtimes())
		if len(current) != len(family) {
			return false
		}
		for _, member := range current {
			if !containsIdentity(family, member.Identity) {
				return false
			}
		}
		for _, member := range family {
			if !member.Eligible() {
				return false
			}
		}
		return true
	}
}

func (c *Cleanup) stampOf(identity any) stamp {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stamps[identity]
}

func (c *Cleanup) setStamp(identity any, s stamp) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stamps[identity] = s
}

func (c *Cleanup) forgetRuntimesGoneFrom(runtimes []Candidate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for identity := range c.stamps {
		if !containsIdentity(runtimes, identity) {
			delete(c.stamps, identity)
		}
	}
}

// familyOf returns the runtime and every descendant of it.
func familyOf(root Candidate, runtimes []Candidate) []Candidate {
	family := []Candidate{root}
	for i := 0; i < len(family); i++ {
		for _, other := range runtimes {
			if other.ParentAgentID == family[i].AgentID && !containsIdentity(family, other.Identity) {
				family = append(family, other)
			}
		}
	}
	return family
}

func containsIdentity(candidates []Candidate, identity any) bool {
	for _, candidate := range candidates {
		if candidate.Identity == identity {
			return true
		}
	}
	return false
}
