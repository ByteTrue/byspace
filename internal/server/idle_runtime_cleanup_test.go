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
	"github.com/ByteTrue/byspace/internal/server/idlecleanup"
	"github.com/ByteTrue/byspace/internal/store"
)

// idleStubSession is a provider runtime double. It answers every ManagedSession call the daemon
// makes while collecting, and lets a test decide what the safety probe and the close do.
type idleStubSession struct {
	mu         sync.Mutex
	status     string
	turnID     string
	perms      []map[string]any
	subagents  []sdk.SubagentDescriptor
	probe      func(context.Context) (bool, error)
	probeCalls int
	closeErr   error
	closeCalls int
	closeHook  func()
	promptHook func()
	seeded     []sdk.TimelineEntry
	timeline   []sdk.TimelineEntry
	subs       []func(map[string]any)
	prompts    []string
	appended   []sdk.TimelineItem
}

func (s *idleStubSession) setTurn(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnID = id
}

func (s *idleStubSession) appendedItems() []sdk.TimelineItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.TimelineItem(nil), s.appended...)
}

func (s *idleStubSession) seededEntries() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.TimelineEntry(nil), s.seeded...)
}

func (s *idleStubSession) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == "" {
		return "idle"
	}
	return s.status
}

func (s *idleStubSession) Timeline() []sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.TimelineEntry(nil), s.timeline...)
}

func (s *idleStubSession) SeedTimeline(entries []sdk.TimelineEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seeded = append(s.seeded, entries...)
	s.timeline = append(s.timeline, entries...)
}

func (s *idleStubSession) StreamSeq() int { return 0 }

func (s *idleStubSession) Usage(context.Context) *sdk.AgentUsage { return nil }

func (s *idleStubSession) TurnToken() string { return "" }

func (s *idleStubSession) LastError() string { return "" }

func (s *idleStubSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.turnID, ""
}

func (s *idleStubSession) LastAssistantText() string { return "" }

func (s *idleStubSession) SetNextOptimisticMessageID(string) {}

func (s *idleStubSession) Prompt(_ context.Context, message string, _ []sdk.ImageContent) error {
	s.mu.Lock()
	s.prompts = append(s.prompts, message)
	hook := s.promptHook
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return nil
}

func (s *idleStubSession) promptedTexts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.prompts...)
}

func (s *idleStubSession) Steer(_ context.Context, message string, _ []sdk.ImageContent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prompts = append(s.prompts, message)
	return nil
}

func (s *idleStubSession) Abort(context.Context) error { return nil }

func (s *idleStubSession) WaitForFinish(context.Context) error { return nil }

func (s *idleStubSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{}, nil
}

func (s *idleStubSession) SetModel(context.Context, string, string) (*sdk.Model, error) {
	return nil, nil
}

func (s *idleStubSession) SetThinkingLevel(context.Context, string) error { return nil }

func (s *idleStubSession) GetCommands(context.Context) ([]sdk.SlashCommand, error) {
	return nil, nil
}

func (s *idleStubSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.perms...)
}

func (s *idleStubSession) RespondToPermission(string, map[string]any) error { return nil }

func (s *idleStubSession) ListSubagents(string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.SubagentDescriptor(nil), s.subagents...)
}

func (s *idleStubSession) GetSubagent(_ string, subagentID string) (sdk.SubagentDescriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range s.subagents {
		if sub.ID == subagentID {
			return sub, true
		}
	}
	return sdk.SubagentDescriptor{}, false
}

func (s *idleStubSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs = append(s.subs, fn)
	return func() {}
}

func (s *idleStubSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appended = append(s.appended, item)
	return sdk.TimelineEntry{}
}

func (s *idleStubSession) Close() error {
	s.mu.Lock()
	s.closeCalls++
	hook := s.closeHook
	err := s.closeErr
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return err
}

func (s *idleStubSession) closeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeCalls
}

func (s *idleStubSession) probeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.probeCalls
}

func (s *idleStubSession) emit(event map[string]any) {
	s.mu.Lock()
	subs := append([]func(map[string]any){}, s.subs...)
	s.mu.Unlock()
	for _, fn := range subs {
		fn(event)
	}
}

// idleStubPiSession is the Pi-flavoured runtime: it is the only kind that answers the safety probe.
type idleStubPiSession struct {
	*idleStubSession
}

func newIdleStubPiSession() *idleStubPiSession {
	return &idleStubPiSession{idleStubSession: &idleStubSession{}}
}

type idleProviderProbeSession struct {
	*idleStubSession
	probeFn func(context.Context) (bool, error)
}

func (s *idleProviderProbeSession) CanStopRuntime(ctx context.Context) (bool, error) {
	s.mu.Lock()
	s.probeCalls++
	s.mu.Unlock()
	return s.probeFn(ctx)
}

