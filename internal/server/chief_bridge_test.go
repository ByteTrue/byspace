package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefBridgeEnsureMainAgentCreatesDedicatedSession(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := newChiefBridge(srv)
	ws, err := bridge.homeWorkspace()
	if err != nil {
		t.Fatalf("load Home workspace: %v", err)
	}
	if ws == nil {
		t.Fatal("expected a Home workspace")
	}

	title := "Previous Chief session"
	previous := store.AgentRecord{
		ID: "previous-chief-session", Provider: "pi", Cwd: ws.Cwd, WorkspaceID: ws.WorkspaceID,
		Title: &title, Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: "previous"}, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(previous); err != nil {
		t.Fatal(err)
	}

	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if main == nil {
		t.Fatal("expected a Chief main session")
	}
	if main.ID == "" {
		t.Fatal("expected a Chief main session ID")
	}
	if main.ID == previous.ID {
		t.Fatalf("reused previous session %q as Chief main", previous.ID)
	}
	if !agentlabels.IsChiefMainSession(main.Labels) {
		t.Fatalf("expected Chief main session label, got %v", main.Labels)
	}
	got, err := srv.store.GetAgent(previous.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatalf("previous session %q disappeared", previous.ID)
	}
	if !reflect.DeepEqual(*got, previous) {
		t.Fatalf("previous session changed: got %+v, want %+v", got, previous)
	}

	reusedMain, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if reusedMain == nil {
		t.Fatal("expected a Chief main session on second call")
	}
	if reusedMain.ID != main.ID {
		t.Fatalf("got main session %q on second call, want %q", reusedMain.ID, main.ID)
	}
}

func TestChiefBridgeEnsureMainAgentConcurrent(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := srv.chief
	if existing := bridge.findExistingMainAgent(); existing != nil {
		t.Fatalf("expected no existing Chief main session, got %q", existing.ID)
	}

	const callers = 16
	type result struct {
		record *store.AgentRecord
		err    error
	}
	ready := make(chan struct{}, callers)
	start := make(chan struct{})
	results := make(chan result, callers)
	for range callers {
		go func() {
			ready <- struct{}{}
			<-start
			rec, err := bridge.EnsureMainAgent()
			results <- result{record: rec, err: err}
		}()
	}
	for range callers {
		<-ready
	}
	close(start)

	var mainID string
	for range callers {
		got := <-results
		if got.err != nil {
			t.Errorf("EnsureMainAgent: %v", got.err)
			continue
		}
		if got.record == nil {
			t.Error("expected a Chief main session")
			continue
		}
		if got.record.ID == "" {
			t.Error("expected a Chief main session ID")
			continue
		}
		if mainID == "" {
			mainID = got.record.ID
		}
		if got.record.ID != mainID {
			t.Errorf("concurrent caller got main session %q, want %q", got.record.ID, mainID)
		}
	}

	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	var mainIDs []string
	for _, rec := range agents {
		if agentlabels.IsChiefMainSession(rec.Labels) {
			mainIDs = append(mainIDs, rec.ID)
		}
	}
	if len(mainIDs) != 1 {
		t.Fatalf("expected one persisted Chief main session, got %v", mainIDs)
	}
	if mainIDs[0] != mainID {
		t.Fatalf("persisted main session is %q, callers got %q", mainIDs[0], mainID)
	}
}

func TestChiefBridgeEnsureMainAgentReusesSessionDuringBroadcast(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	broadcastStarted := make(chan struct{}, 1)
	resumeBroadcast := make(chan struct{})
	sink := &recordingSink{onText: func(string) {
		select {
		case broadcastStarted <- struct{}{}:
			<-resumeBroadcast
		default:
		}
	}}
	srv.mu.Lock()
	srv.clients[sink] = true
	srv.mu.Unlock()

	created := make(chan error, 1)
	go func() {
		_, err := srv.chief.EnsureMainAgent()
		created <- err
	}()
	defer func() {
		close(resumeBroadcast)
		if err := <-created; err != nil {
			t.Errorf("create main session: %v", err)
		}
	}()

	select {
	case <-broadcastStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("main session broadcast did not start")
	}

	reused := make(chan error, 1)
	go func() {
		_, err := srv.chief.EnsureMainAgent()
		reused <- err
	}()
	select {
	case err := <-reused:
		if err != nil {
			t.Fatalf("reuse main session: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("main session resolution waited for the broadcast")
	}
}

func TestChiefBridgeEnsureMainAgentAndProtection(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	st := srv.store

	srv.chief = newChiefBridge(srv)
	srv.chief.Start()
	defer srv.chief.Close()

	mainRec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatalf("EnsureMainAgent failed: %v", err)
	}
	if mainRec == nil || mainRec.ID == "" {
		t.Fatal("expected non-empty main agent record")
	}

	rec, err := st.GetAgent(mainRec.ID)
	if err != nil || rec == nil {
		t.Fatalf("GetAgent(%q) failed: %v", mainRec.ID, err)
	}
	if !agentlabels.IsChiefMainSession(rec.Labels) {
		t.Fatalf("expected IsChiefMainSession=true, labels=%v", rec.Labels)
	}
	if _, present := rec.Labels["byspace.agent-role"]; present {
		t.Fatalf("Home workspace owns Chief identity; role label must not be written: %v", rec.Labels)
	}
	// Legacy role labels are not part of Chief identity. Record journal prompts from the Home
	// workspace even when the caller's snapshot predates the old label being stamped.
	delete(rec.Labels, "byspace.agent-role")

	wsDir := filepath.Join(srv.homeDir, "chief")
	if _, err := os.Stat(filepath.Join(wsDir, "SOUL.md")); err != nil {
		t.Fatalf("expected SOUL.md in chief workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "AGENTS.md")); err != nil {
		t.Fatalf("expected AGENTS.md in chief workspace: %v", err)
	}

	// Verify handleArchiveAgent rejects archiving the permanent main session
	sink := &recordingSink{}
	rawReq, _ := json.Marshal(map[string]any{
		"requestId": "req_archive_main",
		"agentId":   mainRec.ID,
		"archived":  true,
	})
	srv.handleArchiveAgent(context.Background(), sink, rawReq)
	afterRec, _ := st.GetAgent(mainRec.ID)
	if afterRec.ArchivedAt != nil {
		t.Fatal("expected main session not to be archived")
	}
	msgs := decodeRecordedMessages(t, sink)
	if len(msgs) == 0 {
		t.Fatal("expected archive_agent_response")
	}

	// Verify OnWebPromptSubmitted records user prompt in memory/.journal.jsonl without a role label.
	srv.chief.OnWebPromptSubmitted(*rec, "Hello Chief from Web UI")
	journalData, err := os.ReadFile(filepath.Join(wsDir, "memory", ".journal.jsonl"))
	if err != nil {
		t.Fatalf("expected memory/.journal.jsonl to exist: %v", err)
	}
	if !os.IsNotExist(err) && len(journalData) == 0 {
		t.Fatal("expected non-empty memory journal after OnWebPromptSubmitted")
	}
}
