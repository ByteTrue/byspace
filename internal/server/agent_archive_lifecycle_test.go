package server

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// recordingNativeSession is a controlled provider runtime that records the native
// archive transitions requested by the server and can deliver callbacks after a close.
type recordingNativeSession struct {
	providers.ManagedSession
	mu           sync.Mutex
	archiveCall  []bool
	closeCount   int
	archiveErr   func(bool) error
	archiveHook  func(context.Context, bool) error
	closeHook    func() error
	closeHookErr error
	callback     func(map[string]any)
}

func newRecordingNativeSession() *recordingNativeSession {
	return &recordingNativeSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{})}
}

func (s *recordingNativeSession) OnEvent(fn func(map[string]any)) func() {
	s.mu.Lock()
	s.callback = fn
	s.mu.Unlock()
	return func() {}
}

func (s *recordingNativeSession) Emit(ev map[string]any) {
	s.mu.Lock()
	fn := s.callback
	s.mu.Unlock()
	if fn != nil {
		fn(ev)
	}
}

func (s *recordingNativeSession) ArchiveNative(ctx context.Context, archived bool) error {
	s.mu.Lock()
	s.archiveCall = append(s.archiveCall, archived)
	fail := s.archiveErr
	hook := s.archiveHook
	s.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, archived); err != nil {
			return err
		}
	}
	if fail != nil {
		return fail(archived)
	}
	return nil
}

func (s *recordingNativeSession) onArchive(hook func(context.Context, bool) error) {
	s.mu.Lock()
	s.archiveHook = hook
	s.mu.Unlock()
}

func (s *recordingNativeSession) onClose(hook func() error) {
	s.mu.Lock()
	s.closeHook = hook
	s.mu.Unlock()
}

func (s *recordingNativeSession) closeHookFailure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeHookErr
}

func (s *recordingNativeSession) failArchive(fail func(bool) error) {
	s.mu.Lock()
	s.archiveErr = fail
	s.mu.Unlock()
}

func (s *recordingNativeSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{}, nil
}

func (s *recordingNativeSession) Close() error {
	s.mu.Lock()
	s.closeCount++
	hook := s.closeHook
	s.mu.Unlock()
	err := s.ManagedSession.Close()
	if hook != nil {
		if hookErr := hook(); hookErr != nil {
			s.mu.Lock()
			if s.closeHookErr == nil {
				s.closeHookErr = hookErr
			}
			s.mu.Unlock()
		}
	}
	return err
}

func (s *recordingNativeSession) archiveCalls() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]bool(nil), s.archiveCall...)
}

func (s *recordingNativeSession) closes() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeCount
}

func seedArchiveAgent(t *testing.T, srv *Server, rec store.AgentRecord) store.AgentRecord {
	t.Helper()
	if rec.Provider == "" {
		rec.Provider = "mock"
	}
	if rec.LastStatus == "" {
		rec.LastStatus = "idle"
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = "2026-01-01T00:00:00Z"
	}
	if rec.UpdatedAt == "" {
		rec.UpdatedAt = "2026-01-01T00:00:00Z"
	}
	if rec.Persistence == nil {
		rec.Persistence = &store.AgentPersistenceHandle{Provider: rec.Provider, SessionID: "session-" + rec.ID, NativeHandle: "native-" + rec.ID}
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func attachRecordingSession(t *testing.T, srv *Server, rec store.AgentRecord, session *recordingNativeSession) *managedAgent {
	t.Helper()
	mp, err := srv.registerAgentSession(rec, session)
	if err != nil {
		t.Fatal(err)
	}
	return mp
}

func nativeCalls(t *testing.T, session *recordingNativeSession, want []bool) {
	t.Helper()
	got := session.archiveCalls()
	if len(got) != len(want) {
		t.Fatalf("native archive calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("native archive calls = %v, want %v", got, want)
		}
	}
}

type unreadableArchiveSession struct{ *recordingNativeSession }

func (*unreadableArchiveSession) GetState(context.Context) (*sdk.SessionState, error) {
	return nil, context.DeadlineExceeded
}

func TestArchiveRequiresCurrentSessionBeforeNativeMutation(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	rec := seedArchiveAgent(t, srv, store.AgentRecord{ID: "rotated", Cwd: t.TempDir(), Provider: "pi"})
	peer := &unreadableArchiveSession{newRecordingNativeSession()}
	if _, err := srv.registerAgentSession(rec, peer); err != nil {
		t.Fatal(err)
	}
	observer := attachRecordingSink(srv)
	if err := srv.archiveAgentByID(t.Context(), rec.ID, "archive"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("GetState failure must stop archive, got %v", err)
	}
	if saved, err := srv.store.GetAgent(rec.ID); err != nil || saved == nil || saved.ArchivedAt != nil {
		t.Errorf("archived despite missing current session: %+v %v", saved, err)
	}
	if peer.closes() != 0 || len(decodeRecordedMessages(t, observer)) != 0 {
		t.Error("closed or announced a session whose state was unavailable")
	}
	nativeCalls(t, peer.recordingNativeSession, nil)
}

func TestArchiveCompensatesNativeWhenLocalWriteFails(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	parentCwd := t.TempDir()
	childCwd := t.TempDir()
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: parentCwd, WorkspaceID: "ws1", Provider: "mock",
		Labels: map[string]string{},
	})
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: childCwd, WorkspaceID: "ws1", Provider: "mock",
		ParentAgentID: &parent.ID,
		Labels:        map[string]string{ParentAgentIDLabel: parent.ID},
	})
	parentSession := newRecordingNativeSession()
	childSession := newRecordingNativeSession()
	parentMP := attachRecordingSession(t, srv, parent, parentSession)
	childMP := attachRecordingSession(t, srv, child, childSession)

	restore := relocateAgentRecordForFailedWrite(t, home, parent.ID, parent.Cwd)

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "archive-failed"); err == nil {
		t.Fatal("archive write failure reported success")
	}
	nativeCalls(t, childSession, []bool{true, false})
	nativeCalls(t, parentSession, []bool{true, false})

	storedParent, err := srv.store.GetAgent(parent.ID)
	if err != nil || storedParent == nil || storedParent.ArchivedAt != nil {
		t.Fatalf("parent local record changed on failure: %+v %v", storedParent, err)
	}
	storedChild, err := srv.store.GetAgent(child.ID)
	if err != nil || storedChild == nil || storedChild.ArchivedAt != nil {
		t.Fatalf("child local record changed on failure: %+v %v", storedChild, err)
	}
	srv.mu.Lock()
	parentLive := srv.agents[parent.ID]
	childLive := srv.agents[child.ID]
	srv.mu.Unlock()
	if parentLive != parentMP || childLive != childMP {
		t.Fatal("failed archive unregistered a live runtime")
	}
	if parentMP.closing.Load() || childMP.closing.Load() {
		t.Fatal("failed archive marked a live runtime closed")
	}
	if got := parentSession.closes(); got != 0 {
		t.Fatalf("failed archive closed the parent runtime %d times", got)
	}
	if got := childSession.closes(); got != 0 {
		t.Fatalf("failed archive closed the child runtime %d times", got)
	}

	restore()
	if err := srv.archiveAgentByID(context.Background(), parent.ID, "archive-retry"); err != nil {
		t.Fatalf("archive retry failed after storage repair: %v", err)
	}
	nativeCalls(t, childSession, []bool{true, false, true})
	nativeCalls(t, parentSession, []bool{true, false, true})
	for _, id := range []string{parent.ID, child.ID} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt == nil {
			t.Fatalf("%s was not archived on retry: %+v %v", id, stored, err)
		}
	}
	if got := parentSession.closes(); got != 1 {
		t.Fatalf("parent close calls = %d, want 1", got)
	}
	if got := childSession.closes(); got != 1 {
		t.Fatalf("child close calls = %d, want 1", got)
	}
}

