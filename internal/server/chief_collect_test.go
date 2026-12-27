package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/server/idlecleanup"
	"github.com/ByteTrue/byspace/internal/store"
)

// collectableChiefSession is a Chief session that also answers the collector's safety probe, so a
// deliberate collection can be exercised without a provider.
type collectableChiefSession struct {
	*idleChiefSession
	mu         sync.Mutex
	probeCalls int
	closeCalls int
}

func (s *collectableChiefSession) CanStopRuntime(context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probeCalls++
	return true, nil
}

func (s *collectableChiefSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeCalls++
	return nil
}

func (s *collectableChiefSession) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeCalls
}

// collectableChiefRuntime is one loaded Chief session the collector accepts: a stored record and a
// durable provider session on disk.
type collectableChiefRuntime struct {
	rec     store.AgentRecord
	mp      *managedAgent
	session *collectableChiefSession
	path    string
}

// collectableChiefFixture is the idle Chief fixture whose side session the collector can close.
type collectableChiefFixture struct {
	*idleChiefFixture
	runtime collectableChiefRuntime
}

func newCollectableChiefFixture(t *testing.T) *collectableChiefFixture {
	t.Helper()
	f := newIdleChiefFixture(t)
	c := &collectableChiefFixture{idleChiefFixture: f}
	c.runtime = c.loadCollectable(f.rec, f.session)
	return c
}

// loadCollectable gives a Chief record a durable provider session and loads it.
func (f *collectableChiefFixture) loadCollectable(rec store.AgentRecord, session *idleChiefSession) collectableChiefRuntime {
	f.t.Helper()
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(f.t, rec.Cwd))
	if err := f.srv.store.UpsertAgent(rec); err != nil {
		f.t.Fatal(err)
	}
	collectable := &collectableChiefSession{idleChiefSession: session}
	mp := &managedAgent{record: rec, session: collectable}
	f.srv.mu.Lock()
	f.srv.agents[rec.ID] = mp
	f.srv.mu.Unlock()
	return collectableChiefRuntime{rec: rec, mp: mp, session: collectable, path: rec.Persistence.SessionID}
}

// loadMainSession creates the Chief main session, gives it a durable provider session and loads it.
func (f *collectableChiefFixture) loadMainSession() collectableChiefRuntime {
	f.t.Helper()
	mainRec, err := f.bridge.EnsureMainAgent()
	if err != nil {
		f.t.Fatal(err)
	}
	return f.loadCollectable(*mainRec, newIdleChiefSession(mainRec.Cwd))
}

func (f *collectableChiefFixture) registered(rt collectableChiefRuntime) bool {
	f.srv.mu.Lock()
	defer f.srv.mu.Unlock()
	return f.srv.agents[rt.rec.ID] != nil
}

// assertCollected is the contract every deliberate Chief collection has to meet: the runtime is
// gone, its close was deliberate, and the session is closed rather than failed or asking for
// attention.
//
// Unregistering is the collector's first step: it has to block new prompts before it closes
// anything, and it cannot write "closed" until the session did close. A test that only watched the
// registry can therefore be reading the record while the collection is still in progress, so wait
// for the last thing the collector does before reading what it left behind.
func (f *collectableChiefFixture) assertCollected(rt collectableChiefRuntime) {
	f.t.Helper()
	if f.registered(rt) {
		f.t.Fatal("the runtime is still registered")
	}
	var stored store.AgentRecord
	waitForCondition(f.t, 10*time.Second, func() bool {
		rec, err := f.srv.store.GetAgent(rt.rec.ID)
		if err != nil || rec == nil {
			return false
		}
		stored = *rec
		return stored.LastStatus == "closed"
	}, "the stored record to be marked closed")
	if got := rt.session.closeCount(); got != 1 {
		f.t.Fatalf("close calls = %d, want 1", got)
	}
	if !rt.mp.closing.Load() {
		f.t.Fatal("the close was not marked deliberate")
	}
	if stored.LastError != nil {
		f.t.Fatalf("stored error = %v, want none", *stored.LastError)
	}
	if stored.RequiresAttention || stored.AttentionReason != nil {
		f.t.Fatalf("attention = %v/%v, want untouched", stored.RequiresAttention, stored.AttentionReason)
	}
}

