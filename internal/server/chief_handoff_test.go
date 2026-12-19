package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

type handoffTestSession struct {
	*idleStubSession
	stateMu             sync.Mutex
	state               *sdk.SessionState
	summary             string
	compactInstructions []string
	seeded              []string
}

func (s *handoffTestSession) GetState(context.Context) (*sdk.SessionState, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.state == nil {
		return &sdk.SessionState{}, nil
	}
	copyState := *s.state
	return &copyState, nil
}

func (s *handoffTestSession) CompactWithSummary(_ context.Context, instructions string) (string, error) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.compactInstructions = append(s.compactInstructions, instructions)
	return s.summary, nil
}

func (s *handoffTestSession) SeedContext(_ context.Context, text string) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.seeded = append(s.seeded, text)
	return nil
}

func (s *handoffTestSession) LastCompactionSummary() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.summary
}

func (s *handoffTestSession) seededContext() []string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return append([]string(nil), s.seeded...)
}

func writeHandoffPiFile(t *testing.T, path, cwd string, texts ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	rows := []string{`{"type":"session","version":3,"id":"sess-old","cwd":` + string(mustJSONServer(t, cwd)) + `,"timestamp":"2026-12-19T00:00:00Z"}`}
	parent := ""
	for i, text := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		id := "h" + string(rune('a'+i))
		row := map[string]any{
			"type": "message", "id": id, "parentId": parent, "timestamp": "2026-12-19T00:00:0" + string(rune('1'+i)) + "Z",
			"message": map[string]any{"role": role, "content": []map[string]any{{"type": "text", "text": text}}},
		}
		if parent == "" {
			row["parentId"] = nil
		}
		encoded, _ := json.Marshal(row)
		rows = append(rows, string(encoded))
		parent = id
	}
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type handoffFixture struct {
	srv        *Server
	bridge     *chiefBridge
	rec        store.AgentRecord
	oldSession *handoffTestSession
	newPath    string
	newID      string
	mu         sync.Mutex
	sessions   []*handoffTestSession
}

