package server

import (
	"strconv"
	"testing"
	"testing/synctest"
	"time"
)

func newPacingStore(compare func(string, string) bool) *daemonPasswordStore {
	return newDaemonPasswordStore(daemonPasswordStoreOptions{
		initialHash: "first", comparePassword: compare,
		limiter: newPasswordAttemptLimiter(passwordLimiterOptions{
			maxConcurrent: passwordIntPtr(1), maxQueued: passwordIntPtr(2), freeFailures: passwordIntPtr(0),
		}),
	})
}

func TestSourcePacingFairness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPacingStore(func(label, _ string) bool { return label == "ok" })
		s.verifyFrom("A", "retry")
		start := time.Now()
		result := make(chan passwordVerifyResult, 1)
		go func() { result <- s.verifyFrom("A", "ok") }()
		synctest.Wait()
		if r := s.verifyFrom("A", "ok"); !r.Throttled {
			t.Fatal("duplicate cooling retry accepted")
		}
		if r := s.verifyFrom("B", "ok"); !r.OK {
			t.Fatal("eligible B refused")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("B waited %v", elapsed)
		}
		if r := <-result; !r.OK {
			t.Fatal("A did not resume")
		}
		if elapsed := time.Since(start); elapsed != 500*time.Millisecond {
			t.Fatalf("A waited %v", elapsed)
		}
	})
}

func TestSourcePacingQueueBounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := newPacingStore(func(label, _ string) bool {
			if label == "hold" {
				<-release
			}
			return true
		})
		results := make(chan passwordVerifyResult, 3)
		go func() { results <- s.verifyFrom("A", "hold") }()
		synctest.Wait()
		go func() { results <- s.verifyFrom("A", "ok") }()
		synctest.Wait()
		if !s.verifyFrom("A", "ok").Throttled {
			t.Fatal("third A occupied B's queue position")
		}
		go func() { results <- s.verifyFrom("B", "ok") }()
		synctest.Wait()
		if !s.verifyFrom("C", "ok").Throttled {
			t.Fatal("global queue exceeded")
		}
		close(release)
		for range 3 {
			if !(<-results).OK {
				t.Fatal("admitted request failed")
			}
		}
	})
}

func TestSourcePacingRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := newPacingStore(func(label, version string) bool {
			if label == "hold" {
				<-release
			}
			if label == "stale" {
				t.Error("stale waiter reached verifier")
			}
			return label == version
		})
		s.verifyFrom("A", "retry")
		waiting := make(chan passwordVerifyResult, 2)
		go func() { waiting <- s.verifyFrom("A", "stale") }()
		synctest.Wait()
		active := make(chan passwordVerifyResult, 1)
		go func() { active <- s.verifyFrom("B", "hold") }()
		synctest.Wait()
		go func() { waiting <- s.verifyFrom("C", "stale") }()
		synctest.Wait()
		start := time.Now()
		s.reloadFromPersisted("second")
		for range 2 {
			if (<-waiting).OK {
				t.Fatal("stale waiter admitted")
			}
		}
		close(release)
		if (<-active).OK {
			t.Fatal("old comparison admitted")
		}
		for _, source := range []string{"A", "B", "C"} {
			if !s.verifyFrom(source, "second").OK {
				t.Fatalf("fresh attempt refused for %s", source)
			}
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("rotation carried over %v of delay", elapsed)
		}
	})
}

func TestSourcePacingRechecksQueuedRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		s := newPacingStore(func(label, _ string) bool {
			if label == "first" {
				<-release
				return false
			}
			return true
		})
		first := make(chan passwordVerifyResult, 1)
		go func() { first <- s.verifyFrom("A", "first") }()
		synctest.Wait()
		retry := make(chan passwordVerifyResult, 1)
		go func() { retry <- s.verifyFrom("A", "retry") }()
		synctest.Wait()
		close(release)
		if (<-first).OK {
			t.Fatal("unexpected success")
		}
		synctest.Wait()
		start := time.Now()
		if !s.verifyFrom("B", "ok").OK {
			t.Fatal("eligible B refused")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("B waited %v", elapsed)
		}
		if !(<-retry).OK {
			t.Fatal("retry failed")
		}
		if elapsed := time.Since(start); elapsed != 500*time.Millisecond {
			t.Fatalf("queued retry waited %v", elapsed)
		}
	})
}

func TestSourcePacingEvictsIdleHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newPacingStore(func(label, _ string) bool { return label == "ok" })
		s.verifyFrom("old", "retry")
		for i := range 1024 {
			if r := s.verifyFrom(strconv.Itoa(i), "retry"); r.Throttled {
				t.Fatalf("idle history blocked source %d", i)
			}
		}
		start := time.Now()
		if !s.verifyFrom("old", "ok").OK {
			t.Fatal("evicted source could not return")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("old history survived eviction for %v", elapsed)
		}
		if !s.verifyFrom("1023", "ok").OK {
			t.Fatal("recent source refused")
		}
		if elapsed := time.Since(start); elapsed != 500*time.Millisecond {
			t.Fatalf("recent history delay %v", elapsed)
		}
	})
}

func TestSourcePacingResetReleasesReservations(t *testing.T) {
	l := newPasswordAttemptLimiter(passwordLimiterOptions{
		maxConcurrent: passwordIntPtr(1), maxQueued: passwordIntPtr(1),
	})
	// Pause after reservation, before either caller can observe cancellation.
	first := l.begin("A")
	second := l.begin("B")
	if first == nil {
		t.Fatal("first reservation refused")
	}
	if second == nil {
		t.Fatal("second reservation refused")
	}
	l.Reset()
	fresh := l.begin("C")
	if fresh == nil {
		t.Fatal("reset left canceled reservations charged")
	}
	queued := l.begin("D")
	if queued == nil {
		t.Fatal("fresh queue slot unavailable")
	}
	stale := func() bool { t.Fatal("retired comparison ran"); return false }
	l.run(first, stale)
	l.run(second, stale)
	if l.begin("E") != nil {
		t.Fatal("retired callers released fresh capacity")
	}
	for _, request := range []*passwordSource{fresh, queued} {
		if !l.run(request, func() bool { return true }).OK {
			t.Fatal("fresh comparison refused")
		}
	}
}
