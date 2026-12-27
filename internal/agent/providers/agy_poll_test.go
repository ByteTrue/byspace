package providers

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func agyPollingSession(t *testing.T, files agyTranscriptFiles) *ACPSession {
	t.Helper()
	dir := t.TempDir()
	agyWriteSteps(t, dir, "root", false)
	s := &ACPSession{provider: "agy", preset: "agy"}
	root := &agyOwner{id: "root", reader: agyTranscript{base: dir, id: "root", path: agyTranscriptPath(dir, "root"), files: files}}
	s.agy = &agySubagents{session: s, root: root, order: []*agyOwner{root}, ready: true,
		calls: map[string]*agyInvocation{"spawn": {name: "invoke_subagent"}}}
	return s
}

func TestAGYBackgroundPollDoesNotQueueBehindBusySettlement(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	files := &agyMeasuredFiles{afterStat: func() {
		close(entered)
		<-release
	}}
	s := agyPollingSession(t, files)
	first, second := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	go func() { s.pollAGYSubagents(); close(first) }()
	defer func() {
		once.Do(func() { close(release) })
		<-first
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("first poll did not reach the filesystem gate")
	}
	go func() { s.pollAGYSubagents(); close(second) }()
	select {
	case <-second:
	case <-ctx.Done():
		once.Do(func() { close(release) })
		<-second
		t.Fatal("redundant background poll queued on the native event/settlement locks")
	}
	if counts := files.snapshot(); counts.Open != 1 {
		t.Fatalf("busy poll performed filesystem work: %+v", counts)
	}
}

func TestAGYBackgroundPollYieldsToStateReaders(t *testing.T) {
	files := &agyMeasuredFiles{}
	s := agyPollingSession(t, files)
	s.mu.Lock()
	defer s.mu.Unlock()
	done := make(chan struct{})
	go func() { s.pollAGYSubagents(); close(done) }()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("background poll queued behind a state reader")
	}
	if !s.emitMu.TryLock() {
		t.Fatal("skipped background poll retained the event lock")
	}
	s.emitMu.Unlock()
	if counts := files.snapshot(); counts.Open != 0 {
		t.Fatalf("skipped background poll opened transcripts: %+v", counts)
	}
}

func TestAGYSlowPollDoesNotAccumulateTicks(t *testing.T) {
	files := &agyMeasuredFiles{}
	s := agyPollingSession(t, files)
	// Only time inside this bubble advances. The filesystem gate simulates a
	// slow scan without sleeping or imposing scheduler/filesystem load on the host.
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		files.afterStat = func() { close(entered); <-release }
		stop, done := make(chan struct{}), make(chan struct{})
		go func() { s.runAGYPoller(stop); close(done) }()
		defer func() {
			once.Do(func() { close(release) })
			close(stop)
			<-done
		}()
		synctest.Wait()
		<-time.After(agyPollInterval)
		<-entered
		<-time.After(3 * agyPollInterval)
		once.Do(func() { close(release) })
		synctest.Wait()
		if counts := files.snapshot(); counts.Open != 1 {
			t.Fatalf("slow scan immediately replayed a queued tick: %+v", counts)
		}
		<-time.After(agyPollInterval)
		synctest.Wait()
		if counts := files.snapshot(); counts.Open != 2 {
			t.Fatalf("next scan did not wait one interval after completion: %+v", counts)
		}
	})
}
