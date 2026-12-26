package proc

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProcessIdentityFailsClosed(t *testing.T) {
	if processIdentityMatchesWith(func(int) (string, bool, error) { return "", true, nil }, 123, "") {
		t.Fatal("missing original identity was trusted")
	}
	query := func(int) (string, bool, error) {
		return "", true, errors.New("query failed")
	}
	if processIdentityMatchesWith(query, 123, "original") {
		t.Fatal("identity query failure was trusted")
	}
	query = func(int) (string, bool, error) { return "replacement", true, nil }
	if processIdentityMatchesWith(query, 123, "original") {
		t.Fatal("replacement identity was trusted")
	}
	query = func(int) (string, bool, error) { return "", false, nil }
	if !processIdentityMatchesWith(query, 123, "original") {
		t.Fatal("authoritative absent root blocked original-descendant handling")
	}
}

func shutdownOpsForTest(alive func(int, bool, string) bool, signal func(int, bool, string)) processTreeOps {
	return processTreeOps{
		phase:  100 * time.Millisecond,
		alive:  alive,
		signal: signal,
	}
}

func TestShutdownProcessTreeCompletedRootSendsNoSignal(t *testing.T) {
	var rootComplete bool
	var signals []bool
	ops := shutdownOpsForTest(
		func(_ int, complete bool, _ string) bool { rootComplete = complete; return false },
		func(_ int, force bool, _ string) { signals = append(signals, force) },
	)
	done := make(chan struct{})
	close(done)
	if err := shutdownProcessTree(ops, 123, done, "original"); err != nil {
		t.Fatal(err)
	}
	if len(signals) != 0 {
		t.Fatalf("completed process tree received signals: %v", signals)
	}
	if !rootComplete {
		t.Fatal("liveness check was not told that the original root completed")
	}
}

func TestShutdownProcessTreeRootCompletionDoesNotSkipLiveTreeForce(t *testing.T) {
	var signals []bool
	ops := shutdownOpsForTest(
		func(int, bool, string) bool { return true },
		func(_ int, force bool, _ string) { signals = append(signals, force) },
	)
	done := make(chan struct{})
	close(done)
	if err := shutdownProcessTree(ops, 123, done, "original"); err == nil || !strings.Contains(err.Error(), "still alive") {
		t.Fatalf("shutdown error = %v, want still-alive timeout", err)
	}
	if len(signals) != 2 || signals[0] || !signals[1] {
		t.Fatalf("signals = %v, want graceful then force", signals)
	}
}

func TestShutdownProcessTreeAllowsGracefulDescendantExitAfterRootCompletes(t *testing.T) {
	checks := 0
	var signals []bool
	ops := shutdownOpsForTest(
		func(int, bool, string) bool { checks++; return checks < 3 },
		func(_ int, force bool, _ string) { signals = append(signals, force) },
	)
	done := make(chan struct{})
	close(done)
	if err := shutdownProcessTree(ops, 123, done, "original"); err != nil {
		t.Fatal(err)
	}
	if len(signals) != 1 || signals[0] {
		t.Fatalf("signals = %v, want graceful only", signals)
	}
	if checks < 3 {
		t.Fatal("shutdown did not observe the descendant's graceful exit")
	}
}

func TestShutdownProcessTreeNormalExitAndTimeoutRunIndependentlyInParallel(t *testing.T) {
	const phase = 40 * time.Millisecond
	done := make(chan struct{})
	close(done)

	var normalSignals []bool
	normal := processTreeOps{
		phase: phase,
		alive: func(int, bool, string) bool { return false },
		signal: func(_ int, force bool, _ string) {
			normalSignals = append(normalSignals, force)
		},
	}
	var timeoutSignals []bool
	timeout := processTreeOps{
		phase: phase,
		alive: func(int, bool, string) bool { return true },
		signal: func(_ int, force bool, _ string) {
			timeoutSignals = append(timeoutSignals, force)
		},
	}

	var wg sync.WaitGroup
	var normalErr, timeoutErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		normalErr = shutdownProcessTree(normal, 111, done, "original")
	}()
	go func() {
		defer wg.Done()
		timeoutErr = shutdownProcessTree(timeout, 222, done, "original")
	}()
	wg.Wait()

	if normalErr != nil {
		t.Fatalf("normal exit error = %v", normalErr)
	}
	if len(normalSignals) != 0 {
		t.Fatalf("normal exit signals = %v, want none", normalSignals)
	}
	if timeoutErr == nil || !strings.Contains(timeoutErr.Error(), "still alive after forced shutdown") {
		t.Fatalf("timeout error = %v, want still-alive failure", timeoutErr)
	}
	if len(timeoutSignals) != 2 || timeoutSignals[0] || !timeoutSignals[1] {
		t.Fatalf("timeout signals = %v, want graceful then force", timeoutSignals)
	}
}