// assertNothingSent is the other half of the contract: a collection neither prompts the session nor
// compacts its provider context.
func (f *collectableChiefFixture) assertNothingSent(rt collectableChiefRuntime) {
	f.t.Helper()
	if prompts := rt.session.recordedPrompts(); len(prompts) != 0 {
		f.t.Fatalf("collection sent something to the session: %q", prompts)
	}
	if compactions := rt.session.recordedCompactions(); len(compactions) != 0 {
		f.t.Fatalf("collection compacted the provider context: %q", compactions)
	}
}

// writeMemory changes the workspace memory the context region is generated from, the way a memory
// sync or a Dream run does.
func (f *collectableChiefFixture) writeMemory(text string) {
	f.t.Helper()
	path := filepath.Join(f.bridge.workspaceDir(), "memory", "MEMORY.md")
	if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// syncMemoryFromOutside rewrites the context region the way a memory sync run outside the daemon
// does: the daemon is never told, and only the file shows it.
func (f *collectableChiefFixture) syncMemoryFromOutside() {
	f.t.Helper()
	if _, err := chief.SyncWorkspaceContext(f.bridge.workspaceDir()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *collectableChiefFixture) contextRegion() string {
	f.t.Helper()
	region, err := chief.ContextRegion(f.bridge.workspaceDir())
	if err != nil {
		f.t.Fatal(err)
	}
	return region
}

func (f *collectableChiefFixture) writeSessionHistory(text string) {
	f.t.Helper()
	row := `{"type":"message","id":"m1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":"` + text + `"}]}}`
	if err := os.WriteFile(f.runtime.path, []byte(row+"\n"), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// endAutomaticTurn runs one automatic Chief turn to completion, the way a cron, heartbeat or dream
// turn ends, and returns once the turn and whatever its end triggered are done. The turn's context is
// only canceled after it returned, so the turn always takes the completed path.
func (f *collectableChiefFixture) endAutomaticTurn(prompt string) {
	f.t.Helper()
	entered, release := f.session.gatePrompt()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.bridge.runChiefTurn(ctx, f.runtime.mp, prompt, true)
	}()
	// runChiefTurn registers the in-flight turn before it prompts the session.
	<-entered
	f.bridge.OnAgentTurnCompleted(f.rec, "done")
	release()
	<-done
}

// The idle window archives the checkpoint, re-syncs the context region and then closes the runtime
// deliberately.
func TestIdleChiefWindowArchivesSyncsAndCollectsTheRuntime(t *testing.T) {
	f := newCollectableChiefFixture(t)
	f.writeMemory("the deploy target is staging")

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	if entries := f.journal(); len(entries) != 1 || entries[0].Content != idleChiefCheckpoint {
		t.Fatalf("journal = %#v, want one checkpoint", entries)
	}
	if region := f.contextRegion(); !strings.Contains(region, "the deploy target is staging") {
		t.Fatal("the context region was not re-synced")
	}
	f.assertCollected(f.runtime)
	f.assertNothingSent(f.runtime)
}

// The next message resumes the collected Chief session on its durable provider session.
func TestNextMessageResumesTheCollectedChiefSession(t *testing.T) {
	f := newCollectableChiefFixture(t)
	f.writeSessionHistory("remember the launch code")

	f.sweep()
	f.sweepAfter(15 * time.Minute)
	f.assertCollected(f.runtime)

	resumed := newIdleStubPiSession()
	var handle string
	f.srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		handle = cfg.SessionHandle
		return resumed, nil
	}

	next, err := f.srv.admitPrompt(f.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.releasePromptAdmission(next)
	if next == f.runtime.mp {
		t.Fatal("the prompt reused the collected runtime")
	}
	if handle != f.runtime.path {
		t.Fatalf("session handle = %q, want the durable session %q", handle, f.runtime.path)
	}
	seeded := resumed.seededEntries()
	if len(seeded) != 1 || seeded[0].Item.Text != "remember the launch code" {
		t.Fatalf("seeded = %+v, want the message the session file holds", seeded)
	}
}

// Chief sessions are collected whatever the global idle runtime cleanup setting says.
func TestChiefSessionsAreCollectableWithTheGlobalSettingOff(t *testing.T) {
	t.Run("side session", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.turnGlobalCleanupOff()

		f.sweep()
		f.sweepAfter(15 * time.Minute)

		f.assertCollected(f.runtime)
	})

	t.Run("main session", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.turnGlobalCleanupOff()
		main := f.loadMainSession()

		f.sweep()
		f.sweepAfter(15 * time.Minute)

		f.assertCollected(main)
		f.assertCollected(f.runtime)
	})
}

func (f *collectableChiefFixture) turnGlobalCleanupOff() {
	f.t.Helper()
	if _, err := f.srv.store.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": false}); err != nil {
		f.t.Fatal(err)
	}
	if f.srv.idleRuntimeCleanupEnabled() {
		f.t.Fatal("the global idle runtime cleanup setting is still on")
	}
}