func TestWorkspaceArchivePersistenceFailureIsRetryable(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	dir := t.TempDir()
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws", Cwd: dir, DisplayName: "ws", Kind: "directory", CreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "agent", Cwd: dir, WorkspaceID: "ws", Provider: "mock", Labels: map[string]string{},
	})
	session := newRecordingNativeSession()
	mp := attachRecordingSession(t, srv, rec, session)
	restore := relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)

	if _, err := srv.archiveWorkspaces(context.Background(), []string{"ws"}, "2026-02-01T00:00:00Z"); err == nil {
		t.Fatal("workspace archive hid the agent persistence failure")
	}
	nativeCalls(t, session, []bool{true, false})
	if ws, ok := srv.workspaceRecord("ws"); !ok || ws.ArchivedAt != nil {
		t.Fatalf("workspace was archived despite persistence failure: %+v", ws)
	}
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt != nil {
		t.Fatalf("agent was archived despite persistence failure: %+v %v", stored, err)
	}
	srv.mu.Lock()
	live := srv.agents[rec.ID]
	srv.mu.Unlock()
	if live != mp || mp.closing.Load() || session.closes() != 0 {
		t.Fatal("failed workspace archive closed or unregistered the live agent")
	}

	restore()
	if _, err := srv.archiveWorkspaces(context.Background(), []string{"ws"}, "2026-02-01T00:00:00Z"); err != nil {
		t.Fatalf("workspace archive retry failed: %v", err)
	}
	nativeCalls(t, session, []bool{true, false, true})
	if ws, ok := srv.workspaceRecord("ws"); !ok || ws.ArchivedAt == nil {
		t.Fatalf("workspace not archived on retry: %+v", ws)
	}
	stored, err = srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt == nil {
		t.Fatalf("agent not archived on retry: %+v %v", stored, err)
	}
}

func TestCloseItemsArchivesThroughAgentLifecycle(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	root := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "root", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		ParentAgentID: &root.ID, Labels: map[string]string{ParentAgentIDLabel: root.ID},
	})
	rootSession := newRecordingNativeSession()
	childSession := newRecordingNativeSession()
	rootMP := attachRecordingSession(t, srv, root, rootSession)
	childMP := attachRecordingSession(t, srv, child, childSession)
	observer := attachRecordingSink(srv)

	respSink := &recordingSink{}
	raw := request(t, map[string]any{
		"type": "agent.close_items.request", "requestId": "close", "agentIds": []string{"root"}, "terminalIds": []string{},
	})
	srv.handleAgentParityOps(context.Background(), respSink, "agent.close_items.request", raw)
	response := decodeLastSessionPayload(t, respSink, "agent.close_items.response")
	agents, _ := response["agents"].([]any)
	if len(agents) != 1 {
		t.Fatalf("close_items agents = %v, want root", response["agents"])
	}
	archivedResult := agents[0].(map[string]any)
	if archivedResult["agentId"] != "root" || archivedResult["archivedAt"] == "" {
		t.Fatalf("close_items root result = %v", archivedResult)
	}
	for _, id := range []string{"root", "child"} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt == nil {
			t.Fatalf("%s was not archived by close_items: %+v %v", id, stored, err)
		}
	}
	srv.mu.Lock()
	liveRoot := srv.agents["root"]
	liveChild := srv.agents["child"]
	srv.mu.Unlock()
	if liveRoot != nil || liveChild != nil {
		t.Fatalf("close_items kept live runtimes: root=%v child=%v", liveRoot, liveChild)
	}
	if !rootMP.closing.Load() || !childMP.closing.Load() {
		t.Fatal("close_items did not mark the runtimes closing")
	}
	if rootSession.closes() != 1 || childSession.closes() != 1 {
		t.Fatalf("close_items close counts: root=%d child=%d", rootSession.closes(), childSession.closes())
	}
	nativeCalls(t, rootSession, []bool{true})
	nativeCalls(t, childSession, []bool{true})

	before := len(decodeRecordedMessages(t, observer))
	rootSession.Emit(map[string]any{"type": "byspace_turn_started", "turnId": "late"})
	childSession.Emit(map[string]any{"type": "turn_start", "turnId": "late"})
	if after := len(decodeRecordedMessages(t, observer)); after != before {
		t.Fatalf("late provider callbacks broadcast %d frames", after-before)
	}
	for _, id := range []string{"root", "child"} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt == nil || stored.LastStatus == "running" {
			t.Fatalf("late callback revived %s: %+v %v", id, stored, err)
		}
	}
}

func TestCloseItemsPersistenceFailureLeavesAgentActiveForRetry(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	rec := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "root", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	session := newRecordingNativeSession()
	rootMP := attachRecordingSession(t, srv, rec, session)
	restore := relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)

	sink := &recordingSink{}
	raw := request(t, map[string]any{
		"type": "agent.close_items.request", "requestId": "close-failed", "agentIds": []string{"root"}, "terminalIds": []string{},
	})
	srv.handleAgentParityOps(context.Background(), sink, "agent.close_items.request", raw)
	response := decodeLastSessionPayload(t, sink, "agent.close_items.response")
	if agents, _ := response["agents"].([]any); len(agents) != 0 {
		t.Fatalf("failed close_items reported archived agents: %v", response["agents"])
	}
	nativeCalls(t, session, []bool{true, false})
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt != nil {
		t.Fatalf("failed close_items archived the record: %+v %v", stored, err)
	}
	srv.mu.Lock()
	live := srv.agents[rec.ID]
	srv.mu.Unlock()
	if live != rootMP || rootMP.closing.Load() || session.closes() != 0 {
		t.Fatal("failed close_items closed or unregistered the runtime")
	}

	restore()
	retrySink := &recordingSink{}
	retryRaw := request(t, map[string]any{
		"type": "agent.close_items.request", "requestId": "close-retry", "agentIds": []string{"root"}, "terminalIds": []string{},
	})
	srv.handleAgentParityOps(context.Background(), retrySink, "agent.close_items.request", retryRaw)
	retryResponse := decodeLastSessionPayload(t, retrySink, "agent.close_items.response")
	if agents, _ := retryResponse["agents"].([]any); len(agents) != 1 {
		t.Fatalf("close_items retry result = %v", retryResponse["agents"])
	}
	nativeCalls(t, session, []bool{true, false, true})
	stored, err = srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt == nil {
		t.Fatalf("close_items retry was not persisted: %+v %v", stored, err)
	}
	if session.closes() != 1 {
		t.Fatalf("close_items retry close count = %d, want 1", session.closes())
	}
}