func (s *idleStubPiSession) CanStopRuntime(ctx context.Context) (bool, error) {
	s.mu.Lock()
	s.probeCalls++
	probe := s.probe
	s.mu.Unlock()
	if probe == nil {
		return true, nil
	}
	return probe(ctx)
}

type idleTestClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *idleTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *idleTestClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// newIdleCleanupTestServer drives the daemon sweep with an injected clock so a test can cross the
// idle period without waiting an hour. The probe timeout never fires unless a test replaces After.
func newIdleCleanupTestServer(t *testing.T) (*Server, *idleTestClock) {
	t.Helper()
	srv := newStubFactoryTestServer(t, "pi", "")
	clock := &idleTestClock{now: time.Now().UTC()}
	srv.idleCleanup = idlecleanup.New(idlecleanup.Options{
		Enabled:  srv.idleRuntimeCleanupEnabled,
		Runtimes: srv.idleRuntimeCandidates,
		Now:      clock.Now,
		After:    func(time.Duration) <-chan time.Time { return make(chan time.Time) },
	})
	return srv, clock
}

func idleTestWorkspace(t *testing.T, srv *Server, cwd string) store.WorkspaceRecord {
	t.Helper()
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	ws := store.WorkspaceRecord{
		WorkspaceID: "ws_idle",
		ProjectID:   "prj_idle",
		Cwd:         cwd,
		Kind:        "directory",
		DisplayName: "idle",
		CreatedAt:   stamp,
		UpdatedAt:   stamp,
	}
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	return ws
}

func idleTestAgentRecord(ws store.WorkspaceRecord, id, provider string, lastActivity time.Time) store.AgentRecord {
	stamp := lastActivity.UTC().Format(time.RFC3339Nano)
	return store.AgentRecord{
		ID:             id,
		Provider:       provider,
		Cwd:            ws.Cwd,
		WorkspaceID:    ws.WorkspaceID,
		CreatedAt:      stamp,
		UpdatedAt:      stamp,
		LastActivityAt: stamp,
		LastStatus:     "idle",
		Labels:         map[string]string{},
	}
}

func idleTestRegister(t *testing.T, srv *Server, rec store.AgentRecord, sess providers.ManagedSession) *managedAgent {
	t.Helper()
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp := &managedAgent{record: rec, session: sess}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.mu.Unlock()
	return mp
}