func newHandoffFixture(t *testing.T) *handoffFixture {
	t.Helper()
	srv, err := New(Options{HomeDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(t.TempDir(), "old-session.jsonl")
	writeHandoffPiFile(t, oldPath, rec.Cwd, "We chose Postgres for the ledger", "Noted; Postgres it is")
	newPath := filepath.Join(t.TempDir(), "new-session.jsonl")
	if err := os.WriteFile(newPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	updated := *rec
	updated.Persistence = &store.AgentPersistenceHandle{Provider: "pi", SessionID: "old-id", NativeHandle: oldPath}
	if err := srv.store.UpsertAgent(updated); err != nil {
		t.Fatal(err)
	}
	f := &handoffFixture{srv: srv, bridge: srv.chief, rec: updated, newPath: newPath, newID: "new-id"}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		sess := &handoffTestSession{idleStubSession: &idleStubSession{status: "idle"}, summary: "native Pi compaction summary"}
		if cfg.SessionHandle == "" || cfg.SessionHandle == f.newPath {
			sess.state = &sdk.SessionState{SessionID: f.newID, SessionFile: f.newPath}
		} else {
			sess.state = &sdk.SessionState{SessionID: "old-id", SessionFile: oldPath}
		}
		f.sessions = append(f.sessions, sess)
		if f.oldSession == nil {
			// The first session is the one bound to the old transcript; startOrGetPiAgent
			// seeds its timeline from that file after start.
			f.oldSession = sess
		}
		return sess, nil
	}
	if _, err := srv.ensureAgentLoaded(rec.ID); err != nil {
		t.Fatal(err)
	}
	if f.oldSession == nil {
		t.Fatal("old runtime did not start")
	}
	return f
}

func (f *handoffFixture) sessionsSnapshot() []*handoffTestSession {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*handoffTestSession(nil), f.sessions...)
}

func waitForCommittedHandoffArchive(t *testing.T, workspace string) {
	t.Helper()
	path := chief.ArchivePositionPath(workspace)
	waitForCondition(t, 10*time.Second, func() bool {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		var payload struct {
			Committed map[string]int             `json:"committed"`
			Pending   map[string]json.RawMessage `json:"pending"`
		}
		if json.Unmarshal(raw, &payload) != nil {
			return false
		}
		return len(payload.Committed) > 0 && len(payload.Pending) == 0
	}, "handoff archive position committed")
}

func TestChiefManualHandoffRotatesSameAgentAndInjectsSummary(t *testing.T) {
	f := newHandoffFixture(t)
	client := &recordingSink{}
	f.srv.mu.Lock()
	f.srv.connections[client] = true
	f.srv.mu.Unlock()
	defer func() {
		f.srv.mu.Lock()
		delete(f.srv.connections, client)
		f.srv.mu.Unlock()
	}()
	archivePrompts := make(chan string, 2)
	f.bridge.archiveRunner = func(prompt string) (string, error) {
		archivePrompts <- prompt
		return "[durable] the ledger uses Postgres", nil
	}
	oldBytes, err := os.ReadFile(f.oldSession.state.SessionFile)
	if err != nil {
		t.Fatal(err)
	}

	result, err := f.bridge.HandoffSession(context.Background(), chief.MainSessionKey, "focus on ledger decisions")
	if err != nil {
		t.Fatalf("handoff failed: %v", err)
	}
	if result.AgentID != f.rec.ID || result.PreviousSessionFile != f.oldSession.state.SessionFile || result.NewSessionFile != f.newPath {
		t.Fatalf("handoff result = %+v", result)
	}
	if len(f.oldSession.compactInstructions) != 1 || f.oldSession.compactInstructions[0] != "focus on ledger decisions" {
		t.Fatalf("compact instructions = %v", f.oldSession.compactInstructions)
	}
	sessions := f.sessionsSnapshot()
	if len(sessions) != 2 {
		t.Fatalf("sessions started = %d, want old + new", len(sessions))
	}
	newSession := sessions[1]
	seeded := newSession.seededContext()
	if len(seeded) != 1 {
		t.Fatalf("seeded context = %v", seeded)
	}
	for _, want := range []string{"native Pi compaction summary", "Do not greet the user", "We chose Postgres for the ledger", "Noted; Postgres it is"} {
		if !strings.Contains(seeded[0], want) {
			t.Fatalf("handoff prompt missing %q:\n%s", want, seeded[0])
		}
	}
	updated, err := f.srv.store.GetAgent(f.rec.ID)
	if err != nil || updated == nil {
		t.Fatal(err)
	}
	if updated.Persistence == nil || stringifyHandle(updated.Persistence.NativeHandle) != f.newPath || updated.Persistence.SessionID != f.newID {
		t.Fatalf("updated persistence = %+v", updated.Persistence)
	}
	if updated.ArchivedAt != nil || !agentlabels.IsChiefMainSession(updated.Labels) || updated.Labels[agentlabels.ChiefSessionKeyLabel] != chief.MainSessionKey {
		t.Fatalf("agent identity changed across handoff: %+v", updated)
	}
	agents, _ := f.srv.store.ListAgents()
	if len(agents) != 1 {
		t.Fatalf("handoff created another agent record: %+v", agents)
	}
	if f.oldSession.closeCount() != 1 {
		t.Fatalf("old runtime closes = %d, want 1", f.oldSession.closeCount())
	}
	after, err := os.ReadFile(f.oldSession.state.SessionFile)
	if err != nil || string(after) != string(oldBytes) {
		t.Fatalf("old raw transcript was not preserved: %v", err)
	}
	client.mu.Lock()
	frames := append([]string(nil), client.texts...)
	client.mu.Unlock()
	replacementSeen := false
	for _, frame := range frames {
		if strings.Contains(frame, `"agent.timeline.replacement"`) && strings.Contains(frame, f.rec.ID) {
			replacementSeen = true
		}
	}
	if !replacementSeen {
		t.Fatalf("handoff did not broadcast timeline replacement: %v", frames)
	}

	logRaw, err := os.ReadFile(filepath.Join(f.bridge.workspaceDir(), "memory", "handoffs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var entry chiefHandoffLogEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(logRaw))), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.AgentID != f.rec.ID || entry.Trigger != "manual" || entry.PreviousSessionFile != f.oldSession.state.SessionFile || entry.NewSessionFile != f.newPath {
		t.Fatalf("handoff log = %+v", entry)
	}
	select {
	case prompt := <-archivePrompts:
		if !strings.Contains(prompt, "We chose Postgres for the ledger") {
			t.Fatalf("archive prompt missing old transcript:\n%s", prompt)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("manual handoff did not archive a checkpoint in the background")
	}
	waitForJournalEntries(t, f.bridge.workspaceDir(), 1)
	waitForCommittedHandoffArchive(t, f.bridge.workspaceDir())
}

func TestChiefHandoffRejectsRunningTurnAndAdmittedPrompt(t *testing.T) {
	f := newHandoffFixture(t)
	f.oldSession.mu.Lock()
	f.oldSession.status = "running"
	f.oldSession.mu.Unlock()
	if _, err := f.bridge.HandoffSession(context.Background(), chief.MainSessionKey, ""); err == nil || !strings.Contains(err.Error(), "stop the running turn") {
		t.Fatalf("running handoff error = %v", err)
	}
	f.oldSession.mu.Lock()
	f.oldSession.status = "idle"
	f.oldSession.mu.Unlock()
	f.srv.mu.Lock()
	f.srv.agents[f.rec.ID].admittedPrompts = 1
	f.srv.mu.Unlock()
	if _, err := f.bridge.HandoffSession(context.Background(), chief.MainSessionKey, ""); err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatalf("admitted-prompt handoff error = %v", err)
	}
	if sessions := f.sessionsSnapshot(); len(sessions) != 1 {
		t.Fatalf("rejected handoff started another runtime: %d", len(sessions))
	}
	updated, _ := f.srv.store.GetAgent(f.rec.ID)
	if updated == nil || updated.Persistence == nil || stringifyHandle(updated.Persistence.NativeHandle) != f.oldSession.state.SessionFile {
		t.Fatalf("rejected handoff changed persistence: %+v", updated)
	}
}

func TestChiefAutomaticHandoffAfterCompactionTurnCompletes(t *testing.T) {
	f := newHandoffFixture(t)
	archivePrompts := make(chan string, 2)
	f.bridge.archiveRunner = func(prompt string) (string, error) {
		archivePrompts <- prompt
		return "[durable] automatic compaction checkpoint", nil
	}
	f.oldSession.stateMu.Lock()
	f.oldSession.summary = "automatic compaction summary"
	f.oldSession.stateMu.Unlock()
	f.bridge.OnAgentStreamItem(f.rec, sdk.TimelineItem{Type: "compaction", Status: "completed", Trigger: "auto", CompactionReason: "threshold"})
	f.bridge.OnAgentTurnCompleted(f.rec, "done")

	deadline := time.Now().Add(5 * time.Second)
	for {
		updated, _ := f.srv.store.GetAgent(f.rec.ID)
		if updated != nil && updated.Persistence != nil && stringifyHandle(updated.Persistence.NativeHandle) == f.newPath {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("automatic handoff did not rotate the session")
		}
		time.Sleep(20 * time.Millisecond)
	}
	sessions := f.sessionsSnapshot()
	if len(sessions) != 2 || len(sessions[1].seededContext()) != 1 || !strings.Contains(sessions[1].seededContext()[0], "automatic compaction summary") {
		t.Fatalf("automatic handoff new session = %+v", sessions)
	}
	logRaw, err := os.ReadFile(filepath.Join(f.bridge.workspaceDir(), "memory", "handoffs.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logRaw), `"trigger":"compaction"`) {
		t.Fatalf("automatic handoff log = %s", logRaw)
	}
	select {
	case prompt := <-archivePrompts:
		if !strings.Contains(prompt, "We chose Postgres for the ledger") {
			t.Fatalf("automatic handoff archive prompt missing old transcript:\n%s", prompt)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("automatic handoff did not archive a checkpoint of the old transcript")
	}
	waitForJournalEntries(t, f.bridge.workspaceDir(), 1)
	waitForCommittedHandoffArchive(t, f.bridge.workspaceDir())
}

func TestChiefTelegramHandoffCommand(t *testing.T) {
	f := newHandoffFixture(t)
	archivePrompts := make(chan string, 1)
	f.bridge.archiveRunner = func(prompt string) (string, error) {
		archivePrompts <- prompt
		return "[durable] manual handoff checkpoint", nil
	}
	platform := &fakeChiefCommandPlatform{}
	msg := &chief.TelegramMessage{SessionKey: chief.MainSessionKey, ReplyCtx: chief.TelegramReplyContext{ChatID: 1}}
	if !f.bridge.handleTelegramCommand(platform, msg, "/handoff keep it brief") {
		t.Fatal("/handoff was not handled")
	}
	if !strings.Contains(platform.lastReply(), "已换代到新会话") {
		t.Fatalf("telegram handoff reply = %q", platform.lastReply())
	}
	if len(f.oldSession.compactInstructions) != 1 || f.oldSession.compactInstructions[0] != "keep it brief" {
		t.Fatalf("telegram handoff instructions = %v", f.oldSession.compactInstructions)
	}
	select {
	case <-archivePrompts:
	case <-time.After(3 * time.Second):
		t.Fatal("telegram handoff did not start the old-transcript checkpoint")
	}
	waitForJournalEntries(t, f.bridge.workspaceDir(), 1)
	waitForCommittedHandoffArchive(t, f.bridge.workspaceDir())
}

func TestChiefHandoffSuppressesCompactionFromItsOwnSummary(t *testing.T) {
	f := newHandoffFixture(t)
	f.oldSession.stateMu.Lock()
	f.oldSession.summary = "manual compaction summary"
	f.oldSession.stateMu.Unlock()
	f.bridge.setHandoffSuppressed(f.rec.ID, true)
	f.bridge.maybeScheduleHandoffAfterCompaction(f.rec)
	if summary, ok := f.bridge.takePendingHandoff(f.rec.ID); ok {
		t.Fatalf("suppressed compaction scheduled a handoff: %q", summary)
	}
}

func TestChiefHandoffLogFailureRollsBackRuntimeAndHandle(t *testing.T) {
	f := newHandoffFixture(t)
	f.bridge.archiveRunner = func(string) (string, error) { return chief.NothingCheckpoint, nil }
	logPath := filepath.Join(f.bridge.workspaceDir(), "memory", "handoffs.jsonl")
	if err := os.MkdirAll(logPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.bridge.HandoffSession(context.Background(), chief.MainSessionKey, ""); err == nil || !strings.Contains(err.Error(), "write handoff log") {
		t.Fatalf("handoff log failure error = %v", err)
	}
	updated, err := f.srv.store.GetAgent(f.rec.ID)
	if err != nil || updated == nil || updated.Persistence == nil {
		t.Fatalf("agent record unavailable: %+v %v", updated, err)
	}
	if stringifyHandle(updated.Persistence.NativeHandle) != f.oldSession.state.SessionFile {
		t.Fatalf("handoff log failure left the stored handle changed: %+v", updated.Persistence)
	}
	f.srv.mu.Lock()
	registered := f.srv.agents[f.rec.ID]
	f.srv.mu.Unlock()
	if registered == nil || registered.session == nil {
		t.Fatal("handoff log failure did not restore an old runtime")
	}
	state, _ := registered.session.GetState(context.Background())
	if state == nil || state.SessionFile != f.oldSession.state.SessionFile {
		t.Fatalf("restored runtime is not the old session: %+v", state)
	}
}

func TestChiefHandoffRejectsReusedSessionFileWithoutChangingStore(t *testing.T) {
	f := newHandoffFixture(t)
	f.bridge.archiveRunner = func(string) (string, error) { return chief.NothingCheckpoint, nil }
	f.newPath = f.oldSession.state.SessionFile
	if _, err := f.bridge.HandoffSession(context.Background(), chief.MainSessionKey, ""); err == nil || !strings.Contains(err.Error(), "distinct session file") {
		t.Fatalf("reused session file error = %v", err)
	}
	updated, err := f.srv.store.GetAgent(f.rec.ID)
	if err != nil || updated == nil || updated.Persistence == nil {
		t.Fatalf("agent record unavailable: %+v %v", updated, err)
	}
	if stringifyHandle(updated.Persistence.NativeHandle) != f.oldSession.state.SessionFile {
		t.Fatalf("reused session check changed the stored handle: %+v", updated.Persistence)
	}
}