func TestCascadeDetachSyncsPersistedFieldsToLiveWithoutOverwritingOthers(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	parentSession := newRecordingNativeSession()
	attachRecordingSession(t, srv, parent, parentSession)
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws2", Provider: "mock",
		ParentAgentID: &parent.ID,
		Title:         strPtr("persisted title"),
		Labels: map[string]string{
			ParentAgentIDLabel:               parent.ID,
			OpenAgentTabLabelPrefix + "user": "true",
			"role":                           "persisted",
		},
	})
	childSession := newRecordingNativeSession()
	childMP := attachRecordingSession(t, srv, child, childSession)
	liveUsage := map[string]any{"live": true}
	childMP.mutateRecord(func(rec *store.AgentRecord) {
		rec.Title = strPtr("live title")
		rec.LastStatus = "running"
		rec.Usage = liveUsage
		rec.Labels = map[string]string{
			ParentAgentIDLabel:               parent.ID,
			OpenAgentTabLabelPrefix + "user": "true",
			"role":                           "live",
			"extra":                          "live",
		}
	})

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "archive-parent"); err != nil {
		t.Fatal(err)
	}
	stored, err := srv.store.GetAgent(child.ID)
	if err != nil || stored == nil {
		t.Fatalf("read detached child: %+v %v", stored, err)
	}
	if stored.ArchivedAt != nil || stored.ParentAgentID != nil {
		t.Fatalf("child was not detached: %+v", stored)
	}
	if stored.Labels[ParentAgentIDLabel] != "" || stored.Labels[OpenAgentTabLabelPrefix+"user"] != "" || stored.Labels["role"] != "persisted" {
		t.Fatalf("detached persisted labels = %v", stored.Labels)
	}
	live := childMP.recordSnapshot()
	if live.ParentAgentID != nil || live.Labels[ParentAgentIDLabel] != "" || live.Labels[OpenAgentTabLabelPrefix+"user"] != "" {
		t.Fatalf("detached fields were not synced to live: %+v", live)
	}
	if live.Labels["role"] != "live" || live.Labels["extra"] != "live" {
		t.Fatalf("live labels were overwritten: %v", live.Labels)
	}
	if live.Title == nil || *live.Title != "live title" {
		t.Fatalf("live title was overwritten: %v", live.Title)
	}
	if live.LastStatus != "running" {
		t.Fatalf("live status was overwritten: %q", live.LastStatus)
	}
	if usage, _ := live.Usage.(map[string]any); usage["live"] != true {
		t.Fatalf("live usage was overwritten: %v", live.Usage)
	}
	if live.UpdatedAt != stored.UpdatedAt {
		t.Fatalf("live UpdatedAt = %q, want %q", live.UpdatedAt, stored.UpdatedAt)
	}
	srv.mu.Lock()
	registered := srv.agents[child.ID]
	srv.mu.Unlock()
	if registered != childMP || childMP.closing.Load() || childSession.closes() != 0 {
		t.Fatal("detached child runtime was closed or unregistered")
	}
}

func TestCascadeDetachFailureIsReportedAndRetryable(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws2", Provider: "mock",
		ParentAgentID: &parent.ID, Labels: map[string]string{ParentAgentIDLabel: parent.ID},
	})
	childSession := newRecordingNativeSession()
	childMP := attachRecordingSession(t, srv, child, childSession)
	restore := relocateAgentRecordForFailedWrite(t, home, child.ID, child.Cwd)

	if err := srv.archiveAgentByID(t.Context(), parent.ID, "detach"); err == nil {
		t.Fatal("cascade detach persistence failure reported success")
	}
	stored, err := srv.store.GetAgent(child.ID)
	if err != nil || stored == nil || stored.Labels[ParentAgentIDLabel] != parent.ID || stored.ParentAgentID == nil {
		t.Fatalf("failed detach changed stored child: %+v %v", stored, err)
	}
	if live := childMP.recordSnapshot(); live.Labels[ParentAgentIDLabel] != parent.ID || live.ParentAgentID == nil {
		t.Fatalf("failed detach changed live child: %+v", live)
	}

	restore()
	if err := srv.archiveAgentByID(t.Context(), parent.ID, "retry-detach"); err != nil {
		t.Fatalf("detach retry failed: %v", err)
	}
	stored, err = srv.store.GetAgent(child.ID)
	if err != nil || stored == nil || stored.Labels[ParentAgentIDLabel] != "" || stored.ParentAgentID != nil {
		t.Fatalf("detached stored child = %+v %v", stored, err)
	}
	if live := childMP.recordSnapshot(); live.Labels[ParentAgentIDLabel] != "" || live.ParentAgentID != nil || live.UpdatedAt != stored.UpdatedAt {
		t.Fatalf("detached live child = %+v, want UpdatedAt %q", live, stored.UpdatedAt)
	}
}

func seedProjectRemoveFixture(t *testing.T, home string) (*Server, store.ProjectRecord, store.WorkspaceRecord, store.AgentRecord, *recordingNativeSession, *managedAgent) {
	t.Helper()
	srv := newAgentCreateTestServerAt(t, home)
	dir := t.TempDir()
	project := store.ProjectRecord{ProjectID: "project-1", RootPath: dir, DisplayName: "project"}
	if err := srv.store.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	workspace := store.WorkspaceRecord{
		WorkspaceID: "ws", ProjectID: project.ProjectID, Cwd: dir, DisplayName: "ws", Kind: "directory", CreatedAt: "2026-01-01T00:00:00Z",
	}
	if err := srv.store.UpsertWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "agent", Cwd: dir, WorkspaceID: workspace.WorkspaceID, Provider: "mock", Labels: map[string]string{},
	})
	session := newRecordingNativeSession()
	mp := attachRecordingSession(t, srv, rec, session)
	return srv, project, workspace, rec, session, mp
}

func installTestProjectIcon(t *testing.T, srv *Server, home, projectID string) string {
	t.Helper()
	png := make([]byte, 64)
	copy(png, []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a})
	binary.BigEndian.PutUint32(png[16:], 32)
	binary.BigEndian.PutUint32(png[20:], 32)
	updated, err := srv.store.SetProjectCustomIcon(projectID, false, base64.StdEncoding.EncodeToString(png))
	if err != nil {
		t.Fatal(err)
	}
	if updated.CustomIconRevision == nil || *updated.CustomIconRevision == "" {
		t.Fatalf("custom icon revision missing: %+v", updated)
	}
	return *updated.CustomIconRevision
}