func idleTestWriteSessionFile(t *testing.T, cwd string) string {
	t.Helper()
	path := filepath.Join(cwd, "pi-session.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func idleTestPersistence(path string) *store.AgentPersistenceHandle {
	return &store.AgentPersistenceHandle{Provider: "pi", SessionID: path, NativeHandle: path}
}

func idleTestSink(t *testing.T, srv *Server) *recordingSink {
	t.Helper()
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	srv.markDirectorySubscribed(sink, true, true)
	return sink
}

func idleTestAgentStatus(t *testing.T, srv *Server, agentID string) (string, bool) {
	t.Helper()
	srv.mu.Lock()
	defer srv.mu.Unlock()
	mp, ok := srv.agents[agentID]
	if !ok {
		return "", false
	}
	return mp.recordSnapshot().LastStatus, true
}

func idleTestFrameTypes(sink *recordingSink) []string {
	sink.mu.Lock()
	defer sink.mu.Unlock()
	types := make([]string, 0, len(sink.texts))
	for _, raw := range sink.texts {
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type string `json:"type"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(raw), &envelope) != nil || envelope.Type != "session" {
			continue
		}
		types = append(types, envelope.Message.Type)
	}
	return types
}

// An hour-old Pi runtime with nothing pending is collected: closed, no error, attention untouched,
// and the clients learn about it through the agent update and the workspace status change.
func TestIdleSweepCollectsAnIdlePiRuntime(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	sink := idleTestSink(t, srv)
	cwd := t.TempDir()
	ws := idleTestWorkspace(t, srv, cwd)
	rec := idleTestAgentRecord(ws, "agent_idle", "pi", clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, cwd))
	sess := newIdleStubPiSession()
	mp := idleTestRegister(t, srv, rec, sess)

	srv.idleCleanup.Sweep()

	if _, registered := idleTestAgentStatus(t, srv, rec.ID); registered {
		t.Fatal("runtime is still registered after the sweep")
	}
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls = %d, want 1", got)
	}
	if !mp.closing.Load() {
		t.Fatal("the close was not marked deliberate")
	}
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != "closed" {
		t.Fatalf("stored status = %q, want closed", stored.LastStatus)
	}
	if stored.LastError != nil {
		t.Fatalf("stored error = %v, want none", *stored.LastError)
	}
	if stored.RequiresAttention || stored.AttentionReason != nil {
		t.Fatalf("attention = %v/%v, want untouched", stored.RequiresAttention, stored.AttentionReason)
	}

	agentUpdate := lastSessionPayload[map[string]any](t, sink, "agent_update")
	agent, _ := agentUpdate["agent"].(map[string]any)
	if agent["id"] != rec.ID || agent["status"] != "closed" {
		t.Fatalf("agent update = %+v, want the closed agent", agentUpdate)
	}
	wsUpdate := lastSessionPayload[map[string]any](t, sink, "workspace_update")
	workspace, _ := wsUpdate["workspace"].(map[string]any)
	if wsUpdate["kind"] != "upsert" || workspace["id"] != ws.WorkspaceID {
		t.Fatalf("workspace update = %+v, want an upsert of %s", wsUpdate, ws.WorkspaceID)
	}
}

// idleFixture is a workspace plus a clock, enough to register idle runtimes for one sweep.
type idleFixture struct {
	srv   *Server
	clock *idleTestClock
	ws    store.WorkspaceRecord
	cwd   string
}

func newIdleFixture(t *testing.T) idleFixture {
	t.Helper()
	srv, clock := newIdleCleanupTestServer(t)
	cwd := t.TempDir()
	return idleFixture{srv: srv, clock: clock, ws: idleTestWorkspace(t, srv, cwd), cwd: cwd}
}

// piRuntime registers a Pi runtime whose last activity is age before the clock.
func (f idleFixture) piRuntime(t *testing.T, id string, age time.Duration) (*managedAgent, *idleStubPiSession) {
	t.Helper()
	rec := idleTestAgentRecord(f.ws, id, "pi", f.clock.Now().Add(-age))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, f.cwd))
	sess := newIdleStubPiSession()
	return idleTestRegister(t, f.srv, rec, sess), sess
}

func idleTestAssertRegistered(t *testing.T, srv *Server, agentID string, registered bool) {
	t.Helper()
	if _, ok := idleTestAgentStatus(t, srv, agentID); ok != registered {
		if registered {
			t.Fatalf("runtime %s was collected", agentID)
		}
		t.Fatalf("runtime %s is still registered", agentID)
	}
}

// A runtime with an active turn is never collected, and the veto restarts the whole idle period:
// only two sweeps an hour apart after the turn ends can collect it.
func TestIdleSweepKeepsAVetoedRuntimeAndRestartsTheIdlePeriod(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_busy", 2*time.Hour)
	sess.setTurn("turn_1")

	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}

	sess.setTurn("")
	f.clock.Advance(59 * time.Minute)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)

	f.clock.Advance(59 * time.Minute)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)

	f.clock.Advance(2 * time.Minute)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, false)
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls = %d, want 1", got)
	}
}

// A probe that errors keeps the runtime.
func TestIdleSweepKeepsARuntimeWhenTheSafetyProbeFails(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_probe_error", 2*time.Hour)
	sess.probe = func(context.Context) (bool, error) { return false, errors.New("probe refused") }

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
	if got := sess.probeCount(); got != 1 {
		t.Fatalf("probe calls = %d, want 1", got)
	}
}

// A probe that never answers inside the ten-second deadline keeps the runtime.
func TestIdleSweepKeepsARuntimeWhenTheSafetyProbeTimesOut(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_probe_timeout", 2*time.Hour)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	sess.probe = func(ctx context.Context) (bool, error) {
		select {
		case <-release:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	f.srv.idleCleanup = idlecleanup.New(idlecleanup.Options{
		Enabled:  f.srv.idleRuntimeCleanupEnabled,
		Runtimes: f.srv.idleRuntimeCandidates,
		Now:      f.clock.Now,
		// The deadline is ten seconds of wall clock; firing the injected timer at once stands in for it.
		After: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			ch <- f.clock.Now()
			return ch
		},
	})

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
}

// A close that fails keeps the runtime registered and usable, and leaves the record alone.
func TestIdleSweepKeepsARuntimeWhenTheCloseFails(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_close_fails", 2*time.Hour)
	sess.closeErr = errors.New("provider refused to close")

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls = %d, want 1", got)
	}
	if mp.closing.Load() {
		t.Fatal("a failed close left the runtime marked as deliberately closed")
	}
	stored, err := f.srv.store.GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != "idle" || stored.LastError != nil {
		t.Fatalf("stored record = %q/%v, want idle with no error", stored.LastStatus, stored.LastError)
	}
}

// Only built-in providers with native safety probes can be collected, even if another session type
// happens to expose the same method.
func TestIdleSweepNeverCollectsARuntimeOnAnotherProvider(t *testing.T) {
	f := newIdleFixture(t)
	rec := idleTestAgentRecord(f.ws, "agent_acp", "acp", f.clock.Now().Add(-2*time.Hour))
	path := idleTestWriteSessionFile(t, f.cwd)
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "acp", SessionID: path, NativeHandle: path}
	sess := newIdleStubPiSession()
	mp := idleTestRegister(t, f.srv, rec, sess)

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
	if got := sess.probeCount(); got != 0 {
		t.Fatalf("probe calls = %d, want 0 for a non-Pi runtime", got)
	}
}

// A Pi runtime that cannot answer the safety probe is never collected either.
func TestIdleSweepNeverCollectsAPiRuntimeWithoutASafetyProbe(t *testing.T) {
	f := newIdleFixture(t)
	rec := idleTestAgentRecord(f.ws, "agent_no_probe", "pi", f.clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, f.cwd))
	sess := &idleStubSession{}
	mp := idleTestRegister(t, f.srv, rec, sess)

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
}

// A parent is not collected while a descendant is ineligible, and the whole family waits out the
// idle period together once the descendant goes quiet.
func TestIdleSweepCollectsAParentOnlyTogetherWithItsDescendants(t *testing.T) {
	f := newIdleFixture(t)
	parent, parentSess := f.piRuntime(t, "agent_parent", 2*time.Hour)
	child, childSess := f.piRuntime(t, "agent_child", 2*time.Hour)
	childRec := child.mutateRecord(func(rec *store.AgentRecord) {
		rec.Labels = map[string]string{ParentAgentIDLabel: parent.recordSnapshot().ID}
	})
	if err := f.srv.store.UpsertAgent(childRec); err != nil {
		t.Fatal(err)
	}
	childSess.setTurn("turn_child")

	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, parent.recordSnapshot().ID, true)
	idleTestAssertRegistered(t, f.srv, child.recordSnapshot().ID, true)

	childSess.setTurn("")
	f.clock.Advance(time.Hour)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, parent.recordSnapshot().ID, true)
	idleTestAssertRegistered(t, f.srv, child.recordSnapshot().ID, true)

	f.clock.Advance(time.Hour)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, parent.recordSnapshot().ID, false)
	idleTestAssertRegistered(t, f.srv, child.recordSnapshot().ID, false)
	if got := parentSess.closeCount(); got != 1 {
		t.Fatalf("parent close calls = %d, want 1", got)
	}
	if got := childSess.closeCount(); got != 1 {
		t.Fatalf("child close calls = %d, want 1", got)
	}
}

// A load in flight re-registers the agent, so the runtime must stay.
func TestIdleSweepKeepsARuntimeWhileALoadIsInFlight(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_loading", 2*time.Hour)
	f.srv.mu.Lock()
	f.srv.agentLoads[mp.recordSnapshot().ID] = &agentLoad{done: make(chan struct{})}
	f.srv.mu.Unlock()

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
}

// A lifecycle mutation is replacing the runtime, so the collector must not close it underneath.
func TestIdleSweepKeepsARuntimeWhileALifecycleMutationIsInFlight(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_mutating", 2*time.Hour)
	f.srv.mu.Lock()
	f.srv.lifecycleMutations[mp.recordSnapshot().ID] = 1
	f.srv.mu.Unlock()

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
}

// The next prompt resumes the same durable session with its history intact.
func TestNextPromptResumesTheDurableSessionWithItsHistory(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	path := filepath.Join(f.cwd, "pi-session.jsonl")
	rows := []string{
		`{"type":"message","id":"m1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":[{"type":"text","text":"remember the launch code"}]}}`,
		`{"type":"message","id":"m2","timestamp":"2026-01-01T00:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"the launch code is 4411"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := idleTestAgentRecord(f.ws, "agent_resume", "pi", f.clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(path)
	mp := idleTestRegister(t, srv, rec, newIdleStubPiSession())

	srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, srv, rec.ID, false)

	resumed := newIdleStubPiSession()
	var handle string
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		handle = cfg.SessionHandle
		return resumed, nil
	}

	next, err := srv.admitPrompt(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	srv.releasePromptAdmission(next)
	if next == mp {
		t.Fatal("the prompt reused the collected runtime")
	}
	if handle != path {
		t.Fatalf("session handle = %q, want the durable session %q", handle, path)
	}
	seeded := resumed.seededEntries()
	if len(seeded) != 2 {
		t.Fatalf("seeded %d timeline entries, want 2: %+v", len(seeded), seeded)
	}
	if seeded[0].Item.Type != "user_message" || seeded[0].Item.Text != "remember the launch code" {
		t.Fatalf("first entry = %+v, want the user message", seeded[0].Item)
	}
	if seeded[1].Item.Type != "assistant_message" || seeded[1].Item.Text != "the launch code is 4411" {
		t.Fatalf("second entry = %+v, want the assistant answer", seeded[1].Item)
	}
}

// The provider reports process_exit after a collected runtime is closed. That exit is the daemon's
// own doing, so the closed agent must not turn red.
func TestIdleCollectionKeepsTheClosedAgentNotRedWhenTheProviderReportsExit(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	rec := idleTestAgentRecord(f.ws, "agent_exit", "pi", f.clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, f.cwd))
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	sess := newIdleStubPiSession()
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) { return sess, nil }
	if _, err := srv.ensureAgentLoaded(rec.ID); err != nil {
		t.Fatal(err)
	}

	srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, srv, rec.ID, false)

	sess.emit(map[string]any{"type": "process_exit", "error": "signal: killed"})

	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != "closed" || stored.LastError != nil {
		t.Fatalf("stored record = %q/%v, want closed with no error", stored.LastStatus, stored.LastError)
	}
	if stored.RequiresAttention || stored.AttentionReason != nil {
		t.Fatalf("attention = %v/%v, want untouched", stored.RequiresAttention, stored.AttentionReason)
	}
	if items := sess.appendedItems(); len(items) != 0 {
		t.Fatalf("the deliberate close appended timeline rows: %+v", items)
	}
}

