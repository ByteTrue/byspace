package server

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// Every mutation of the Agent lifecycle state lives in agentRuntime. Other production files may
// read the registry through the runtime methods, but must not bypass its transitions with a direct
// map assignment or delete.
func TestAgentRuntimeOwnsLifecycleStateMutations(t *testing.T) {
	stateFields := map[string]bool{
		"agents":               true,
		"agentLoads":           true,
		"pendingArchiveCloses": true,
		"lifecycleMutations":   true,
		"idleGates":            true,
		"lifecycleGates":       true,
	}
	isStateSelector := func(expr ast.Expr) bool {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || !stateFields[sel.Sel.Name] {
			return false
		}
		id, ok := sel.X.(*ast.Ident)
		return ok && (id.Name == "s" || id.Name == "server")
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var violations []string
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") || path == "agent_runtime.go" {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.AssignStmt:
				for _, lhs := range n.Lhs {
					switch target := lhs.(type) {
					case *ast.IndexExpr:
						if isStateSelector(target.X) {
							violations = append(violations, fset.Position(n.Pos()).String()+" writes "+lockIOExprPath(target.X))
						}
					case *ast.SelectorExpr:
						if isStateSelector(target) {
							violations = append(violations, fset.Position(n.Pos()).String()+" assigns "+lockIOExprPath(target))
						}
					}
				}
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "delete" && len(n.Args) > 0 && isStateSelector(n.Args[0]) {
					violations = append(violations, fset.Position(n.Pos()).String()+" deletes "+lockIOExprPath(n.Args[0]))
				}
			}
			return true
		})
	}
	if len(violations) > 0 {
		t.Fatalf("Agent lifecycle state mutated outside agentRuntime:\n  %s", strings.Join(violations, "\n  "))
	}
}

type lockProbeNotificationSession struct {
	*providers.MockSession
	server *Server
	locked atomic.Bool
}

func (s *lockProbeNotificationSession) note() {
	if s.server.mu.TryLock() {
		s.server.mu.Unlock()
		return
	}
	s.locked.Store(true)
}

func (s *lockProbeNotificationSession) Status() string {
	s.note()
	return s.MockSession.Status()
}

func (s *lockProbeNotificationSession) ActiveTurn() (string, string) {
	s.note()
	return s.MockSession.ActiveTurn()
}

func (s *lockProbeNotificationSession) PendingPermissions() []map[string]any {
	s.note()
	return s.MockSession.PendingPermissions()
}

func TestIdleRestartAgentWorkProbeReadsSessionOutsideServerLock(t *testing.T) {
	mp := &managedAgent{record: store.AgentRecord{ID: "agent_watch", LastStatus: "idle"}}
	sess := &lockProbeIdleSession{idleStubPiSession: newIdleStubPiSession()}
	mp.session = sess
	srv := &Server{
		update:       NewUpdateCore("0.20.2", nil),
		agentRuntime: agentRuntime{agents: map[string]*managedAgent{"agent_watch": mp}},
	}
	sess.server = srv
	srv.update.markRestartPending()

	if !srv.commitIdleRestart(time.Now()) {
		t.Fatal("expected the settled idle restart to commit")
	}
	if sess.locked.Load() {
		t.Fatal("idle restart agent-work probe read the provider session while Server.mu was held")
	}
}

func TestPromptAdmissionRejectsRetiredRuntime(t *testing.T) {
	f := newIdleFixture(t)
	mp, _ := f.piRuntime(t, "agent_retired_prompt", 2*time.Hour)
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, false)

	if f.srv.holdPromptAdmission(mp) {
		t.Fatal("admitted a prompt on a collected runtime")
	}
	if got := mp.admittedPrompts; got != 0 {
		t.Fatalf("collected runtime admitted prompts = %d, want 0", got)
	}
}

