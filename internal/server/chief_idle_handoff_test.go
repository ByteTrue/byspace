package server

import (
	"context"
	"encoding/json"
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
	"github.com/ByteTrue/byspace/internal/store"
)

type idleHandoffChiefSession struct {
	*idleChiefSession
	mu      sync.Mutex
	seeded  []string
	seedErr error
	caps    sdk.HandoffCapabilities
}

func (s *idleHandoffChiefSession) HandoffCapabilities() sdk.HandoffCapabilities {
	return s.caps
}

func (s *idleHandoffChiefSession) SeedHandoffContext(_ context.Context, text string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seedErr != nil {
		return s.seedErr
	}
	s.seeded = append(s.seeded, text)
	return nil
}

func (s *idleHandoffChiefSession) seededContext() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seeded...)
}

func newIdleHandoffFixture(t *testing.T) (*idleChiefFixture, *idleHandoffChiefSession) {
	t.Helper()
	f := newIdleChiefFixture(t)
	session := &idleHandoffChiefSession{idleChiefSession: f.session, caps: sdk.HandoffCapabilities{SeedContext: true}}
	f.srv.mu.Lock()
	f.srv.agents[f.rec.ID].session = session
	f.srv.mu.Unlock()
	oldFile := filepath.Join(t.TempDir(), "old-session.jsonl")
	if err := os.WriteFile(oldFile, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	updated := f.rec
	updated.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: "old-session", NativeHandle: oldFile}
	if err := f.srv.store.UpsertAgent(updated); err != nil {
		t.Fatal(err)
	}
	f.srv.mu.Lock()
	mp := f.srv.agents[updated.ID]
	f.srv.mu.Unlock()
	if mp != nil {
		mp.replaceRecord(updated)
	}
	f.rec = updated
	return f, session
}

func (f *idleChiefFixture) contextPath() string {
	return filepath.Join(f.bridge.workspaceDir(), "memory", "handoffs", f.rec.ID+".md")
}

func (f *idleChiefFixture) handoffLog() []chiefIdleHandoffLogEntry {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.bridge.workspaceDir(), "memory", "handoffs.jsonl"))
	if err != nil {
		f.t.Fatal(err)
	}
	var out []chiefIdleHandoffLogEntry
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var entry chiefIdleHandoffLogEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, entry)
	}
	return out
}

func TestIdleSweepRotatesAndStoresProviderNeutralHandoff(t *testing.T) {
	f, session := newIdleHandoffFixture(t)
	oldFile := stringifyHandle(f.rec.Persistence.NativeHandle)

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	if entries := f.journal(); len(entries) != 1 || entries[0].Content != idleChiefCheckpoint {
		t.Fatalf("journal = %#v", entries)
	}
	raw, err := os.ReadFile(f.contextPath())
	if err != nil {
		t.Fatalf("handoff context missing: %v", err)
	}
	prompt := string(raw)
	for _, want := range []string{"fresh provider session", idleChiefCheckpoint, "we decided to use Postgres", "noted: Postgres it is"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("handoff context missing %q:\n%s", want, prompt)
		}
	}
	stored, _ := f.srv.store.GetAgent(f.rec.ID)
	if stored == nil || stored.Persistence != nil || stored.RuntimeInfo != nil || stored.LastStatus != "closed" {
		t.Fatalf("stored record after idle handoff = %+v", stored)
	}
	f.srv.mu.Lock()
	_, stillLoaded := f.srv.agents[f.rec.ID]
	f.srv.mu.Unlock()
	if stillLoaded {
		t.Fatal("old runtime stayed loaded after idle handoff")
	}
	if got := session.recordedCompactions(); len(got) != 0 {
		t.Fatalf("idle handoff compacted the provider: %v", got)
	}
	logs := f.handoffLog()
	if len(logs) != 1 || logs[0].Trigger != "idle" || logs[0].PreviousProvider != "pi" || logs[0].PreviousSessionID == "" || logs[0].PreviousSessionFile != oldFile || logs[0].HandoffFile != f.contextPath() {
		t.Fatalf("handoff log = %+v", logs)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("old provider session was removed: %v", err)
	}
}