// The daemon setting is on by default, and switching it off or on takes effect without a restart.
func TestIdleRuntimeCleanupSettingIsOnByDefaultAndTakesEffectWithoutRestart(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	mp, _ := f.piRuntime(t, "agent_setting", 2*time.Hour)

	if !srv.idleRuntimeCleanupEnabled() {
		t.Fatal("idle runtime cleanup is off by default")
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": false}); err != nil {
		t.Fatal(err)
	}
	srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, srv, mp.recordSnapshot().ID, true)

	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": true}); err != nil {
		t.Fatal(err)
	}
	srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, srv, mp.recordSnapshot().ID, false)
}

// Switching collection off or on is applied live: the settings page must not tell the user to
// restart the daemon for a setting the next sweep reads.
func TestIdleRuntimeCleanupChangeIsReloadable(t *testing.T) {
	report := configReloadReport(nil, nil, []string{"agents.idleRuntimeCleanup"})
	if applied := report["appliedPaths"].([]string); len(applied) != 1 {
		t.Fatalf("applied = %v, want agents.idleRuntimeCleanup", applied)
	}
}

// The reload diff has to see the setting where it is stored: nested under agents.
func TestIdleRuntimeCleanupChangeShowsUpInTheConfigSnapshot(t *testing.T) {
	srv, _ := newIdleCleanupTestServer(t)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": false}); err != nil {
		t.Fatal(err)
	}
	agents, _ := srv.daemonConfigSnapshot()["agents"].(map[string]any)
	if agents["idleRuntimeCleanup"] != false {
		t.Fatalf("snapshot agents = %#v, want idleRuntimeCleanup false", agents)
	}
}

