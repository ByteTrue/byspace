package server

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

// recordingNativeSession is a controlled provider runtime that records the native
// archive transitions requested by the server and can deliver callbacks after a close.
type recordingNativeSession struct {
	providers.ManagedSession
	mu          sync.Mutex
	archiveCall []bool
	closeCount  int
	archiveErr  func(bool) error
	callback    func(map[string]any)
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

func (s *recordingNativeSession) ArchiveNative(_ context.Context, archived bool) error {
	s.mu.Lock()
	s.archiveCall = append(s.archiveCall, archived)
	fail := s.archiveErr
	s.mu.Unlock()
	if fail != nil {
		return fail(archived)
	}
	return nil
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
	s.mu.Unlock()
	return s.ManagedSession.Close()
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

func attachRecordingSession(t *testing.T, srv *Server, rec store.AgentRecord, session *recordingNativeSession) *managedPi {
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
		"type": "close_items_request", "requestId": "close", "agentIds": []string{"root"}, "terminalIds": []string{},
	})
	srv.handleAgentParityOps(context.Background(), respSink, "close_items_request", raw)
	response := decodeLastSessionPayload(t, respSink, "close_items_response")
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
		"type": "close_items_request", "requestId": "close-failed", "agentIds": []string{"root"}, "terminalIds": []string{},
	})
	srv.handleAgentParityOps(context.Background(), sink, "close_items_request", raw)
	response := decodeLastSessionPayload(t, sink, "close_items_response")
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
		"type": "close_items_request", "requestId": "close-retry", "agentIds": []string{"root"}, "terminalIds": []string{},
	})
	srv.handleAgentParityOps(context.Background(), retrySink, "close_items_request", retryRaw)
	retryResponse := decodeLastSessionPayload(t, retrySink, "close_items_response")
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

	if err := srv.cascadeArchiveChildren(parent.ID); err == nil {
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
	if err := srv.cascadeArchiveChildren(parent.ID); err != nil {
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

func TestProjectRemoveCompensatesNativeOnAgentWriteFailure(t *testing.T) {
	home := t.TempDir()
	srv := newAgentCreateTestServerAt(t, home)
	dir := t.TempDir()
	if err := srv.store.UpsertProject(store.ProjectRecord{ProjectID: "project-1", RootPath: dir, DisplayName: "project"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertWorkspace(store.WorkspaceRecord{
		WorkspaceID: "ws", ProjectID: "project-1", Cwd: dir, DisplayName: "ws", Kind: "directory", CreatedAt: "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	rec := seedArchiveAgent(t, srv, store.AgentRecord{
		ID: "agent", Cwd: dir, WorkspaceID: "ws", Provider: "mock", Labels: map[string]string{},
	})
	session := newRecordingNativeSession()
	mp := attachRecordingSession(t, srv, rec, session)
	restore := relocateAgentRecordForFailedWrite(t, home, rec.ID, rec.Cwd)

	sink := &recordingSink{}
	raw := request(t, map[string]any{"requestId": "remove", "projectId": "project-1"})
	srv.handleProjectRemove(context.Background(), sink, raw)
	response := decodeLastSessionPayload(t, sink, "project.remove.response")
	if response["error"] == nil {
		t.Fatalf("project removal hid the agent persistence failure: %v", response)
	}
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
	restore()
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
	attached := map[string]*managedPi{}
	for i := range records {
		records[i] = seedArchiveAgent(t, srv, records[i])
		sessions[records[i].ID] = newRecordingNativeSession()
		attached[records[i].ID] = attachRecordingSession(t, srv, records[i], sessions[records[i].ID])
	}
	restore := relocateAgentRecordForFailedWrite(t, home, "child", records[1].Cwd)

	if err := srv.archiveAgentByID(context.Background(), "parent", "archive-child-failed"); err == nil {
		t.Fatal("cascade archive failure reported success")
	}
	if rec, err := srv.store.GetAgent("parent"); err != nil || rec == nil || rec.ArchivedAt == nil {
		t.Fatalf("parent archive was not persisted: %+v %v", rec, err)
	}
	for _, id := range []string{"child", "grandchild"} {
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
	nativeCalls(t, sessions["parent"], []bool{true})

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
	nativeCalls(t, sessions["grandchild"], []bool{true, false, true})
	nativeCalls(t, sessions["child"], []bool{true, false, true})
	if got := sessions["child"].closes(); got != 1 {
		t.Fatalf("child close calls = %d, want 1", got)
	}
	if got := sessions["grandchild"].closes(); got != 1 {
		t.Fatalf("grandchild close calls = %d, want 1", got)
	}
}
