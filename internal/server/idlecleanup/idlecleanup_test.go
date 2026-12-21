package idlecleanup

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"
)

// fakeRuntime is the in-memory stand-in for a live agent runtime. The clock, the eligibility
// answer and the probe are all driven by the test, so no sweep ever waits on real time.
type fakeRuntime struct {
	identity       any
	agentID        string
	parentAgentID  string
	sessionID      string
	lastActivityAt time.Time
	eligible       bool
	// alwaysCollectable marks a runtime the host collects whatever its switch says.
	alwaysCollectable bool
	probe             func(context.Context) (bool, error)
	probeCalls        int
	closeCalls        int
	closeResult       bool
	onClose           func()
	decide            func(revalidate func() bool) bool
}

func (f *fakeRuntime) candidate() Candidate {
	return Candidate{
		Identity:       f.identity,
		AgentID:        f.agentID,
		ParentAgentID:  f.parentAgentID,
		SessionID:      f.sessionID,
		LastActivityAt: f.lastActivityAt,
		Eligible:       func() bool { return f.eligible },

		AlwaysCollectable: f.alwaysCollectable,
		CanStopRuntime:    f.wrapProbe(),
		CloseIfEligible: func(revalidate func() bool) bool {
			f.closeCalls++
			if f.onClose != nil {
				f.onClose()
			}
			if f.decide != nil {
				return f.decide(revalidate)
			}
			return f.closeResult
		},
	}
}

func (f *fakeRuntime) wrapProbe() func(context.Context) (bool, error) {
	if f.probe == nil {
		return nil
	}
	return func(ctx context.Context) (bool, error) {
		f.probeCalls++
		return f.probe(ctx)
	}
}

func stoppable(context.Context) (bool, error) { return true, nil }

var errProbe = errors.New("provider gone")

var sweepTime = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// fakeHost is the daemon side of the seam: the switch, the snapshot and the clock.
type fakeHost struct {
	now      time.Time
	enabled  bool
	runtimes []*fakeRuntime
	after    func(time.Duration) <-chan time.Time
}

func (h *fakeHost) cleanup() *Cleanup {
	return New(Options{
		Enabled: func() bool { return h.enabled },
		Runtimes: func() []Candidate {
			out := make([]Candidate, 0, len(h.runtimes))
			for _, runtime := range h.runtimes {
				out = append(out, runtime.candidate())
			}
			return out
		},
		Now:   func() time.Time { return h.now },
		After: h.after,
	})
}

func newFakeHost(runtimes ...*fakeRuntime) *fakeHost {
	return &fakeHost{now: sweepTime, enabled: true, runtimes: runtimes}
}

func (h *fakeHost) advance(d time.Duration) { h.now = h.now.Add(d) }

// idleRuntime has been quiet for the full period, passes the baseline and owns no provider work.
func idleRuntime(agentID string) *fakeRuntime {
	return &fakeRuntime{
		identity:       agentID,
		agentID:        agentID,
		sessionID:      "s-" + agentID,
		lastActivityAt: sweepTime.Add(-IdlePeriod),
		eligible:       true,
		probe:          stoppable,
		closeResult:    true,
	}
}

func TestSweepCollectsARuntimeIdleForTheFullPeriod(t *testing.T) {
	idle := idleRuntime("a")
	fresh := idleRuntime("b")
	fresh.lastActivityAt = sweepTime.Add(-IdlePeriod).Add(time.Minute)

	newFakeHost(idle, fresh).cleanup().Sweep()

	if idle.closeCalls != 1 {
		t.Fatalf("runtime idle for the full period: close calls = %d, want 1", idle.closeCalls)
	}
	if fresh.closeCalls != 0 {
		t.Fatalf("runtime idle for 59 minutes: close calls = %d, want 0", fresh.closeCalls)
	}
}