// With the idle window disabled, the ordinary hourly sweep still collects the Chief sessions,
// whatever the global idle runtime cleanup setting says.
func TestChiefFallsBackToTheHourlySweepWhenTheIdleWindowIsDisabled(t *testing.T) {
	t.Run("side session", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.assertHourlyFallback(f.runtime)
	})

	t.Run("main session", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.assertHourlyFallback(f.loadMainSession())
	})
}

// assertHourlyFallback disables the idle window and the global setting, then checks that the
// ordinary sweep leaves the runtime alone until the hourly period elapsed.
func (f *collectableChiefFixture) assertHourlyFallback(rt collectableChiefRuntime) {
	f.t.Helper()
	f.saveChiefConfig(map[string]any{"sessionTtlMinutes": 0})
	f.turnGlobalCleanupOff()
	clock := &idleTestClock{now: time.Now().UTC()}
	f.srv.idleCleanup = idlecleanup.New(idlecleanup.Options{
		Enabled:  f.srv.idleRuntimeCleanupEnabled,
		Runtimes: f.srv.idleRuntimeCandidates,
		Now:      clock.Now,
		After:    func(time.Duration) <-chan time.Time { return make(chan time.Time) },
	})

	f.sweep()
	f.sweepAfter(24 * time.Hour)
	if entries := f.journal(); len(entries) != 0 {
		f.t.Fatalf("idle archiving ran while disabled: %#v", entries)
	}
	f.srv.idleCleanup.Sweep()
	if !f.registered(rt) {
		f.t.Fatal("collected before the hourly period elapsed")
	}

	clock.Advance(time.Hour)
	f.srv.idleCleanup.Sweep()
	f.assertCollected(rt)
}

// hourlySweep runs the ordinary idle sweep with the idle window disabled, one hour after the
// session's last activity.
func (f *collectableChiefFixture) hourlySweep() {
	f.t.Helper()
	f.saveChiefConfig(map[string]any{"sessionTtlMinutes": 0})
	clock := &idleTestClock{now: time.Now().UTC()}
	f.srv.idleCleanup = idlecleanup.New(idlecleanup.Options{
		Enabled:  f.srv.idleRuntimeCleanupEnabled,
		Runtimes: f.srv.idleRuntimeCandidates,
		Now:      clock.Now,
		After:    func(time.Duration) <-chan time.Time { return make(chan time.Time) },
	})
	clock.Advance(time.Hour)
	f.srv.idleCleanup.Sweep()
}

// Whatever closes a Chief runtime, what it said since the last checkpoint is journalled first and
// the region it will read on resume is rebuilt: the hourly sweep and a context change follow the
// same order the idle window does.
func TestEveryChiefCollectionJournalsACheckpointAndSyncsTheRegion(t *testing.T) {
	t.Run("hourly sweep", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.writeMemory("the deploy target is staging")

		f.hourlySweep()

		if entries := f.journal(); len(entries) != 1 || entries[0].Content != idleChiefCheckpoint {
			t.Fatalf("journal = %#v, want one checkpoint", entries)
		}
		if region := f.contextRegion(); !strings.Contains(region, "the deploy target is staging") {
			t.Fatal("the context region was not re-synced")
		}
		f.assertCollected(f.runtime)
		f.assertNothingSent(f.runtime)
	})

	t.Run("context change at the end of a turn", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.writeMemory("the deploy target is staging")
		f.syncMemoryFromOutside()

		f.bridge.OnAgentTurnCompleted(f.rec, "done")

		waitForCondition(t, 10*time.Second, func() bool { return !f.registered(f.runtime) },
			"the runtime was not collected at the end of the turn")
		if entries := f.journal(); len(entries) != 1 || entries[0].Content != idleChiefCheckpoint {
			t.Fatalf("journal = %#v, want one checkpoint", entries)
		}
		f.assertCollected(f.runtime)
	})
}