func projectIconFileCount(t *testing.T, home string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, "projects", "icons"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func projectRemovalBroadcastFrames(t *testing.T, sink *recordingSink, projectID string) []map[string]any {
	t.Helper()
	var frames []map[string]any
	for _, frame := range decodeRecordedMessages(t, sink) {
		if frame["type"] != "session" {
			continue
		}
		message, _ := frame["message"].(map[string]any)
		msgType, _ := message["type"].(string)
		payload, _ := message["payload"].(map[string]any)
		switch msgType {
		case "workspace_update":
			if payload["kind"] == "remove" && (payload["removedProjectId"] == projectID || payload["id"] == projectID) {
				frames = append(frames, frame)
			}
		case "project.update":
			if payload["kind"] == "remove" && payload["projectId"] == projectID {
				frames = append(frames, frame)
			}
		}
	}
	return frames
}

func requireProjectRemoveRejected(t *testing.T, response map[string]any, observer *recordingSink, projectID string) {
	t.Helper()
	if response["accepted"] != false {
		t.Fatalf("project removal reported accepted on failure: %v", response)
	}
	removed, ok := response["removedWorkspaceIds"].([]any)
	if !ok || len(removed) != 0 {
		t.Fatalf("rejected project removal returned removedWorkspaceIds = %v", response["removedWorkspaceIds"])
	}
	if response["error"] != "Could not remove project" {
		t.Fatalf("rejected project removal must return only a safe explanation: %v", response)
	}
	if frames := projectRemovalBroadcastFrames(t, observer, projectID); len(frames) != 0 {
		t.Fatalf("rejected project removal broadcast %d removal frames: %v", len(frames), frames)
	}
}

func requireProjectRemoveAccepted(t *testing.T, response map[string]any, wantWorkspaceIDs ...string) {
	t.Helper()
	if response["accepted"] != true || response["error"] != nil {
		t.Fatalf("project removal was not accepted cleanly: %v", response)
	}
	removed, ok := response["removedWorkspaceIds"].([]any)
	if !ok || len(removed) != len(wantWorkspaceIDs) {
		t.Fatalf("removedWorkspaceIds = %v, want %v", response["removedWorkspaceIds"], wantWorkspaceIDs)
	}
	for i, want := range wantWorkspaceIDs {
		if removed[i] != want {
			t.Fatalf("removedWorkspaceIds = %v, want %v", response["removedWorkspaceIds"], wantWorkspaceIDs)
		}
	}
}

func requireProjectWorkspaceActive(t *testing.T, srv *Server, projectID, workspaceID string) store.ProjectRecord {
	t.Helper()
	projects, err := srv.store.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	var project *store.ProjectRecord
	for i := range projects {
		if projects[i].ProjectID == projectID {
			project = &projects[i]
			break
		}
	}
	if project == nil || project.ArchivedAt != nil {
		t.Fatalf("project %q is not visible after rejected removal: %+v", projectID, project)
	}
	workspaces, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	var workspace *store.WorkspaceRecord
	for i := range workspaces {
		if workspaces[i].WorkspaceID == workspaceID {
			workspace = &workspaces[i]
			break
		}
	}
	if workspace == nil || workspace.ArchivedAt != nil {
		t.Fatalf("workspace %q is not visible after rejected removal: %+v", workspaceID, workspace)
	}
	return *project
}

func corruptFileDuringNativeArchive(t *testing.T, path string, session *recordingNativeSession) func() {
	t.Helper()
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		if err := os.WriteFile(path, original, 0o600); err != nil {
			t.Fatalf("restore %s: %v", path, err)
		}
	}
	t.Cleanup(restore)
	session.onArchive(func(_ context.Context, archived bool) error {
		if !archived || restored {
			return nil
		}
		return os.WriteFile(path, []byte("{"), 0o600)
	})
	return restore
}

func TestProjectRemoveCompensatesNativeOnAgentWriteFailure(t *testing.T) {
	home := t.TempDir()
	srv, project, workspace, rec, session, mp := seedProjectRemoveFixture(t, home)
	iconRevision := installTestProjectIcon(t, srv, home, project.ProjectID)
	observer := attachRecordingSink(srv)
	restore := relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)

	sink := &recordingSink{}
	raw := request(t, map[string]any{"requestId": "remove", "projectId": project.ProjectID})
	srv.handleProjectRemove(context.Background(), sink, raw)
	response := decodeLastSessionPayload(t, sink, "project.remove.response")
	requireProjectRemoveRejected(t, response, observer, project.ProjectID)
	nativeCalls(t, session, []bool{true, false})
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt != nil {
		t.Fatalf("failed agent write changed record: %+v %v", stored, err)
	}
	srv.mu.Lock()
	live := srv.agents[rec.ID]
	srv.mu.Unlock()
	if live != mp || mp.closing.Load() || session.closes() != 0 {
		t.Fatal("failed agent write closed or unregistered the runtime")
	}
	visibleProject := requireProjectWorkspaceActive(t, srv, project.ProjectID, workspace.WorkspaceID)
	if visibleProject.CustomIconRevision == nil || *visibleProject.CustomIconRevision != iconRevision {
		t.Fatalf("failed removal changed the project icon revision: %+v", visibleProject.CustomIconRevision)
	}
	if got := projectIconFileCount(t, home); got != 1 {
		t.Fatalf("failed removal deleted the stored icon: %d files", got)
	}
	restore()

	observer.reset()
	retrySink := &recordingSink{}
	retryRaw := request(t, map[string]any{"requestId": "remove-retry", "projectId": project.ProjectID})
	srv.handleProjectRemove(context.Background(), retrySink, retryRaw)
	retryResponse := decodeLastSessionPayload(t, retrySink, "project.remove.response")
	requireProjectRemoveAccepted(t, retryResponse, workspace.WorkspaceID)
	nativeCalls(t, session, []bool{true, false, true})
	stored, err = srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt == nil {
		t.Fatalf("retried project removal did not archive the agent: %+v %v", stored, err)
	}
	if got := session.closes(); got != 1 {
		t.Fatalf("retried project removal closed the runtime %d times, want 1", got)
	}
	projects, err := srv.store.ListProjects()
	if err != nil || len(projects) != 1 || projects[0].ArchivedAt == nil || projects[0].CustomIconRevision != nil {
		t.Fatalf("retried project removal left the project active: %+v %v", projects, err)
	}
	workspaces, err := srv.store.ListWorkspaces()
	if err != nil || len(workspaces) != 1 || workspaces[0].ArchivedAt == nil {
		t.Fatalf("retried project removal left the workspace active: %+v %v", workspaces, err)
	}
	if got := projectIconFileCount(t, home); got != 0 {
		t.Fatalf("retried project removal kept the stored icon: %d files", got)
	}
	if frames := projectRemovalBroadcastFrames(t, observer, project.ProjectID); len(frames) != 1 {
		t.Fatalf("retried project removal broadcast %d removal frames, want 1", len(frames))
	}
}