func TestCollectedRuntimeLateEventsCannotTouchResumedSegment(t *testing.T) {
	f := newIdleFixture(t)
	rec := idleTestAgentRecord(f.ws, "agent_late_event", "pi", f.clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, f.cwd))
	oldSession := newIdleStubPiSession()
	if err := f.srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	old, err := f.srv.registerAgentSession(rec, oldSession)
	if err != nil {
		t.Fatal(err)
	}

	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, rec.ID, false)

	resumedSession := newIdleStubPiSession()
	f.srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		return resumedSession, nil
	}
	resumed, err := f.srv.ensureAgentLoaded(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed == old {
		t.Fatal("collection did not release the old runtime")
	}
	before, err := f.srv.store.GetAgent(rec.ID)
	if err != nil || before == nil {
		t.Fatal(err)
	}

	oldSession.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "stale-turn"})

	after, err := f.srv.store.GetAgent(rec.ID)
	if err != nil || after == nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("late event from the collected runtime changed the resumed segment: before=%+v after=%+v err=%v", before, after, err)
	}
	if current := f.srv.runtimeForRead(rec.ID); current != resumed {
		t.Fatalf("resumed runtime changed after late event: got %p want %p", current, resumed)
	}
	if got := resumedSession.closeCount(); got != 0 {
		t.Fatalf("resumed runtime closes = %d, want 0", got)
	}
}

func TestRestartJoinsInFlightColdStartInsteadOfLaunchingTwice(t *testing.T) {
	f := newIdleFixture(t)
	old, oldSession := f.piRuntime(t, "agent_restart_race", 2*time.Hour)
	oldSession.SeedTimeline([]sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "user_message", Text: "stale collected row"}}})
	f.srv.idleCleanup.Sweep()
	idleTestAssertRegistered(t, f.srv, old.recordSnapshot().ID, false)

	coldSession := newIdleStubPiSession()
	coldSession.SeedTimeline([]sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "user_message", Text: "newer loaded row"}}})
	secondSession := newIdleStubPiSession()
	launchStarted := make(chan struct{})
	duplicateLaunch := make(chan struct{}, 1)
	releaseFirst := make(chan struct{})
	var launches atomic.Int32
	var firstOnce sync.Once
	f.srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		if launches.Add(1) == 1 {
			firstOnce.Do(func() { close(launchStarted) })
			<-releaseFirst
			return coldSession, nil
		}
		select {
		case duplicateLaunch <- struct{}{}:
		default:
		}
		return secondSession, nil
	}

	type loadResult struct {
		mp  *managedAgent
		err error
	}
	loaded := make(chan loadResult, 1)
	go func() {
		mp, err := f.srv.ensureAgentLoaded("agent_restart_race")
		loaded <- loadResult{mp: mp, err: err}
	}()
	select {
	case <-launchStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("cold start did not reach the provider launch")
	}

	restarted := make(chan loadResult, 1)
	go func() {
		mp, err := f.srv.restartAgentSession(context.Background(), old)
		restarted <- loadResult{mp: mp, err: err}
	}()
	waitForCondition(t, 5*time.Second, func() bool {
		f.srv.mu.Lock()
		defer f.srv.mu.Unlock()
		return f.srv.lifecycleMutations["agent_restart_race"] > 0
	}, "restart to reserve the agent lifecycle")

	duplicate := false
	select {
	case <-duplicateLaunch:
		duplicate = true
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseFirst)

	var load, restart loadResult
	select {
	case load = <-loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("cold start did not finish")
	}
	select {
	case restart = <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("restart did not finish")
	}
	if duplicate || launches.Load() != 1 {
		t.Fatalf("provider launches = %d (duplicate signalled=%t), want 1", launches.Load(), duplicate)
	}
	if load.err != nil || restart.err != nil || load.mp != restart.mp || load.mp.session != providers.ManagedSession(coldSession) {
		t.Fatalf("cold start and restart did not share one runtime: load=%+v restart=%+v", load, restart)
	}
	if timeline := coldSession.Timeline(); len(timeline) != 1 || timeline[0].Item.Text != "newer loaded row" {
		t.Fatalf("restart overwrote the loaded timeline: %+v", timeline)
	}
	idleTestAssertRegistered(t, f.srv, "agent_restart_race", true)
}

func TestFinishNotificationReadsProviderSessionOutsideServerLock(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()
	session := &lockProbeNotificationSession{
		MockSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd}),
		server:      srv,
	}
	registerNotificationParent(t, srv, cwd, session)

	srv.notifyParentChildFinished(t.Context(), "worker", "build", finishReasonFinished)

	if session.locked.Load() {
		t.Fatal("finish notification read the provider session while Server.mu was held")
	}
}