// A collected runtime leaves the registry, so its baseline vetoes from then on. The sweep must
// still close a whole idle family in one pass whatever order the snapshot lists it in: the daemon
// builds the snapshot from a map, so a descendant can come before its ancestor.
func TestSweepCollectsAWholeFamilyInOnePassWhateverTheSnapshotOrder(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order []string
	}{
		{name: "descendant first", order: []string{"child", "grandchild", "parent"}},
		{name: "ancestor first", order: []string{"parent", "child", "grandchild"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := idleRuntime("parent")
			child := idleRuntime("child")
			child.parentAgentID = parent.agentID
			grandchild := idleRuntime("grandchild")
			grandchild.parentAgentID = child.agentID
			byAgentID := map[string]*fakeRuntime{"parent": parent, "child": child, "grandchild": grandchild}
			for _, runtime := range byAgentID {
				// The daemon's baseline vetoes a runtime that is no longer the registered one.
				runtime := runtime
				runtime.onClose = func() { runtime.eligible = false }
			}
			host := newFakeHost()
			for _, agentID := range tc.order {
				host.runtimes = append(host.runtimes, byAgentID[agentID])
			}

			host.cleanup().Sweep()

			for _, agentID := range []string{"parent", "child", "grandchild"} {
				if got := byAgentID[agentID].closeCalls; got != 1 {
					t.Fatalf("%s close calls = %d, want 1: the whole family closes in one sweep", agentID, got)
				}
			}
		})
	}
}

// A descendant that is ineligible, vetoed by its probe or uncollectable still protects its
// ancestors, whatever order the snapshot lists it in.
func TestSweepKeepsAnAncestorOfAVetoingDescendantWhateverTheSnapshotOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*fakeRuntime)
	}{
		{name: "baseline veto", prepare: func(r *fakeRuntime) { r.eligible = false }},
		{
			name: "probe refusal",
			prepare: func(r *fakeRuntime) {
				r.probe = func(context.Context) (bool, error) { return false, nil }
			},
		},
		{name: "no probe", prepare: func(r *fakeRuntime) { r.probe = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := idleRuntime("parent")
			child := idleRuntime("child")
			child.parentAgentID = parent.agentID
			tc.prepare(child)

			newFakeHost(child, parent).cleanup().Sweep()

			if parent.closeCalls != 0 {
				t.Fatalf("parent close calls with a descendant that vetoes = %d, want 0", parent.closeCalls)
			}
			if child.closeCalls != 0 {
				t.Fatalf("child close calls with %s = %d, want 0", tc.name, child.closeCalls)
			}
		})
	}
}

// A descendant that left the registry for any other reason than this sweep's own collection still
// vetoes its ancestors.
func TestSweepKeepsAnAncestorWhoseDescendantLeftTheRegistry(t *testing.T) {
	parent := idleRuntime("parent")
	child := idleRuntime("child")
	child.parentAgentID = parent.agentID
	child.eligible = false

	newFakeHost(child, parent).cleanup().Sweep()

	if parent.closeCalls != 0 {
		t.Fatalf("parent close calls with an unregistered descendant = %d, want 0", parent.closeCalls)
	}
}

func TestVetoRestartsTheFullIdlePeriod(t *testing.T) {
	host := newFakeHost()
	runtime := idleRuntime("a")
	runtime.eligible = false
	host.runtimes = append(host.runtimes, runtime)
	cleanup := host.cleanup()

	cleanup.Sweep()
	runtime.eligible = true
	cleanup.Sweep()
	host.advance(IdlePeriod - time.Minute)
	cleanup.Sweep()
	if runtime.closeCalls != 0 {
		t.Fatalf("close calls after a veto = %d, want 0 until a full period passes", runtime.closeCalls)
	}

	host.advance(time.Minute)
	cleanup.Sweep()
	if runtime.closeCalls != 1 {
		t.Fatalf("close calls a full period after the veto = %d, want 1", runtime.closeCalls)
	}
}

func TestProbeRefusalRestartsTheFullIdlePeriod(t *testing.T) {
	host := newFakeHost()
	runtime := idleRuntime("a")
	runtime.probe = func(context.Context) (bool, error) { return false, nil }
	host.runtimes = append(host.runtimes, runtime)
	cleanup := host.cleanup()

	cleanup.Sweep()
	runtime.probe = stoppable
	cleanup.Sweep()
	host.advance(IdlePeriod - time.Minute)
	cleanup.Sweep()
	if runtime.closeCalls != 0 {
		t.Fatalf("close calls after a refused probe = %d, want 0 until a full period passes", runtime.closeCalls)
	}

	host.advance(time.Minute)
	cleanup.Sweep()
	if runtime.closeCalls != 1 {
		t.Fatalf("close calls a full period after the refusal = %d, want 1", runtime.closeCalls)
	}
}