func TestProjectRemoveReadErrorsLeaveProjectVisibleAndRetryable(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
	}{
		{"workspaces", filepath.Join("projects", "workspaces.json")},
		{"projects", filepath.Join("projects", "projects.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			srv, project, workspace, rec, session, _ := seedProjectRemoveFixture(t, home)
			observer := attachRecordingSink(srv)
			path := filepath.Join(home, tc.path)
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			restored := false
			restore := func() {
				if restored {
					return
				}
				restored = true
				if err := os.WriteFile(path, original, 0o600); err != nil {
					t.Fatalf("restore %s: %v", path, err)
				}
			}
			t.Cleanup(restore)
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}

			sink := &recordingSink{}
			srv.handleProjectRemove(context.Background(), sink, request(t, map[string]any{
				"requestId": "remove", "projectId": project.ProjectID,
			}))
			response := decodeLastSessionPayload(t, sink, "project.remove.response")
			requireProjectRemoveRejected(t, response, observer, project.ProjectID)
			nativeCalls(t, session, nil)
			if got := session.closes(); got != 0 {
				t.Fatalf("read failure closed the runtime %d times", got)
			}
			stored, err := srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || stored.ArchivedAt != nil {
				t.Fatalf("read failure archived the agent: %+v %v", stored, err)
			}

			restore()
			requireProjectWorkspaceActive(t, srv, project.ProjectID, workspace.WorkspaceID)
			retrySink := &recordingSink{}
			srv.handleProjectRemove(context.Background(), retrySink, request(t, map[string]any{
				"requestId": "remove-retry", "projectId": project.ProjectID,
			}))
			retryResponse := decodeLastSessionPayload(t, retrySink, "project.remove.response")
			requireProjectRemoveAccepted(t, retryResponse, workspace.WorkspaceID)
			nativeCalls(t, session, []bool{true})
			if got := session.closes(); got != 1 {
				t.Fatalf("retry after read repair closed the runtime %d times, want 1", got)
			}
			stored, err = srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || stored.ArchivedAt == nil {
				t.Fatalf("retry after read repair did not archive the agent: %+v %v", stored, err)
			}
			projects, err := srv.store.ListProjects()
			if err != nil || len(projects) != 1 || projects[0].ArchivedAt == nil {
				t.Fatalf("retry after read repair did not archive the project: %+v %v", projects, err)
			}
			workspaces, err := srv.store.ListWorkspaces()
			if err != nil || len(workspaces) != 1 || workspaces[0].ArchivedAt == nil {
				t.Fatalf("retry after read repair did not archive the workspace: %+v %v", workspaces, err)
			}
		})
	}
}

func TestProjectRemovePersistenceFailuresKeepRecordsVisibleAndRetryable(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
	}{
		{"project write", filepath.Join("projects", "projects.json")},
		{"workspace write", filepath.Join("projects", "workspaces.json")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			srv, project, workspace, rec, session, _ := seedProjectRemoveFixture(t, home)
			iconRevision := installTestProjectIcon(t, srv, home, project.ProjectID)
			observer := attachRecordingSink(srv)
			restore := corruptFileDuringNativeArchive(t, filepath.Join(home, tc.path), session)

			sink := &recordingSink{}
			srv.handleProjectRemove(context.Background(), sink, request(t, map[string]any{
				"requestId": "remove", "projectId": project.ProjectID,
			}))
			response := decodeLastSessionPayload(t, sink, "project.remove.response")
			requireProjectRemoveRejected(t, response, observer, project.ProjectID)
			if got := session.closes(); got != 0 {
				t.Errorf("persistence failure closed the runtime %d times", got)
			}
			if frames := decodeRecordedMessages(t, observer); len(frames) != 0 {
				t.Errorf("failed project removal published %d frames", len(frames))
			}
			stored, err := srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || stored.ArchivedAt != nil {
				t.Fatalf("persistence failure archived the agent: %+v %v", stored, err)
			}
			nativeCalls(t, session, []bool{true, false})

			restore()
			visibleProject := requireProjectWorkspaceActive(t, srv, project.ProjectID, workspace.WorkspaceID)
			if visibleProject.CustomIconRevision == nil || *visibleProject.CustomIconRevision != iconRevision {
				t.Fatalf("persistence failure changed the project icon revision: %+v", visibleProject.CustomIconRevision)
			}
			if got := projectIconFileCount(t, home); got != 1 {
				t.Fatalf("persistence failure deleted the stored icon: %d files", got)
			}

			observer.reset()
			retrySink := &recordingSink{}
			srv.handleProjectRemove(context.Background(), retrySink, request(t, map[string]any{
				"requestId": "remove-retry", "projectId": project.ProjectID,
			}))
			retryResponse := decodeLastSessionPayload(t, retrySink, "project.remove.response")
			requireProjectRemoveAccepted(t, retryResponse, workspace.WorkspaceID)
			nativeCalls(t, session, []bool{true, false, true})
			if got := session.closes(); got != 1 {
				t.Fatalf("retry after persistence repair closed the runtime %d times, want 1", got)
			}
			stored, err = srv.store.GetAgent(rec.ID)
			if err != nil || stored == nil || stored.ArchivedAt == nil {
				t.Fatalf("retry after persistence repair left the agent active: %+v %v", stored, err)
			}
			projects, err := srv.store.ListProjects()
			if err != nil || len(projects) != 1 || projects[0].ArchivedAt == nil || projects[0].CustomIconRevision != nil {
				t.Fatalf("retry after persistence repair left the project active: %+v %v", projects, err)
			}
			workspaces, err := srv.store.ListWorkspaces()
			if err != nil || len(workspaces) != 1 || workspaces[0].ArchivedAt == nil {
				t.Fatalf("retry after persistence repair left the workspace active: %+v %v", workspaces, err)
			}
			if got := projectIconFileCount(t, home); got != 0 {
				t.Fatalf("retry after persistence repair kept the stored icon: %d files", got)
			}
			if frames := projectRemovalBroadcastFrames(t, observer, project.ProjectID); len(frames) != 1 {
				t.Fatalf("retry after persistence repair broadcast %d removal frames, want 1", len(frames))
			}
		})
	}
}

func TestArchiveNativeFailureRestoresEarlierTreeNodesAndLeavesLocalUntouched(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		ParentAgentID: &parent.ID, Labels: map[string]string{ParentAgentIDLabel: parent.ID},
	})
	grandchild := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "grandchild", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		ParentAgentID: &child.ID, Labels: map[string]string{ParentAgentIDLabel: child.ID},
	})
	sessions := map[string]*recordingNativeSession{}
	for _, rec := range []store.AgentRecord{parent, child, grandchild} {
		sessions[rec.ID] = newRecordingNativeSession()
		attachRecordingSession(t, srv, rec, sessions[rec.ID])
	}
	sessions[child.ID].failArchive(func(archived bool) error {
		if archived {
			return errors.New("native archive unavailable")
		}
		return nil
	})

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "archive-native-failed"); err == nil {
		t.Fatal("native archive failure reported success")
	}
	nativeCalls(t, sessions[grandchild.ID], []bool{true, false})
	nativeCalls(t, sessions[child.ID], []bool{true})
	nativeCalls(t, sessions[parent.ID], nil)
	for _, id := range []string{parent.ID, child.ID, grandchild.ID} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt != nil {
			t.Fatalf("%s local record changed after native failure: %+v %v", id, stored, err)
		}
		srv.mu.Lock()
		live := srv.agents[id]
		srv.mu.Unlock()
		if live == nil || live.closing.Load() {
			t.Fatalf("%s live runtime changed after native failure", id)
		}
	}

	sessions[child.ID].failArchive(nil)
	if err := srv.archiveAgentByID(context.Background(), parent.ID, "archive-native-retry"); err != nil {
		t.Fatalf("archive retry failed: %v", err)
	}
	nativeCalls(t, sessions[grandchild.ID], []bool{true, false, true})
	nativeCalls(t, sessions[child.ID], []bool{true, true})
	nativeCalls(t, sessions[parent.ID], []bool{true})
}

