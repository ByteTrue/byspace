package idlecleanup

import (
	"context"
	"testing"
	"time"
)

func TestCollectClosesARuntimeWithoutWaitingForTheIdlePeriod(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.lastActivityAt = sweepTime

	collected := newFakeHost(runtime).cleanup().Collect("a")

	if !collected {
		t.Fatal("Collect reported the runtime as kept, want it collected")
	}
	if runtime.closeCalls != 1 {
		t.Fatalf("close lane calls = %d, want 1", runtime.closeCalls)
	}
}

func TestCollectReportsTheCloseLaneAnswer(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.closeResult = false

	if newFakeHost(runtime).cleanup().Collect("a") {
		t.Fatal("Collect reported a refused close as collected")
	}
	if runtime.closeCalls != 1 {
		t.Fatalf("close lane calls = %d, want 1", runtime.closeCalls)
	}
}

func TestCollectHonoursTheSameVetoesAsTheSweep(t *testing.T) {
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
		{
			name:    "probe error",
			prepare: func(r *fakeRuntime) { r.probe = func(context.Context) (bool, error) { return false, errProbe } },
		},
		{name: "no probe", prepare: func(r *fakeRuntime) { r.probe = nil }},
		{name: "no durable session", prepare: func(r *fakeRuntime) { r.sessionID = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := idleRuntime("a")
			tc.prepare(runtime)

			if newFakeHost(runtime).cleanup().Collect("a") {
				t.Fatalf("Collect collected a runtime with: %s", tc.name)
			}
			if runtime.closeCalls != 0 {
				t.Fatalf("close lane calls = %d, want 0", runtime.closeCalls)
			}
		})
	}
}

func TestCollectKeepsAParentWhoseChildHoldsProviderWork(t *testing.T) {
	parent := idleRuntime("parent")
	child := idleRuntime("child")
	child.parentAgentID = parent.agentID
	child.probe = func(context.Context) (bool, error) { return false, nil }

	if newFakeHost(parent, child).cleanup().Collect("parent") {
		t.Fatal("Collect collected a parent whose child holds provider work")
	}
	if parent.closeCalls != 0 {
		t.Fatalf("parent close lane calls = %d, want 0", parent.closeCalls)
	}
}

func TestCollectRejectsAVetoRaisedWhileTheProbeRan(t *testing.T) {
	runtime := idleRuntime("a")
	runtime.probe = func(context.Context) (bool, error) {
		runtime.eligible = false
		return true, nil
	}
	runtime.decide = func(revalidate func() bool) bool { return revalidate() }

	if newFakeHost(runtime).cleanup().Collect("a") {
		t.Fatal("Collect collected a runtime that vetoed while the probe ran")
	}
	if runtime.closeCalls != 1 {
		t.Fatalf("close lane calls = %d, want 1", runtime.closeCalls)
	}
}

func TestCollectDoesNotActAfterClose(t *testing.T) {
	runtime := idleRuntime("a")
	cleanup := newFakeHost(runtime).cleanup()
	cleanup.Close()

	if cleanup.Collect("a") {
		t.Fatal("a stopped cleanup collected a runtime")
	}
	if runtime.probeCalls != 0 || runtime.closeCalls != 0 {
		t.Fatalf("stopped cleanup: probe calls = %d, close calls = %d, want 0 and 0",
			runtime.probeCalls, runtime.closeCalls)
	}
}

func TestCollectReportsAnAgentThatIsNotLoaded(t *testing.T) {
	runtime := idleRuntime("a")

	if newFakeHost(runtime).cleanup().Collect("missing") {
		t.Fatal("Collect reported an agent that is not loaded as collected")
	}
	if runtime.probeCalls != 0 || runtime.closeCalls != 0 {
		t.Fatalf("unknown agent: probe calls = %d, close calls = %d, want 0 and 0",
			runtime.probeCalls, runtime.closeCalls)
	}
}

func TestSweepCollectsAnAlwaysCollectableRuntimeWithTheHostSwitchOff(t *testing.T) {
	host := newFakeHost(idleRuntime("plain"))
	chief := idleRuntime("chief")
	chief.alwaysCollectable = true
	host.runtimes = append(host.runtimes, chief)
	host.enabled = false

	host.cleanup().Sweep()

	if chief.closeCalls != 1 {
		t.Fatalf("always collectable close calls with the host switch off = %d, want 1", chief.closeCalls)
	}
	if host.runtimes[0].probeCalls != 0 || host.runtimes[0].closeCalls != 0 {
		t.Fatalf("ordinary runtime with the host switch off: probe calls = %d, close calls = %d, want 0 and 0",
			host.runtimes[0].probeCalls, host.runtimes[0].closeCalls)
	}
}

func TestSweepCollectsAnAlwaysCollectableRuntimeWithTheHostSwitchOffAtOnce(t *testing.T) {
	host := newFakeHost(idleRuntime("chief"))
	host.runtimes[0].alwaysCollectable = true
	host.runtimes[0].lastActivityAt = sweepTime
	host.enabled = false

	host.cleanup().Sweep()

	if host.runtimes[0].closeCalls != 0 {
		t.Fatalf("close calls for a runtime that just ran = %d, want 0", host.runtimes[0].closeCalls)
	}

	if !host.cleanup().Collect("chief") {
		t.Fatal("Collect kept an always collectable runtime with the host switch off")
	}
	if host.runtimes[0].closeCalls != 1 {
		t.Fatalf("close calls after Collect = %d, want 1", host.runtimes[0].closeCalls)
	}
}

func TestAlwaysCollectableRuntimeKeepsTheVetoesWithTheHostSwitchOff(t *testing.T) {
	host := newFakeHost(idleRuntime("chief"))
	host.runtimes[0].alwaysCollectable = true
	host.runtimes[0].eligible = false
	host.enabled = false

	host.cleanup().Sweep()
	if host.cleanup().Collect("chief") {
		t.Fatal("an always collectable runtime was collected while the baseline vetoed")
	}

	host.runtimes[0].eligible = true
	host.runtimes[0].probe = func(context.Context) (bool, error) { return false, nil }
	if host.cleanup().Collect("chief") {
		t.Fatal("an always collectable runtime was collected while its probe refused")
	}
	if host.runtimes[0].closeCalls != 0 {
		t.Fatalf("close calls = %d, want 0", host.runtimes[0].closeCalls)
	}
}

func TestDisablingTheHostSwitchDoesNotRestartTheClockOfAnAlwaysCollectableRuntime(t *testing.T) {
	host := newFakeHost(idleRuntime("chief"))
	host.runtimes[0].alwaysCollectable = true
	host.runtimes[0].lastActivityAt = sweepTime.Add(-IdlePeriod).Add(time.Minute)
	host.enabled = false
	cleanup := host.cleanup()

	cleanup.Sweep()
	host.advance(time.Minute)
	cleanup.Sweep()

	if host.runtimes[0].closeCalls != 1 {
		t.Fatalf("close calls a full period after the last activity = %d, want 1", host.runtimes[0].closeCalls)
	}
}