func TestProbeErrorAndTimeoutRestartTheFullIdlePeriod(t *testing.T) {
	for _, tc := range []struct {
		name   string
		probe  func(context.Context) (bool, error)
		blocks bool
		after  func(time.Duration) <-chan time.Time
	}{
		{
			name:  "error",
			probe: func(context.Context) (bool, error) { return false, errors.New("provider gone") },
		},
		{
			name:   "timeout",
			probe:  stoppable,
			blocks: true,
			after:  fireOnceTimer(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host := newFakeHost()
			runtime := idleRuntime("a")
			release := make(chan struct{})
			runtime.probe = func(ctx context.Context) (bool, error) {
				if tc.blocks {
					<-release
				}
				return tc.probe(ctx)
			}
			host.runtimes = append(host.runtimes, runtime)
			host.after = tc.after
			cleanup := host.cleanup()

			cleanup.Sweep()
			close(release)
			runtime.probe = stoppable
			cleanup.Sweep()
			host.advance(IdlePeriod - time.Minute)
			cleanup.Sweep()
			if runtime.closeCalls != 0 {
				t.Fatalf("close calls after a failed probe = %d, want 0 until a full period passes", runtime.closeCalls)
			}

			host.advance(time.Minute)
			cleanup.Sweep()
			if runtime.closeCalls != 1 {
				t.Fatalf("close calls a full period after the failure = %d, want 1", runtime.closeCalls)
			}
		})
	}
}

// fireOnceTimer returns a timer that fires at once the first time it is asked
// and never again, so one probe times out and every later probe answers.
func fireOnceTimer() func(time.Duration) <-chan time.Time {
	fired := false
	return func(time.Duration) <-chan time.Time {
		if fired {
			return make(chan time.Time)
		}
		fired = true
		ch := make(chan time.Time, 1)
		ch <- sweepTime
		return ch
	}
}

func TestProbeIsNotCalledWhenTheBaselineVetoes(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.eligible = false

	newFakeHost(runtime).cleanup().Sweep()

	if runtime.probeCalls != 0 {
		t.Fatalf("probe calls while the baseline vetoes = %d, want 0", runtime.probeCalls)
	}
}

func TestRuntimeWithoutAProbeIsNeverCollected(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.probe = nil

	newFakeHost(runtime).cleanup().Sweep()

	if runtime.closeCalls != 0 {
		t.Fatalf("close calls for a runtime without a safety probe = %d, want 0", runtime.closeCalls)
	}
}

func TestRuntimeWithoutASessionIsNeverCollected(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.sessionID = ""

	newFakeHost(runtime).cleanup().Sweep()

	if runtime.closeCalls != 0 {
		t.Fatalf("close calls for a runtime without a durable session = %d, want 0", runtime.closeCalls)
	}
}

func TestDescendantWithoutAProbeProtectsItsParent(t *testing.T) {
	parent := idleRuntime("parent")
	child := idleRuntime("child")
	child.parentAgentID = parent.agentID
	child.probe = nil

	newFakeHost(parent, child).cleanup().Sweep()

	if parent.closeCalls != 0 {
		t.Fatalf("parent close calls with an uncollectable child = %d, want 0", parent.closeCalls)
	}
	if child.closeCalls != 0 {
		t.Fatalf("child close calls without a safety probe = %d, want 0", child.closeCalls)
	}
}

func TestDescendantWithProviderHeldWorkVetoesItsParent(t *testing.T) {
	parent := idleRuntime("parent")
	child := idleRuntime("child")
	child.parentAgentID = parent.agentID
	child.probe = func(context.Context) (bool, error) { return false, nil }

	newFakeHost(parent, child).cleanup().Sweep()

	if parent.closeCalls != 0 {
		t.Fatalf("parent close calls with provider-held child work = %d, want 0", parent.closeCalls)
	}
	if child.closeCalls != 0 {
		t.Fatalf("child close calls with provider-held work = %d, want 0", child.closeCalls)
	}
}