func TestIdleHandoffSeedsFreshRuntimeAfterProviderSwitch(t *testing.T) {
	f, _ := newIdleHandoffFixture(t)
	f.sweep()
	f.sweepAfter(15 * time.Minute)

	stored, err := f.srv.store.GetAgent(f.rec.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	f.srv.switchAgentHarness(stored, "opencode")
	switched, _ := f.srv.store.GetAgent(f.rec.ID)
	if switched == nil || switched.Provider != "opencode" || switched.Persistence != nil {
		t.Fatalf("switched record = %+v", switched)
	}
	seeded := &idleHandoffChiefSession{idleChiefSession: newIdleChiefSession(switched.Cwd), caps: sdk.HandoffCapabilities{SeedContext: true}}
	var launch providers.LaunchConfig
	f.srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launch = cfg
		return seeded, nil
	}
	loaded, err := f.srv.ensureAgentLoaded(f.rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded == nil || launch.SessionHandle != "" {
		t.Fatalf("fresh runtime launch = %+v", launch)
	}
	contexts := seeded.seededContext()
	if len(contexts) != 1 || !strings.Contains(contexts[0], idleChiefCheckpoint) {
		t.Fatalf("seeded contexts = %+v", contexts)
	}
}

func TestIdleHandoffKeepsPersistenceForProviderWithoutCapability(t *testing.T) {
	f := newIdleChiefFixture(t)
	updated := f.rec
	updated.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: "old-session", NativeHandle: filepath.Join(t.TempDir(), "old.jsonl")}
	if err := f.srv.store.UpsertAgent(updated); err != nil {
		t.Fatal(err)
	}
	f.srv.mu.Lock()
	mp := f.srv.agents[updated.ID]
	f.srv.mu.Unlock()
	if mp != nil {
		mp.replaceRecord(updated)
	}
	f.rec = updated

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	if entries := f.journal(); len(entries) != 1 {
		t.Fatalf("journal = %#v", entries)
	}
	stored, _ := f.srv.store.GetAgent(f.rec.ID)
	if stored == nil || stored.Persistence == nil || stored.Persistence.SessionID != "old-session" {
		t.Fatalf("unsupported provider lost its persistence: %+v", stored)
	}
	if _, err := os.Stat(f.contextPath()); !os.IsNotExist(err) {
		t.Fatalf("unsupported provider wrote handoff context: %v", err)
	}
}

func TestIdleHandoffLogFailureKeepsStoredHandleAndRemovesContext(t *testing.T) {
	f, _ := newIdleHandoffFixture(t)
	logPath := filepath.Join(f.bridge.workspaceDir(), "memory", "handoffs.jsonl")
	if err := os.MkdirAll(logPath, 0o755); err != nil {
		t.Fatal(err)
	}

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	stored, _ := f.srv.store.GetAgent(f.rec.ID)
	if stored == nil || stored.Persistence == nil || stored.Persistence.SessionID != "old-session" || stored.LastStatus != "closed" {
		t.Fatalf("stored record after log failure = %+v", stored)
	}
	if _, err := os.Stat(f.contextPath()); !os.IsNotExist(err) {
		t.Fatalf("failed handoff left context behind: %v", err)
	}
}

func TestIdleHandoffIsNotTriggeredByNativeCompaction(t *testing.T) {
	f, _ := newIdleHandoffFixture(t)
	archivePrompts := make(chan string, 1)
	f.bridge.archiveRunner = func(prompt string) (string, error) {
		archivePrompts <- prompt
		return idleChiefCheckpoint, nil
	}
	f.bridge.OnAgentStreamItem(f.rec, sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: "auto", CompactionReason: "threshold"})
	f.bridge.OnAgentTurnCompleted(f.rec, "done")
	select {
	case <-archivePrompts:
	case <-time.After(5 * time.Second):
		t.Fatal("existing compaction archive path did not run")
	}
	waitForJournalEntries(t, f.bridge.workspaceDir(), 1)
	waitForCondition(t, 5*time.Second, func() bool {
		raw, err := os.ReadFile(filepath.Join(f.bridge.workspaceDir(), "memory", ".archive_position.json"))
		if err != nil {
			return false
		}
		var payload struct {
			Committed map[string]int             `json:"committed"`
			Pending   map[string]json.RawMessage `json:"pending"`
		}
		return json.Unmarshal(raw, &payload) == nil && len(payload.Committed) > 0 && len(payload.Pending) == 0
	}, "compaction archive position committed")
	if _, err := os.Stat(f.contextPath()); !os.IsNotExist(err) {
		t.Fatalf("native compaction triggered handoff context: %v", err)
	}
	stored, _ := f.srv.store.GetAgent(f.rec.ID)
	if stored == nil || stored.Persistence == nil || stored.Persistence.SessionID != "old-session" {
		t.Fatalf("native compaction changed persistence: %+v", stored)
	}
}

func TestIdleHandoffSeedFailureIsRetainedForNextLoad(t *testing.T) {
	f, _ := newIdleHandoffFixture(t)
	f.sweep()
	f.sweepAfter(15 * time.Minute)
	seeded := &idleHandoffChiefSession{
		idleChiefSession: newIdleChiefSession(f.rec.Cwd),
		caps:             sdk.HandoffCapabilities{SeedContext: true},
		seedErr:          errors.New("seed rejected"),
	}
	f.srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return seeded, nil }
	if _, err := f.srv.ensureAgentLoaded(f.rec.ID); err == nil || !strings.Contains(err.Error(), "seed Chief handoff context") {
		t.Fatalf("seed failure error = %v", err)
	}
	if _, err := os.Stat(f.contextPath()); err != nil {
		t.Fatalf("seed failure removed handoff context: %v", err)
	}
}

func TestChiefProviderSwitchClearsPersistenceForFreshRuntime(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	main.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: "old-session", NativeHandle: "old-session"}
	main.RuntimeInfo = &store.AgentRuntimeInfo{Provider: "pi"}
	if err := srv.store.UpsertAgent(*main); err != nil {
		t.Fatal(err)
	}
	srv.chief.syncMainAgentConfig(*main, chief.Config{Provider: "opencode"})
	stored, err := srv.store.GetAgent(main.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.Provider != "opencode" || stored.Persistence != nil || stored.RuntimeInfo != nil {
		t.Fatalf("provider switch record = %+v", stored)
	}
}