func TestArchiveCompensatesNativeWhenChildWriteFails(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	records := []store.AgentRecord{{ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{}}}
	records = append(records, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		ParentAgentID: &records[0].ID, Labels: map[string]string{ParentAgentIDLabel: records[0].ID},
	})
	records = append(records, store.AgentRecord{
		ID: "grandchild", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		ParentAgentID: &records[1].ID, Labels: map[string]string{ParentAgentIDLabel: records[1].ID},
	})
	sessions := map[string]*recordingNativeSession{}
	attached := map[string]*managedAgent{}
	for i := range records {
		records[i] = seedArchiveAgent(t, srv, records[i])
		sessions[records[i].ID] = newRecordingNativeSession()
		attached[records[i].ID] = attachRecordingSession(t, srv, records[i], sessions[records[i].ID])
	}
	observer := attachRecordingSink(srv)
	restore := relocateAgentRecordForFailedWrite(t, home, "child", records[1].Cwd)

	if err := srv.archiveAgentByID(context.Background(), "parent", "archive-child-failed"); err == nil {
		t.Fatal("cascade archive failure reported success")
	}
	if frames := decodeRecordedMessages(t, observer); len(frames) != 0 {
		t.Errorf("uncommitted cascade published %d frames", len(frames))
	}
	for _, id := range []string{"parent", "child", "grandchild"} {
		rec, err := srv.store.GetAgent(id)
		if err != nil || rec == nil || rec.ArchivedAt != nil {
			t.Fatalf("%s should remain active after failed cascade: %+v %v", id, rec, err)
		}
		srv.mu.Lock()
		live := srv.agents[id]
		srv.mu.Unlock()
		if live != attached[id] || live.closing.Load() {
			t.Fatalf("%s live runtime changed on failed cascade", id)
		}
	}
	nativeCalls(t, sessions["grandchild"], []bool{true, false})
	nativeCalls(t, sessions["child"], []bool{true, false})
	nativeCalls(t, sessions["parent"], []bool{true, false})
	for id, peer := range sessions {
		if got := peer.closes(); got != 0 {
			t.Fatalf("%s closed %d times before commit", id, got)
		}
	}

	restore()
	if err := srv.archiveAgentByID(context.Background(), "parent", "archive-child-retry"); err != nil {
		t.Fatalf("cascade archive retry failed: %v", err)
	}
	for _, id := range []string{"parent", "child", "grandchild"} {
		rec, err := srv.store.GetAgent(id)
		if err != nil || rec == nil || rec.ArchivedAt == nil {
			t.Fatalf("%s not archived on retry: %+v %v", id, rec, err)
		}
	}
	nativeCalls(t, sessions["parent"], []bool{true, false, true})
	nativeCalls(t, sessions["grandchild"], []bool{true, false, true})
	nativeCalls(t, sessions["child"], []bool{true, false, true})
	if got := sessions["child"].closes(); got != 1 {
		t.Fatalf("child close calls = %d, want 1", got)
	}
	if got := sessions["grandchild"].closes(); got != 1 {
		t.Fatalf("grandchild close calls = %d, want 1", got)
	}
}

// configureControlledCodexNativeProvider installs a custom Codex-protocol provider backed by the
// existing local fixture script. Every JSON-RPC request the daemon sends to the provider is logged,
// including thread/archive and thread/unarchive, so fallback native compensation stays observable.
func configureControlledCodexNativeProvider(t *testing.T, home string) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(filepath.Join("testdata", "provider-switch-codex.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "native.log")
	statePath := filepath.Join(dir, "native.json")
	gatePath := filepath.Join(dir, "native.gate")
	config := map[string]any{
		"providers": map[string]any{
			"native": map[string]any{
				"extends": "codex",
				"command": []any{node, script, logPath, statePath, gatePath},
			},
		},
	}
	if _, err := store.New(home).SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	return logPath
}

func controlledCodexNativeCalls(t *testing.T, logPath string) []string {
	t.Helper()
	raw, err := os.ReadFile(logPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var request struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		if request.Method != "thread/archive" && request.Method != "thread/unarchive" {
			continue
		}
		calls = append(calls, request.Method+" "+request.Params["threadId"].(string))
	}
	return calls
}

func assertStrings(t *testing.T, got, want []string, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
	}
}

// blockAgentStoreReads turns the agents directory into a regular file so ListAgents fails, and
// restores it after the operation under test.
func blockAgentStoreReads(t *testing.T, home string) (func() error, func()) {
	t.Helper()
	agentsDir := filepath.Join(home, "agents")
	backup := filepath.Join(home, "agents.unreadable")
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		_ = os.Remove(agentsDir)
		if _, err := os.Stat(backup); err == nil {
			if err := os.Rename(backup, agentsDir); err != nil {
				t.Fatalf("restore agents directory: %v", err)
			}
		}
	}
	t.Cleanup(restore)
	sabotage := func() error {
		if err := os.Rename(agentsDir, backup); err != nil {
			return err
		}
		var linkErr error
		if runtime.GOOS == "windows" {
			out, err := exec.Command("cmd", "/c", "mklink", "/J", agentsDir, agentsDir).CombinedOutput()
			if err != nil {
				linkErr = errors.New(strings.TrimSpace(string(out)) + ": " + err.Error())
			}
		} else {
			linkErr = os.Symlink(agentsDir, agentsDir)
		}
		if linkErr != nil {
			_ = os.Rename(backup, agentsDir)
			return linkErr
		}
		return nil
	}
	return sabotage, restore
}

func TestWorkspaceArchiveDoesNotReclassifyCommittedAgentsOnClose(t *testing.T) {
	home := t.TempDir()
	logPath := configureControlledCodexNativeProvider(t, home)
	srv := newAgentCreateTestServerAt(t, home)
	dir := t.TempDir()
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws", Cwd: dir, DisplayName: "ws", Kind: "directory", CreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "persisted", Cwd: dir, WorkspaceID: "ws", Provider: "native",
		UpdatedAt: "2026-01-02T00:00:00Z",
		Persistence: &store.AgentPersistenceHandle{
			Provider: "native", SessionID: "thread-persisted", NativeHandle: "thread-persisted",
		},
	})
	live := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "live", Cwd: dir, WorkspaceID: "ws", Provider: "native",
		UpdatedAt: "2026-01-01T00:00:00Z",
		Persistence: &store.AgentPersistenceHandle{
			Provider: "native", SessionID: "thread-live", NativeHandle: "thread-live",
		},
	})
	liveSession := newRecordingNativeSession()
	attachRecordingSession(t, srv, live, liveSession)
	sabotage, restore := blockAgentStoreReads(t, home)
	liveSession.onClose(sabotage)

	_, archiveErr := srv.archiveWorkspaces(context.Background(), []string{"ws"}, "2026-02-01T00:00:00Z")
	if hookErr := liveSession.closeHookFailure(); hookErr != nil {
		t.Fatalf("block agent store reads: %v", hookErr)
	}
	if archiveErr != nil {
		t.Fatalf("committed workspace re-read the agent store for compensation: %v", archiveErr)
	}
	if ws, ok := srv.workspaceRecord("ws"); !ok || ws.ArchivedAt == nil || *ws.ArchivedAt != "2026-02-01T00:00:00Z" {
		t.Fatalf("missing committed workspace: %+v", ws)
	}
	nativeCalls(t, liveSession, []bool{true})
	restore()
	assertStrings(t,
		controlledCodexNativeCalls(t, logPath),
		[]string{"thread/archive thread-persisted"},
		"controlled Codex native calls",
	)
}