// The settings card reads the flat wire view and writes a flat patch: the key the client sends has
// to survive daemon validation and come back on the config the daemon answers with.
func TestIdleRuntimeCleanupRoundTripsThroughTheWireConfigPath(t *testing.T) {
	srv, _ := newIdleCleanupTestServer(t)

	view, err := srv.loadDaemonConfigView()
	if err != nil {
		t.Fatal(err)
	}
	if got := view["idleRuntimeCleanup"]; got != true {
		t.Fatalf("wire config idleRuntimeCleanup = %#v, want true by default", got)
	}
	if err := store.ValidateEffectiveDaemonConfig(srv.store.LoadDaemonConfig(), map[string]any{"idleRuntimeCleanup": false}, nil); err != nil {
		t.Fatalf("daemon rejected the flat patch the settings card sends: %v", err)
	}
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"idleRuntimeCleanup": false}); err != nil {
		t.Fatal(err)
	}
	view, err = srv.loadDaemonConfigView()
	if err != nil {
		t.Fatal(err)
	}
	if got := view["idleRuntimeCleanup"]; got != false {
		t.Fatalf("wire config idleRuntimeCleanup = %#v, want false after saving the patch", got)
	}
	if err := store.ValidateEffectiveDaemonConfig(srv.store.LoadDaemonConfig(), map[string]any{"idleRuntimeCleanup": "yes"}, nil); err == nil {
		t.Fatal("daemon accepted a non-boolean idleRuntimeCleanup patch")
	}
}

// A prompt the daemon has admitted but not yet handed to the provider makes the candidate ineligible.
func TestIdleSweepKeepsARuntimeWithAnAdmittedPrompt(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_admitted", 2*time.Hour)

	f.srv.holdPromptAdmission(mp)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}

	f.srv.releasePromptAdmission(mp)
	f.srv.idleCleanup.Sweep()
	f.clock.Advance(time.Hour)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, false)
}

