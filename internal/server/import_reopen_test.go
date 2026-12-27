package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func decodeSinkStatus(t *testing.T, text string) map[string]any {
	t.Helper()
	var envelope struct {
		Type    string `json:"type"`
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		t.Fatalf("sink frame is not JSON: %v (%s)", err, text)
	}
	if envelope.Type != "session" || !strings.HasPrefix(envelope.Message.Type, "agent.") || !strings.HasSuffix(envelope.Message.Type, ".response") {
		t.Fatalf("sink frame = %s", text)
	}
	return envelope.Message.Payload
}

func TestImportedProviderHandlesExcludesArchived(t *testing.T) {
	srv := newCleanTestServer(t)
	archivedAt := "2026-12-19T00:00:00Z"
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_archived", Provider: "pi", Cwd: "/tmp", LastStatus: "closed", ArchivedAt: &archivedAt,
		Persistence: &store.AgentPersistenceHandle{Provider: "pi", SessionID: "/sessions/abc.jsonl", NativeHandle: "/sessions/abc.jsonl"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_active", Provider: "pi", Cwd: "/tmp", LastStatus: "idle",
		Persistence: &store.AgentPersistenceHandle{Provider: "pi", SessionID: "/sessions/def.jsonl"},
	}); err != nil {
		t.Fatal(err)
	}
	handles, err := srv.importedProviderHandles()
	if err != nil {
		t.Fatal(err)
	}
	if handles["pi:/sessions/abc.jsonl"] {
		t.Fatalf("archived session must stay importable/reopenable: %v", handles)
	}
	if !handles["pi:/sessions/def.jsonl"] {
		t.Fatalf("active session must stay filtered: %v", handles)
	}
}

func TestImportReopensArchivedProviderSession(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newStubFactoryTestServer(t, "pi", "")
	workDir := t.TempDir()
	sessionFile := filepath.Join(workDir, "session.jsonl")
	if err := os.WriteFile(sessionFile, []byte(`{"type":"session","version":3,"id":"sess-1","cwd":`+string(mustJSONServer(t, workDir))+`,"timestamp":"2026-12-19T00:00:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	archivedAt := "2026-12-19T01:00:00Z"
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt-owned", Provider: "pi", Cwd: workDir, LastStatus: "closed", ArchivedAt: &archivedAt,
		Persistence: &store.AgentPersistenceHandle{Provider: "pi", SessionID: sessionFile, NativeHandle: sessionFile},
	}); err != nil {
		t.Fatal(err)
	}

	req, _ := json.Marshal(map[string]any{
		"type": "agent.import.request", "requestId": "import-reopen",
		"provider": "pi", "providerHandleId": sessionFile, "cwd": workDir,
	})
	sink := &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, req)
	if len(sink.texts) == 0 {
		t.Fatal("import produced no response")
	}
	payload := decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if payload["status"] != "agent_resumed" || payload["agentId"] != "agt-owned" {
		t.Fatalf("reopen response = %+v", payload)
	}
	reopened, err := srv.store.GetAgent("agt-owned")
	if err != nil || reopened == nil || reopened.ArchivedAt != nil {
		t.Fatalf("archived owner was not unarchived: %+v, %v", reopened, err)
	}
	agents, _ := srv.store.ListAgents()
	if len(agents) != 1 {
		t.Fatalf("reopen created a duplicate agent: %+v", agents)
	}

	sink = &recordingSink{}
	srv.handleImportAgent(context.Background(), sink, req)
	payload = decodeSinkStatus(t, sink.texts[len(sink.texts)-1])
	if payload["status"] != "agent_create_failed" || !strings.Contains(stringField(payload, "error"), "already imported") {
		t.Fatalf("active duplicate response = %+v", payload)
	}
}