// A checkpoint that could not be written keeps the runtime: closing it would leave the
// conversation out of the journal until the session is resumed and goes quiet again.
func TestChiefCollectionKeepsTheRuntimeWhenTheCheckpointFails(t *testing.T) {
	f := newCollectableChiefFixture(t)
	f.bridge.archiveRunner = func(string) (string, error) { return "", errors.New("archiver down") }

	if f.srv.idleCleanup.Collect(f.rec.ID) {
		t.Fatal("collected a session whose checkpoint could not be written")
	}
	if !f.registered(f.runtime) {
		t.Fatal("the runtime was closed without a checkpoint")
	}
	if got := f.runtime.session.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
	if entries := f.journal(); len(entries) != 0 {
		t.Fatalf("journal = %#v, want nothing", entries)
	}
}

// An automatic Chief turn in flight vetoes the collection.
func TestChiefAutomaticTurnInFlightVetoesCollection(t *testing.T) {
	f := newCollectableChiefFixture(t)
	finish := f.startAutomaticTurn("heartbeat check")
	defer finish()

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	if entries := f.journal(); len(entries) != 0 {
		t.Fatalf("archived a session with an automatic turn in flight: %#v", entries)
	}
	if f.srv.idleCleanup.Collect(f.rec.ID) {
		t.Fatal("collected a session with an automatic turn in flight")
	}
	if !f.registered(f.runtime) {
		t.Fatal("the runtime was collected while an automatic turn was in flight")
	}
	if got := f.runtime.session.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
}

// The context region changed: the runtime is collected at the end of the next completed turn,
// whatever the global idle runtime cleanup setting says.
func TestChiefRuntimeIsCollectedAtTheEndOfTheTurnAfterTheContextRegionChanged(t *testing.T) {
	t.Run("side session", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.turnGlobalCleanupOff()
		f.writeMemory("the deploy target is staging")
		f.syncMemoryFromOutside()
		if !f.registered(f.runtime) {
			t.Fatal("the context change alone collected the runtime")
		}

		f.bridge.OnAgentTurnCompleted(f.rec, "done")

		waitForCondition(t, 10*time.Second, func() bool { return !f.registered(f.runtime) },
			"the runtime was not collected at the end of the turn")
		f.assertCollected(f.runtime)
		f.assertNothingSent(f.runtime)
	})

	t.Run("main session", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.turnGlobalCleanupOff()
		main := f.loadMainSession()
		f.writeMemory("the deploy target is staging")
		f.syncMemoryFromOutside()

		f.bridge.OnAgentTurnCompleted(main.rec, "done")

		waitForCondition(t, 10*time.Second, func() bool { return !f.registered(main) },
			"the runtime was not collected at the end of the turn")
		f.assertCollected(main)
		f.assertNothingSent(main)
	})
}

// An automatic turn collects the changed context at its end, and only then.
func TestChiefAutomaticTurnEndCollectsOnlyWhenTheContextRegionChanged(t *testing.T) {
	t.Run("unchanged region keeps the runtime", func(t *testing.T) {
		f := newCollectableChiefFixture(t)

		f.endAutomaticTurn("heartbeat check")

		if !f.registered(f.runtime) {
			t.Fatal("the runtime was collected without a context change")
		}
		if got := f.runtime.session.closeCount(); got != 0 {
			t.Fatalf("close calls = %d, want 0", got)
		}
	})

	t.Run("changed region collects the runtime", func(t *testing.T) {
		f := newCollectableChiefFixture(t)
		f.writeMemory("the deploy target is staging")
		f.syncMemoryFromOutside()

		f.endAutomaticTurn("dream consolidation")

		f.assertCollected(f.runtime)
	})
}

// A collection vetoed at the end of a turn leaves the context change pending for the next turn.
func TestChiefContextChangeSurvivesAVetoedCollection(t *testing.T) {
	f := newCollectableChiefFixture(t)
	f.writeMemory("the deploy target is staging")
	f.syncMemoryFromOutside()
	f.runtime.session.setSubagents(sdk.SubagentDescriptor{ID: "sub-1", ParentAgentID: f.rec.ID, Status: "running"})

	f.endAutomaticTurn("dream consolidation")
	if !f.registered(f.runtime) {
		t.Fatal("collected a session with a running provider subagent")
	}

	f.runtime.session.setSubagents()
	f.endAutomaticTurn("heartbeat check")
	f.assertCollected(f.runtime)
}