// A prompt that arrives while the runtime is being collected waits for the release and resumes the
// durable session exactly once.
func TestPromptDuringCollectionWaitsForReleaseAndResumesOnce(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	resumed := newIdleStubPiSession()
	var launchMu sync.Mutex
	launches := 0
	var handles []string
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launchMu.Lock()
		launches++
		handles = append(handles, cfg.SessionHandle)
		launchMu.Unlock()
		return resumed, nil
	}

	mp, sess := f.piRuntime(t, "agent_collecting", 2*time.Hour)
	closeGate := make(chan struct{})
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	type admitted struct {
		mp  *managedAgent
		err error
	}
	results := make(chan admitted, 1)
	go func() {
		next, err := srv.admitPrompt(mp.recordSnapshot().ID)
		results <- admitted{mp: next, err: err}
	}()
	select {
	case got := <-results:
		t.Fatalf("the prompt was admitted during collection: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}

	close(closeGate)
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}

	var got admitted
	select {
	case got = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("the prompt never resumed after the collection released the runtime")
	}
	if got.err != nil {
		t.Fatalf("admit failed: %v", got.err)
	}
	if got.mp == mp {
		t.Fatal("the prompt reused the collected runtime")
	}
	if got.mp.session != providers.ManagedSession(resumed) {
		t.Fatal("the prompt did not resume with a freshly launched runtime")
	}
	launchMu.Lock()
	defer launchMu.Unlock()
	if launches != 1 {
		t.Fatalf("launches = %d, want exactly 1", launches)
	}
	idleTestAssertRegistered(t, srv, mp.recordSnapshot().ID, true)
}

// Usage sampling still running means the daemon is watching the runtime, so it is not idle.
func TestIdleSweepKeepsARuntimeWhileUsageSamplingRuns(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_sampling", 2*time.Hour)
	mp.startUsagePolling(f.srv, sess)
	defer mp.stopUsagePolling()

	f.srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
}

// A lifecycle mutation — an archive, a delete or a restart — replaces the runtime, so a sweep that
// starts while one is in flight leaves it alone. The veto restarts the full idle period.
func TestIdleSweepKeepsARuntimeWhileALifecycleMutationRuns(t *testing.T) {
	f := newIdleFixture(t)
	mp, sess := f.piRuntime(t, "agent_mutating", 2*time.Hour)

	release := f.srv.beginLifecycleMutation(mp.recordSnapshot().ID)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}

	release()
	release() // a release that runs twice must not drive the count below zero
	f.srv.idleCleanup.Sweep()
	f.clock.Advance(time.Hour)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, false)
}

// A lifecycle mutation that arrives while a runtime is being collected waits for the release, and
// then finds the runtime gone instead of closing it a second time.
func TestLifecycleMutationWaitsForAnInFlightCollection(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	mp, sess := f.piRuntime(t, "agent_mutating_during", 2*time.Hour)
	closeGate := make(chan struct{})
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	started := make(chan func(), 1)
	go func() { started <- srv.beginLifecycleMutation(mp.recordSnapshot().ID) }()
	select {
	case <-started:
		t.Fatal("the mutation started while the runtime was being collected")
	case <-time.After(100 * time.Millisecond):
	}

	close(closeGate)
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}
	var release func()
	select {
	case release = <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the mutation never started after the collection released the runtime")
	}
	idleTestAssertRegistered(t, srv, mp.recordSnapshot().ID, false)
	release()
	srv.mu.Lock()
	inFlight := srv.lifecycleMutations[mp.recordSnapshot().ID]
	srv.mu.Unlock()
	if inFlight != 0 {
		t.Fatalf("lifecycle mutations in flight = %d, want 0", inFlight)
	}
}