func TestRestoreNativeRecordDoesNotUndoReusedAgentIDRuntimeOrSession(t *testing.T) {
	for _, tc := range []struct {
		name           string
		replaceSession bool
	}{
		{"new runtime", false},
		{"new session", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			srv := newAgentCreateTestServerAt(t, home)
			oldRec := seedArchiveAgent(t, srv, store.AgentRecord{
				ID: "reused", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
			})
			oldSession := newRecordingNativeSession()
			oldMP := attachRecordingSession(t, srv, oldRec, oldSession)
			newSession := newRecordingNativeSession()
			newRec := oldRec
			newRec.Persistence = &store.AgentPersistenceHandle{
				Provider: "mock", SessionID: "new-session", NativeHandle: "new-native",
			}
			t.Cleanup(func() {
				_ = oldSession.ManagedSession.Close()
				_ = newSession.ManagedSession.Close()
			})
			var registerErr error
			oldSession.onArchive(func(_ context.Context, archived bool) error {
				if !archived {
					return nil
				}
				if tc.replaceSession {
					srv.mu.Lock()
					oldMP.session = newSession
					srv.mu.Unlock()
					return nil
				}
				_, registerErr = srv.registerAgentSession(newRec, newSession)
				return registerErr
			})
			restore := relocateAgentRecordForFailedWrite(t, home, oldRec.ID, oldRec.Cwd)

			if err := srv.archiveAgentByID(context.Background(), oldRec.ID, "archive-reused"); err == nil {
				t.Fatal("failed local archive reported success")
			}
			if registerErr != nil {
				t.Fatal(registerErr)
			}
			if calls := oldSession.archiveCalls(); len(calls) == 0 || !calls[0] {
				t.Fatalf("original runtime was not natively archived: %v", calls)
			}
			nativeCalls(t, newSession, nil)
			srv.mu.Lock()
			current := srv.agents[oldRec.ID]
			srv.mu.Unlock()
			if current == nil {
				t.Fatal("new runtime was unregistered during compensation")
			}
			restore()
		})
	}
}

func TestRestoreCompensationUsesBoundedContext(t *testing.T) {
	srv := newAgentCreateTestServerAt(t, t.TempDir())
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		Labels: map[string]string{ParentAgentIDLabel: parent.ID},
	})
	parentSession := newRecordingNativeSession()
	childSession := newRecordingNativeSession()
	attachRecordingSession(t, srv, parent, parentSession)
	attachRecordingSession(t, srv, child, childSession)
	parentSession.onArchive(func(context.Context, bool) error {
		return errors.New("native archive unavailable")
	})
	childSession.onArchive(func(ctx context.Context, archived bool) error {
		if archived {
			return nil
		}
		if _, ok := ctx.Deadline(); !ok {
			return errors.New("unbounded restore context")
		}
		return nil
	})

	err := srv.archiveAgentByID(context.Background(), parent.ID, "archive-bounded-restore")
	if err == nil || !strings.Contains(err.Error(), "native archive unavailable") {
		t.Fatalf("archive error = %v, want native archive failure", err)
	}
	if strings.Contains(err.Error(), "unbounded restore context") {
		t.Fatalf("restore compensation used an unbounded context: %v", err)
	}
	nativeCalls(t, parentSession, []bool{true})
	nativeCalls(t, childSession, []bool{true, false})
}

func TestArchiveRetryDoesNotResurrectPreviouslyArchivedParent(t *testing.T) {
	home := t.TempDir()
	logPath := configureControlledCodexNativeProvider(t, home)
	srv := newAgentCreateTestServerAt(t, home)
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "native",
		Labels: map[string]string{},
		Persistence: &store.AgentPersistenceHandle{
			Provider: "native", SessionID: "thread-parent", NativeHandle: "thread-parent",
		},
	})
	// A historical archive can have active descendants. Replaying it must not
	// touch the original native session or change its workspace Undo identity.
	if err := srv.archiveAgentByID(t.Context(), parent.ID, "original"); err != nil {
		t.Fatal(err)
	}
	original, err := srv.store.GetAgent(parent.ID)
	if err != nil || original == nil || original.ArchivedAt == nil {
		t.Fatalf("missing original archive: %+v %v", original, err)
	}
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		Labels: map[string]string{ParentAgentIDLabel: parent.ID},
	})
	childSession := newRecordingNativeSession()
	attachRecordingSession(t, srv, child, childSession)
	restoreChild := relocateAgentRecordForFailedWrite(t, home, child.ID, child.Cwd)

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "first"); err == nil {
		t.Fatal("first archive did not report child write failure")
	}
	nativeCalls(t, childSession, []bool{true, false})
	storedParent, err := srv.store.GetAgent(parent.ID)
	if err != nil || storedParent == nil || storedParent.ArchivedAt == nil {
		t.Fatalf("parent was not archived on first attempt: %+v %v", storedParent, err)
	}
	storedChild, err := srv.store.GetAgent(child.ID)
	if err != nil || storedChild == nil || storedChild.ArchivedAt != nil {
		t.Fatalf("child was archived despite write failure: %+v %v", storedChild, err)
	}
	restoreParent := relocateAgentRecordForFailedWrite(t, home, parent.ID, parent.Cwd)
	if err := srv.archiveAgentByID(context.Background(), parent.ID, "second"); err == nil {
		t.Fatal("retry archive did not report the still-blocked child write")
	}
	nativeCalls(t, childSession, []bool{true, false, true, false})
	assertStrings(t,
		controlledCodexNativeCalls(t, logPath),
		[]string{"thread/archive thread-parent"},
		"controlled Codex native calls after failed retry",
	)
	storedParent, err = srv.store.GetAgent(parent.ID)
	if err != nil || storedParent == nil || storedParent.ArchivedAt == nil {
		t.Fatalf("failed retry resurrected parent locally: %+v %v", storedParent, err)
	}
	storedChild, err = srv.store.GetAgent(child.ID)
	if err != nil || storedChild == nil || storedChild.ArchivedAt != nil {
		t.Fatalf("child was archived despite second write failure: %+v %v", storedChild, err)
	}
	restoreChild()

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "third"); err != nil {
		t.Fatalf("archive retry after repair failed: %v", err)
	}
	restoreParent()
	if saved, err := srv.store.GetAgent(parent.ID); err != nil || saved == nil || saved.ArchivedAt == nil || *saved.ArchivedAt != *original.ArchivedAt {
		t.Fatalf("historical archive stamp changed: %+v %v", saved, err)
	}
	nativeCalls(t, childSession, []bool{true, false, true, false, true})
	assertStrings(t,
		controlledCodexNativeCalls(t, logPath),
		[]string{"thread/archive thread-parent"},
		"controlled Codex native calls after retry succeeded",
	)
	if childSession.closes() != 1 {
		t.Fatalf("child close calls = %d, want 1", childSession.closes())
	}
	for _, id := range []string{parent.ID, child.ID} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt == nil {
			t.Fatalf("%s was not archived after retry: %+v %v", id, stored, err)
		}
	}
}