func TestFailedCloseKeepsOwnershipAndRestartsTheFullIdlePeriod(t *testing.T) {
	host := newFakeHost()
	runtime := idleRuntime("a")
	runtime.closeResult = false
	host.runtimes = append(host.runtimes, runtime)
	cleanup := host.cleanup()

	cleanup.Sweep()
	runtime.closeResult = true
	cleanup.Sweep()
	host.advance(IdlePeriod - time.Minute)
	cleanup.Sweep()
	if runtime.closeCalls != 1 {
		t.Fatalf("close calls after a refused close = %d, want 1 (the refusal, then nothing until a full period passes)", runtime.closeCalls)
	}

	host.advance(time.Minute)
	cleanup.Sweep()
	if runtime.closeCalls != 2 {
		t.Fatalf("close calls a full period after the refusal = %d, want 2", runtime.closeCalls)
	}
}

func TestRevalidateRejectsANewVetoRaisedDuringTheProbe(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.probe = func(context.Context) (bool, error) {
		runtime.eligible = false
		return true, nil
	}
	runtime.decide = func(revalidate func() bool) bool { return revalidate() }

	newFakeHost(runtime).cleanup().Sweep()

	if runtime.closeCalls != 1 {
		t.Fatalf("close lane calls = %d, want 1", runtime.closeCalls)
	}
}

func TestRevalidateRejectsAFamilyThatGrewWhileTheProbeRan(t *testing.T) {
	host := newFakeHost()
	parent := idleRuntime("parent")
	host.runtimes = append(host.runtimes, parent)
	parent.probe = func(context.Context) (bool, error) {
		child := idleRuntime("child")
		child.parentAgentID = parent.agentID
		host.runtimes = append(host.runtimes, child)
		return true, nil
	}
	parent.decide = func(revalidate func() bool) bool { return revalidate() }

	host.cleanup().Sweep()

	if parent.closeCalls != 1 {
		t.Fatalf("close lane calls = %d, want 1", parent.closeCalls)
	}
}

func TestDisabledHostNeverSweeps(t *testing.T) {
	host := newFakeHost(idleRuntime("a"))
	host.enabled = false

	host.cleanup().Sweep()

	if host.runtimes[0].probeCalls != 0 || host.runtimes[0].closeCalls != 0 {
		t.Fatalf("disabled host: probe calls = %d, close calls = %d, want 0 and 0",
			host.runtimes[0].probeCalls, host.runtimes[0].closeCalls)
	}
}

func TestDisablingDuringAProbeInvalidatesTheSweep(t *testing.T) {
	host := newFakeHost()
	first := idleRuntime("first")
	second := idleRuntime("second")
	first.probe = func(context.Context) (bool, error) {
		host.enabled = false
		return true, nil
	}
	host.runtimes = append(host.runtimes, first, second)

	host.cleanup().Sweep()

	if first.closeCalls != 0 {
		t.Fatalf("first close calls after the host was disabled = %d, want 0", first.closeCalls)
	}
	if second.probeCalls != 0 || second.closeCalls != 0 {
		t.Fatalf("second runtime after the sweep was invalidated: probe calls = %d, close calls = %d, want 0 and 0",
			second.probeCalls, second.closeCalls)
	}
}

func TestInvalidatedProbeDoesNotRestartTheIdleClock(t *testing.T) {
	host := newFakeHost()
	runtime := idleRuntime("a")
	runtime.probe = func(context.Context) (bool, error) {
		host.enabled = false
		return true, nil
	}
	host.runtimes = append(host.runtimes, runtime)
	cleanup := host.cleanup()

	cleanup.Sweep()
	host.enabled = true
	runtime.probe = stoppable
	cleanup.Sweep()

	if runtime.closeCalls != 1 {
		t.Fatalf("close calls once the host is back on = %d, want 1: an invalidated probe must not restart the clock", runtime.closeCalls)
	}
}