// Restarting an agent whose runtime was collected resumes it: the collected session is not closed a
// second time, and the conversation the user still sees is seeded into the new runtime.
func TestRestartAfterACollectionResumesInsteadOfClosingTwice(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	resumed := newIdleStubPiSession()
	var launchMu sync.Mutex
	launches := 0
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		launchMu.Lock()
		launches++
		launchMu.Unlock()
		return resumed, nil
	}

	mp, sess := f.piRuntime(t, "agent_restart", 2*time.Hour)
	sess.mu.Lock()
	sess.timeline = []sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "user_message", Text: "keep me"}}}
	sess.mu.Unlock()
	closeGate := make(chan struct{})
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	type restarted struct {
		mp  *managedAgent
		err error
	}
	results := make(chan restarted, 1)
	go func() {
		next, err := srv.restartAgentSession(context.Background(), mp)
		results <- restarted{mp: next, err: err}
	}()
	select {
	case got := <-results:
		t.Fatalf("the restart ran during the collection: %+v", got)
	case <-time.After(100 * time.Millisecond):
	}

	close(closeGate)
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}
	var got restarted
	select {
	case got = <-results:
	case <-time.After(2 * time.Second):
		t.Fatal("the restart never finished")
	}
	if got.err != nil {
		t.Fatalf("restart failed: %v", got.err)
	}
	if got.mp == nil || got.mp.session != providers.ManagedSession(resumed) {
		t.Fatal("the restart did not resume the agent with a fresh runtime")
	}
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls on the collected runtime = %d, want 1", got)
	}
	launchMu.Lock()
	defer launchMu.Unlock()
	if launches != 1 {
		t.Fatalf("launches = %d, want exactly 1", launches)
	}
	seeded := resumed.seededEntries()
	if len(seeded) != 1 || seeded[0].Item.Text != "keep me" {
		t.Fatalf("seeded entries = %+v, want the conversation the user still sees", seeded)
	}
	idleTestAssertRegistered(t, srv, mp.recordSnapshot().ID, true)
}

// A prompt the daemon admitted through the real handler keeps the runtime: the sweep must not
// collect a runtime that is about to run, even before the provider has taken the prompt.
func TestPromptAdmittedThroughTheHandlerKeepsTheRuntime(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	sink := idleTestSink(t, srv)
	mp, sess := f.piRuntime(t, "agent_handler_prompt", 2*time.Hour)
	promptGate := make(chan struct{})
	sess.promptHook = func() { <-promptGate }

	handlerDone := make(chan struct{})
	go func() {
		raw := json.RawMessage(`{"requestId":"req_1","agentId":"agent_handler_prompt","text":"hello"}`)
		srv.handleSendAgentMessage(context.Background(), sink, raw)
		close(handlerDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return len(sess.promptedTexts()) == 1 }, "the handler to hand the prompt to the provider")

	srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}

	close(promptGate)
	select {
	case <-handlerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the handler never returned")
	}
}

// Archiving a parent while one of its children is being collected waits for the collection. The
// child has to end up archived: a sweep that wrote its own closed record afterwards would bring
// the child back as a live agent.
func TestCascadeArchiveWaitsForAnInFlightIdleCollection(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	parent := idleTestAgentRecord(f.ws, "agent_parent", "pi", f.clock.Now())
	if err := srv.store.UpsertAgent(parent); err != nil {
		t.Fatal(err)
	}
	child, sess := f.piRuntime(t, "agent_child", 2*time.Hour)
	childRec := child.mutateRecord(func(rec *store.AgentRecord) {
		rec.Labels = map[string]string{ParentAgentIDLabel: parent.ID}
	})
	if err := srv.store.UpsertAgent(childRec); err != nil {
		t.Fatal(err)
	}
	closeGate := make(chan struct{})
	releaseClose := sync.OnceFunc(func() { close(closeGate) })
	defer releaseClose()
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	cascadeDone := make(chan struct{})
	go func() {
		if err := srv.archiveAgentByID(t.Context(), parent.ID, "archive"); err != nil {
			t.Errorf("archive: %v", err)
		}
		close(cascadeDone)
	}()
	select {
	case <-cascadeDone:
		t.Fatal("the cascade archived the child while its runtime was being collected")
	case <-time.After(100 * time.Millisecond):
	}

	releaseClose()
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}
	select {
	case <-cascadeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the cascade never finished")
	}
	stored, err := srv.store.GetAgent(child.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ArchivedAt == nil {
		t.Fatal("the collected child is not archived: the sweep wrote its own record over the archived one")
	}
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls = %d, want 1", got)
	}
}

// Switching a Chief session to another harness while its runtime is being collected waits for the
// collection, and the switch survives: the stored record keeps the new provider and no persistence
// handle, and the collected session is not closed twice.
func TestHarnessSwitchWaitsForAnInFlightIdleCollection(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	mp, sess := f.piRuntime(t, "agent_harness", 2*time.Hour)
	closeGate := make(chan struct{})
	releaseClose := sync.OnceFunc(func() { close(closeGate) })
	defer releaseClose()
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	rec := mp.recordSnapshot()
	switchDone := make(chan struct{})
	go func() {
		srv.switchAgentHarness(&rec, "opencode")
		close(switchDone)
	}()
	select {
	case <-switchDone:
		t.Fatal("the harness switch ran while the runtime was being collected")
	case <-time.After(100 * time.Millisecond):
	}

	releaseClose()
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}
	select {
	case <-switchDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the harness switch never finished")
	}
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Provider != "opencode" {
		t.Fatalf("stored provider = %q, want opencode: the sweep wrote its own record over the switch", stored.Provider)
	}
	if stored.Persistence != nil {
		t.Fatal("the switch did not clear the persistence handle")
	}
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls = %d, want 1", got)
	}
}