func TestArchiveCascadeTerminatesOnParentCycle(t *testing.T) {
	if os.Getenv("BYSPACE_ARCHIVE_CYCLE_HELPER") == "1" {
		debug.SetMaxStack(1 << 20)
		srv := newAgentCreateTestServerAt(t, t.TempDir())
		self := seedArchiveAgent(t, srv, store.AgentRecord{
			ID: "self-cycle", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
			Labels: map[string]string{ParentAgentIDLabel: "self-cycle"},
		})
		attachRecordingSession(t, srv, self, newRecordingNativeSession())
		if err := srv.archiveAgentByID(context.Background(), self.ID, "archive-self-cycle"); err != nil {
			t.Fatalf("self-cycle archive failed: %v", err)
		}
		storedSelf, err := srv.store.GetAgent(self.ID)
		if err != nil || storedSelf == nil || storedSelf.ArchivedAt == nil {
			t.Fatalf("self-cycle root was not archived: %+v %v", storedSelf, err)
		}

		a := seedArchiveAgent(t, srv, store.AgentRecord{
			ID: "cycle-a", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
			Labels: map[string]string{ParentAgentIDLabel: "cycle-b"},
		})
		b := seedArchiveAgent(t, srv, store.AgentRecord{
			ID: "cycle-b", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
			Labels: map[string]string{ParentAgentIDLabel: "cycle-a"},
		})
		attachRecordingSession(t, srv, a, newRecordingNativeSession())
		attachRecordingSession(t, srv, b, newRecordingNativeSession())
		if err := srv.archiveAgentByID(context.Background(), a.ID, "archive-two-node-cycle"); err != nil {
			t.Fatalf("two-node cycle archive failed: %v", err)
		}
		for _, id := range []string{a.ID, b.ID} {
			stored, err := srv.store.GetAgent(id)
			if err != nil || stored == nil || stored.ArchivedAt == nil {
				t.Fatalf("%s was not archived in the two-node cycle: %+v %v", id, stored, err)
			}
		}
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestArchiveCascadeTerminatesOnParentCycle$")
	cmd.Env = append(os.Environ(), "BYSPACE_ARCHIVE_CYCLE_HELPER=1")
	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("archive cycle helper timed out:\n%s", output)
	}
	if err != nil {
		t.Fatalf("archive cycle helper failed: %v\n%s", err, output)
	}
}

func TestArchiveRetryCompletesDescendantsOfArchivedChild(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	parent := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "parent", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock", Labels: map[string]string{},
	})
	child := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "child", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		Labels: map[string]string{ParentAgentIDLabel: parent.ID},
	})
	sessions := map[string]*recordingNativeSession{}
	for _, rec := range []store.AgentRecord{parent, child} {
		sessions[rec.ID] = newRecordingNativeSession()
		attachRecordingSession(t, srv, rec, sessions[rec.ID])
	}
	if err := srv.archiveAgentByID(t.Context(), parent.ID, "original"); err != nil {
		t.Fatal(err)
	}
	// Seed a live descendant of a historical archive rather than relying on a
	// failed modern commit to leave a partially archived tree.
	grandchild := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "grandchild", Cwd: t.TempDir(), WorkspaceID: "ws1", Provider: "mock",
		Labels: map[string]string{ParentAgentIDLabel: child.ID},
	})
	sessions[grandchild.ID] = newRecordingNativeSession()
	attachRecordingSession(t, srv, grandchild, sessions[grandchild.ID])
	restoreGrandchild := relocateAgentRecordForFailedWrite(t, home, grandchild.ID, grandchild.Cwd)

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "first"); err == nil {
		t.Fatal("first archive did not report grandchild write failure")
	}
	nativeCalls(t, sessions[parent.ID], []bool{true})
	nativeCalls(t, sessions[child.ID], []bool{true})
	nativeCalls(t, sessions[grandchild.ID], []bool{true, false})
	for _, id := range []string{parent.ID, child.ID} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt == nil {
			t.Fatalf("%s lost its historical archive: %+v %v", id, stored, err)
		}
	}
	storedGrandchild, err := srv.store.GetAgent(grandchild.ID)
	if err != nil || storedGrandchild == nil || storedGrandchild.ArchivedAt != nil {
		t.Fatalf("grandchild was archived despite write failure: %+v %v", storedGrandchild, err)
	}
	restoreGrandchild()

	if err := srv.archiveAgentByID(context.Background(), parent.ID, "retry"); err != nil {
		t.Fatalf("archive retry failed: %v", err)
	}
	nativeCalls(t, sessions[parent.ID], []bool{true})
	nativeCalls(t, sessions[child.ID], []bool{true})
	nativeCalls(t, sessions[grandchild.ID], []bool{true, false, true})
	for _, id := range []string{parent.ID, child.ID, grandchild.ID} {
		stored, err := srv.store.GetAgent(id)
		if err != nil || stored == nil || stored.ArchivedAt == nil {
			t.Fatalf("%s was not archived after retry: %+v %v", id, stored, err)
		}
	}
	if sessions[parent.ID].closes() != 1 || sessions[child.ID].closes() != 1 || sessions[grandchild.ID].closes() != 1 {
		t.Fatalf("close counts after retry: parent=%d child=%d grandchild=%d",
			sessions[parent.ID].closes(), sessions[child.ID].closes(), sessions[grandchild.ID].closes())
	}
}

func TestUnarchiveCompensatesFailedLocalWrite(t *testing.T) {
	home := t.TempDir()
	logPath := configureControlledCodexNativeProvider(t, home)
	srv := newAgentCreateTestServerAt(t, home)
	rec := store.AgentRecord{ID: "native-rollback", Cwd: t.TempDir(), Provider: "native", ArchivedAt: new("2026-01-01T00:00:00Z"), Persistence: &store.AgentPersistenceHandle{Provider: "native", SessionID: "thread-undo", NativeHandle: "thread-undo"}}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	restore := relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)
	defer restore()
	if _, err := srv.unarchiveAgent(t.Context(), rec.ID); err == nil {
		t.Fatal("unarchive succeeded after failed local write")
	}
	assertStrings(t, controlledCodexNativeCalls(t, logPath), []string{"thread/unarchive thread-undo", "thread/archive thread-undo"}, "native rollback")
}

func TestUnarchiveRejectsDisabledProviderWithoutNativeHandle(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"pi": map[string]any{"enabled": false}}}); err != nil {
		t.Fatal(err)
	}
	rec := store.AgentRecord{ID: "disabled-agent", Provider: "pi", Cwd: t.TempDir(), ArchivedAt: new("2026-01-01T00:00:00Z")}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.unarchiveAgent(t.Context(), rec.ID); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected disabled provider error, got %v", err)
	}
	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil || stored == nil || stored.ArchivedAt == nil {
		t.Fatalf("disabled agent should remain archived: %+v, %v", stored, err)
	}
}