// lockProbeIdleSession records whether any provider session method was called while the server
// state lock was held. Provider sessions own their own locks and must be read from a runtime
// snapshot outside Server.mu.
type lockProbeIdleSession struct {
	*idleStubPiSession
	server *Server
	locked atomic.Bool
}

func (s *lockProbeIdleSession) note() {
	if s.server.mu.TryLock() {
		s.server.mu.Unlock()
		return
	}
	s.locked.Store(true)
}

func (s *lockProbeIdleSession) Status() string {
	s.note()
	return s.idleStubPiSession.Status()
}

func (s *lockProbeIdleSession) ActiveTurn() (string, string) {
	s.note()
	return s.idleStubPiSession.ActiveTurn()
}

func (s *lockProbeIdleSession) PendingPermissions() []map[string]any {
	s.note()
	return s.idleStubPiSession.PendingPermissions()
}

func (s *lockProbeIdleSession) ListSubagents(agentID string) []sdk.SubagentDescriptor {
	s.note()
	return s.idleStubPiSession.ListSubagents(agentID)
}

func (s *lockProbeIdleSession) GetState(ctx context.Context) (*sdk.SessionState, error) {
	s.note()
	return s.idleStubPiSession.GetState(ctx)
}

func TestIdleCollectionReadsProviderSessionOutsideServerLock(t *testing.T) {
	f := newIdleFixture(t)
	rec := idleTestAgentRecord(f.ws, "agent_lock_probe", "pi", f.clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, f.cwd))
	sess := &lockProbeIdleSession{idleStubPiSession: newIdleStubPiSession(), server: f.srv}
	if err := f.srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	idleTestRegister(t, f.srv, rec, sess)

	f.srv.idleCleanup.Sweep()

	if sess.locked.Load() {
		t.Fatal("provider session was read while Server.mu was held")
	}
}

// A provider callback that has been admitted owns its transition until it settles. An idle sweep
// must not close the runtime underneath the callback: closing would drop the persisted failure
// state and publish a closed runtime instead.
type settlingFailureSession struct {
	*idleStubPiSession
	appendStarted chan struct{}
	releaseAppend chan struct{}
	appendOnce    sync.Once
}

func (s *settlingFailureSession) AppendTimelineItem(item sdk.TimelineItem) sdk.TimelineEntry {
	s.appendOnce.Do(func() {
		close(s.appendStarted)
		<-s.releaseAppend
	})
	return s.idleStubPiSession.AppendTimelineItem(item)
}

func TestIdleSweepKeepsRuntimeWhileProviderCallbackSettles(t *testing.T) {
	f := newIdleFixture(t)
	rec := idleTestAgentRecord(f.ws, "agent_settling", "pi", f.clock.Now().Add(-2*time.Hour))
	rec.Persistence = idleTestPersistence(idleTestWriteSessionFile(t, f.cwd))
	sess := &settlingFailureSession{
		idleStubPiSession: newIdleStubPiSession(),
		appendStarted:     make(chan struct{}),
		releaseAppend:     make(chan struct{}),
	}
	if err := f.srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := f.srv.registerAgentSession(rec, sess)
	if err != nil {
		t.Fatal(err)
	}

	callbackDone := make(chan struct{})
	go func() {
		defer close(callbackDone)
		sess.emit(map[string]any{"type": "byspace_turn_failed", "turnId": "turn-1", "error": "provider failed"})
	}()
	select {
	case <-sess.appendStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("provider callback did not reach its timeline append")
	}

	f.srv.idleCleanup.Sweep()

	close(sess.releaseAppend)
	select {
	case <-callbackDone:
	case <-time.After(5 * time.Second):
		t.Fatal("provider callback did not finish")
	}

	idleTestAssertRegistered(t, f.srv, mp.recordSnapshot().ID, true)
	if got := sess.closeCount(); got != 0 {
		t.Fatalf("close calls = %d, want 0", got)
	}
	stored, err := f.srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.LastStatus != "error" || stored.LastError == nil || *stored.LastError != "provider failed" {
		t.Fatalf("persisted failure state = %+v, err=%v", stored, err)
	}
}
