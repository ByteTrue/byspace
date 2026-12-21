// Package idlecleanup owns the clocks, eligibility and sweep lifetime of idle runtime cleanup.
//
// The module knows nothing about agents: the daemon supplies the candidate snapshot, an
// eligibility predicate and a close lane. Only a candidate that exposes a provider safety probe
// can ever be collected, so a provider without one keeps its runtime and protects its family.
package idlecleanup

import (
	"context"
	"sort"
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
	// AlwaysCollectable exempts a runtime from the host switch: the host closes it whatever
	// its own setting says, because the runtime is tied to something the setting knows nothing
	// about. Every other gate still applies.
	AlwaysCollectable bool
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
// waits for that one instead of starting a second. A runtime the host switch does not cover is
// skipped without a probe and without touching its clock.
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

	timestamp := c.now()
	runtimes := c.runtimes()
	c.forgetRuntimesGoneFrom(runtimes)
	// Identities this sweep released itself: they left the registry by design, so neither their
	// baseline veto nor their probe may keep the rest of their family open.
	collected := map[any]bool{}
	for _, runtime := range ancestorsFirst(runtimes) {
		if collected[runtime.Identity] {
			continue
		}
		if !c.mayAct(runtime) {
			continue
		}
		if runtime.SessionID == "" {
			continue
		}
		family := familyOf(runtime, runtimes)
		if !c.allows(runtime, family, collected) {
			if !c.mayAct(runtime) {
				continue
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
		if !runtime.CloseIfEligible(c.revalidate(runtime, family, collected)) && c.mayAct(runtime) {
			c.setStamp(runtime.Identity, stamp{at: timestamp, protected: true})
			continue
		}
		collected[runtime.Identity] = true
	}
}

// Collect closes one runtime now, without waiting for the idle period: the host asks for it
// deliberately. It runs every gate a sweep runs, so a veto keeps the runtime, and it leaves the
// idle clocks alone because it never waited on one.
func (c *Cleanup) Collect(agentID string) bool {
	runtimes := c.runtimes()
	for _, runtime := range runtimes {
		if runtime.AgentID != agentID {
			continue
		}
		if !c.mayAct(runtime) || runtime.SessionID == "" {
			return false
		}
		family := familyOf(runtime, runtimes)
		if !c.allows(runtime, family, nil) {
			return false
		}
		return runtime.CloseIfEligible(c.revalidate(runtime, family, nil))
	}
	return false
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

// mayAct reports whether this cleanup may still touch one runtime. Close vetoes everything,
// and the host switch vetoes every runtime that is not exempt from it.
func (c *Cleanup) mayAct(runtime Candidate) bool {
	c.mu.Lock()
	stopped := c.stopped
	c.mu.Unlock()
	return !stopped && (runtime.AlwaysCollectable || c.enabled())
}

func (c *Cleanup) allows(root Candidate, family []Candidate, collected map[any]bool) bool {
	for _, member := range family {
		if collected[member.Identity] {
			continue
		}
		if !member.Eligible() {
			return false
		}
	}
	for _, member := range family {
		if collected[member.Identity] {
			continue
		}
		if member.CanStopRuntime == nil {
			return false
		}
		if ok, err := c.probe(member); err != nil || !ok {
			return false
		}
		if !c.mayAct(root) {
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
func (c *Cleanup) revalidate(runtime Candidate, family []Candidate, collected map[any]bool) func() bool {
	return func() bool {
		if !c.mayAct(runtime) {
			return false
		}
		expected := make([]Candidate, 0, len(family))
		for _, member := range family {
			if !collected[member.Identity] {
				expected = append(expected, member)
			}
		}
		currentRuntimes := c.runtimes()
		if !containsIdentity(currentRuntimes, runtime.Identity) {
			return false
		}
		current := familyOf(runtime, currentRuntimes)
		if len(current) != len(expected) {
			return false
		}
		for _, member := range current {
			if !containsIdentity(expected, member.Identity) {
				return false
			}
		}
		for _, member := range expected {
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

// ancestorsFirst returns the snapshot ordered so that a runtime never comes before its parent.
// The daemon builds the snapshot from a map, so its order is arbitrary: a descendant closed early
// in a sweep would look like a runtime that left the registry and would veto its own family.
func ancestorsFirst(runtimes []Candidate) []Candidate {
	parentOf := make(map[string]string, len(runtimes))
	for _, runtime := range runtimes {
		if _, seen := parentOf[runtime.AgentID]; !seen {
			parentOf[runtime.AgentID] = runtime.ParentAgentID
		}
	}
	depths := make(map[string]int, len(runtimes))
	ordered := make([]Candidate, len(runtimes))
	copy(ordered, runtimes)
	sort.SliceStable(ordered, func(i, j int) bool {
		return depthOf(ordered[i], parentOf, depths) < depthOf(ordered[j], parentOf, depths)
	})
	return ordered
}

// depthOf counts the ancestors one runtime names. A parent the snapshot does not carry ends the
// walk, and a cycle stops at the first repeat, so a depth is always finite.
func depthOf(runtime Candidate, parentOf map[string]string, depths map[string]int) int {
	if depth, known := depths[runtime.AgentID]; known {
		return depth
	}
	depth := 0
	seen := map[string]bool{runtime.AgentID: true}
	for parent := parentOf[runtime.AgentID]; parent != "" && !seen[parent]; parent = parentOf[parent] {
		seen[parent] = true
		depth++
	}
	depths[runtime.AgentID] = depth
	return depth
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