func TestDisablingWhileTheCloseLaneWaitsPreventsTheClosure(t *testing.T) {
	host := newFakeHost()
	runtime := idleRuntime("a")
	runtime.onClose = func() { host.enabled = false }
	runtime.decide = func(revalidate func() bool) bool { return revalidate() }
	host.runtimes = append(host.runtimes, runtime)
	cleanup := host.cleanup()

	cleanup.Sweep()
	host.enabled = true
	cleanup.Sweep()

	if runtime.closeCalls != 2 {
		t.Fatalf("close lane calls = %d, want 2 (one refused, one collected): a refused lane must not restart the clock",
			runtime.closeCalls)
	}
}

func TestDisablingLetsAStartedCloseFinishButStopsTheNextClosure(t *testing.T) {
	host := newFakeHost()
	first := idleRuntime("first")
	second := idleRuntime("second")
	first.onClose = func() { host.enabled = false }
	host.runtimes = append(host.runtimes, first, second)
	cleanup := host.cleanup()

	cleanup.Sweep()
	if first.closeCalls != 1 {
		t.Fatalf("started close calls = %d, want 1", first.closeCalls)
	}
	if second.closeCalls != 0 {
		t.Fatalf("next closure calls after the host was disabled = %d, want 0", second.closeCalls)
	}

	host.runtimes = []*fakeRuntime{second}
	host.enabled = true
	cleanup.Sweep()
	if second.closeCalls != 1 {
		t.Fatalf("close calls once the host is back on = %d, want 1", second.closeCalls)
	}
}

func TestCloseWaitsForTheSweepInFlightAndStopsLaterSweeps(t *testing.T) {
	host := newFakeHost()
	runtime := idleRuntime("a")
	release := make(chan struct{})
	laneEntered := make(chan struct{})
	closeReturned := make(chan struct{})
	runtime.onClose = func() {
		close(laneEntered)
		<-release
		select {
		case <-closeReturned:
			t.Error("Close returned while a close lane was still running")
		default:
		}
	}
	host.runtimes = append(host.runtimes, runtime)
	cleanup := host.cleanup()

	swept := make(chan struct{})
	go func() {
		cleanup.Sweep()
		close(swept)
	}()
	<-laneEntered
	go func() {
		cleanup.Close()
		close(closeReturned)
	}()
	waitUntilStopped(t, cleanup)
	close(release)
	<-swept
	<-closeReturned

	cleanup.Sweep()
	if runtime.closeCalls != 1 {
		t.Fatalf("close calls after Close = %d, want 1: a stopped cleanup must not sweep again", runtime.closeCalls)
	}
}

// waitUntilStopped yields until Close has entered its wait for the sweep in flight.
func waitUntilStopped(t *testing.T, cleanup *Cleanup) {
	t.Helper()
	for i := 0; i < 1_000_000; i++ {
		cleanup.mu.Lock()
		stopped := cleanup.stopped
		cleanup.mu.Unlock()
		if stopped {
			return
		}
		runtime.Gosched()
	}
	t.Fatal("Close never started")
}

func TestProbeFromReplacedRuntimeCannotAuthorizeCollection(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	old := idleRuntime("agent")
	old.identity = new(int)
	old.probe = func(context.Context) (bool, error) {
		close(started)
		<-release
		return true, nil
	}
	replacement := idleRuntime("agent")
	replacement.identity = new(int)
	closeAccepted := false
	old.decide = func(revalidate func() bool) bool {
		closeAccepted = revalidate()
		return closeAccepted
	}
	host := newFakeHost(old)
	cleanup := host.cleanup()
	done := make(chan struct{})
	go func() { cleanup.Sweep(); close(done) }()
	<-started
	host.runtimes = []*fakeRuntime{replacement}
	close(release)
	<-done
	if old.closeCalls != 1 || closeAccepted {
		t.Fatalf("obsolete runtime close attempts = %d, accepted = %t; want one rejected attempt", old.closeCalls, closeAccepted)
	}
	if replacement.closeCalls != 0 {
		t.Fatalf("replacement close calls = %d, want 0", replacement.closeCalls)
	}
}