// Tearing a workspace down while one of its agents is being collected waits for the collection, and
// the agent stays archived afterwards.
func TestWorkspaceTeardownWaitsForAnInFlightIdleCollection(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	mp, sess := f.piRuntime(t, "agent_teardown", 2*time.Hour)
	closeGate := make(chan struct{})
	releaseClose := sync.OnceFunc(func() { close(closeGate) })
	defer releaseClose()
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	teardownDone := make(chan struct{})
	go func() {
		if _, err := srv.archiveWorkspaces(t.Context(), []string{f.ws.WorkspaceID}, f.clock.Now().Format(time.RFC3339Nano)); err != nil {
			t.Errorf("archive: %v", err)
		}
		close(teardownDone)
	}()
	select {
	case <-teardownDone:
		t.Fatal("the teardown archived the agent while its runtime was being collected")
	case <-time.After(100 * time.Millisecond):
	}

	releaseClose()
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}
	select {
	case <-teardownDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the teardown never finished")
	}
	stored, err := srv.store.GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ArchivedAt == nil {
		t.Fatal("the collected agent is not archived: the sweep wrote its own record over the archived one")
	}
	if got := sess.closeCount(); got != 1 {
		t.Fatalf("close calls = %d, want 1", got)
	}
}

// A collection never resurrects an agent that was archived on disk while its runtime was closing:
// the closed status is only stamped onto the record that is actually stored.
func TestIdleCollectionDoesNotResurrectAnArchivedRecord(t *testing.T) {
	f := newIdleFixture(t)
	srv := f.srv
	mp, sess := f.piRuntime(t, "agent_archived_mid_close", 2*time.Hour)
	closeGate := make(chan struct{})
	releaseClose := sync.OnceFunc(func() { close(closeGate) })
	defer releaseClose()
	sess.closeHook = func() { <-closeGate }

	sweepDone := make(chan struct{})
	go func() {
		srv.idleCleanup.Sweep()
		close(sweepDone)
	}()
	waitForCondition(t, 2*time.Second, func() bool { return sess.closeCount() == 1 }, "the collection to start closing")

	stored, err := srv.store.GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	archived := store.BuildArchivedAgentRecord(*stored, f.clock.Now().Format(time.RFC3339Nano))
	if err := srv.store.UpsertAgent(archived); err != nil {
		t.Fatal(err)
	}

	releaseClose()
	select {
	case <-sweepDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the sweep never finished")
	}
	after, err := srv.store.GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.ArchivedAt == nil {
		t.Fatal("the sweep resurrected an archived agent by writing its own closed record")
	}
}

func TestIdleSweepUsesNonPiProviderSafeStopProbe(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	ws := idleTestWorkspace(t, srv, t.TempDir())
	rec := idleTestAgentRecord(ws, "agent_claude", "claude", clock.Now().Add(-2*time.Hour))
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "claude", SessionID: "native-session", NativeHandle: "native-session"}
	sess := &idleProviderProbeSession{idleStubSession: &idleStubSession{}, probeFn: func(context.Context) (bool, error) { return true, nil }}
	idleTestRegister(t, srv, rec, sess)

	srv.idleCleanup.Sweep()

	idleTestAssertRegistered(t, srv, rec.ID, false)
	if got := sess.probeCount(); got != 1 {
		t.Fatalf("provider safe-stop probes = %d, want 1", got)
	}
}

func TestIdleSweepObsoleteProviderProbeCannotCollectReplacement(t *testing.T) {
	srv, clock := newIdleCleanupTestServer(t)
	ws := idleTestWorkspace(t, srv, t.TempDir())
	rec := idleTestAgentRecord(ws, "agent_replaced", "codex", clock.Now().Add(-2*time.Hour))
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "codex", SessionID: "native-session", NativeHandle: "native-session"}
	started, release := make(chan struct{}), make(chan struct{})
	old := &idleProviderProbeSession{idleStubSession: &idleStubSession{}, probeFn: func(context.Context) (bool, error) {
		close(started)
		<-release
		return true, nil
	}}
	idleTestRegister(t, srv, rec, old)
	done := make(chan struct{})
	go func() { srv.idleCleanup.Sweep(); close(done) }()
	<-started
	replacement := &idleProviderProbeSession{idleStubSession: &idleStubSession{}, probeFn: func(context.Context) (bool, error) { return true, nil }}
	idleTestRegister(t, srv, rec, replacement)
	close(release)
	<-done

	idleTestAssertRegistered(t, srv, rec.ID, true)
	if got := replacement.closeCount(); got != 0 {
		t.Fatalf("replacement close calls = %d, want 0", got)
	}
}
