package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefBridgeEnsureMainAgentCreatesDedicatedSession(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := newChiefBridge(srv)
	ws, err := bridge.homeWorkspace()
	if err != nil || ws == nil {
		t.Fatalf("load Home workspace: %v", err)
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
	if main == nil || main.ID == "" {
		t.Fatal("expected a Chief main session with an ID")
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
	if got == nil || !reflect.DeepEqual(*got, previous) {
		t.Fatalf("previous session changed: got %+v, want %+v", got, previous)
	}

	again, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != main.ID {
		t.Fatalf("got main session %q on second call, want %q", again.ID, main.ID)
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
