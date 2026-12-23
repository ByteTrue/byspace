package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

// An already-imported session must not appear in the picker again: the row would fail or silently
// duplicate when clicked, and the count tells the user the list is filtered rather than short.
func TestImportedProviderHandles(t *testing.T) {
	srv := newCleanTestServer(t)

	// Nothing imported yet.
	handles, err := srv.importedProviderHandles()
	if err != nil {
		t.Fatal(err)
	}
	if len(handles) != 0 {
		t.Fatalf("handles = %v", handles)
	}

	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_imported", Provider: "pi", Cwd: "/tmp", LastStatus: "idle",
		Persistence: &store.AgentPersistenceHandle{Provider: "pi", SessionID: "/sessions/abc.jsonl"},
	}); err != nil {
		t.Fatal(err)
	}

	handles, err = srv.importedProviderHandles()
	if err != nil {
		t.Fatal(err)
	}
	if !handles["pi:/sessions/abc.jsonl"] {
		t.Fatalf("an imported session is not recorded: %v", handles)
	}
}

func TestFetchRecentProviderSessionsExcludesSubagentsAndMetadataHelpers(t *testing.T) {
	tmp := t.TempDir()
	fakeHome := filepath.Join(tmp, "userhome")
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(fakeHome, ".claude"))
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")

	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	encodedWorkDir, err := json.Marshal(workDir)
	if err != nil {
		t.Fatal(err)
	}

	writeLines := func(path string, lines ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Claude: 1 already-imported session (newest), 1 unimported root session, 1 subagent sidecar, 1 metadata helper.
	claudeProj := filepath.Join(fakeHome, ".claude", "projects", "proj-a")
	importedClaudeID := "11111111-1111-4111-8111-111111111111"
	rootClaudeID := "22222222-2222-4222-8222-222222222222"
	metaClaudeID := "33333333-3333-4333-8333-333333333333"
	writeLines(filepath.Join(claudeProj, rootClaudeID+".jsonl"),
		`{"type":"user","isSidechain":false,"sessionId":"`+rootClaudeID+`","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T01:00:00Z","message":{"role":"user","content":"Root Claude session"}}`,
	)
	writeLines(filepath.Join(claudeProj, metaClaudeID+".jsonl"),
		`{"type":"user","isSidechain":false,"sessionId":"`+metaClaudeID+`","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T01:01:00Z","message":{"role":"user","content":"Generate metadata for a coding agent based on the user prompt.\n\nhello"}}`,
	)
	writeLines(filepath.Join(claudeProj, rootClaudeID, "subagents", "agent-sub1.jsonl"),
		`{"type":"user","isSidechain":true,"agentId":"sub1","sessionId":"`+rootClaudeID+`","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T01:02:00Z","message":{"role":"user","content":"Claude subagent task"}}`,
	)
	// Make the already-imported Claude session newest so limit=1 tests imported-headroom scanning.
	now := time.Now()
	importedClaudePath := filepath.Join(claudeProj, importedClaudeID+".jsonl")
	writeLines(importedClaudePath,
		`{"type":"user","isSidechain":false,"sessionId":"`+importedClaudeID+`","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T01:03:00Z","message":{"role":"user","content":"Imported Claude session"}}`,
	)
	_ = os.Chtimes(filepath.Join(claudeProj, rootClaudeID+".jsonl"), now.Add(-3*time.Minute), now.Add(-3*time.Minute))
	_ = os.Chtimes(filepath.Join(claudeProj, metaClaudeID+".jsonl"), now.Add(-2*time.Minute), now.Add(-2*time.Minute))
	_ = os.Chtimes(importedClaudePath, now.Add(-1*time.Minute), now.Add(-1*time.Minute))

	// Pi: 1 root session, 1 user /fork, 1 sub_* subagent, 1 metadata helper.
	piAgentDir := filepath.Join(fakeHome, ".pi", "agent")
	piSessDir := filepath.Join(piAgentDir, "sessions", "proj-a")
	piRoot := filepath.Join(piSessDir, "2026-12-17T01-00-00-000Z_01a20000-0000-7000-8000-000000000001.jsonl")
	writeLines(piRoot,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000001","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T01:00:00Z"}`,
		`{"type":"message","id":"p1","timestamp":"2026-12-17T01:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Root Pi session"}]}}`,
	)
	piFork := filepath.Join(piSessDir, "2026-12-17T01-05-00-000Z_01a20000-0000-7000-8000-000000000002.jsonl")
	writeLines(piFork,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000002","cwd":`+string(encodedWorkDir)+`,"parentSession":`+string(mustJSONServer(t, piRoot))+`,"timestamp":"2026-12-17T01:05:00Z"}`,
		`{"type":"message","id":"p2","timestamp":"2026-12-17T01:05:01Z","message":{"role":"user","content":[{"type":"text","text":"User fork Pi session"}]}}`,
	)
	piSub := filepath.Join(piSessDir, "2026-12-17T02-00-00-000Z_sub_b550ad3c51d8.jsonl")
	writeLines(piSub,
		`{"type":"session","version":3,"id":"sub_b550ad3c51d8","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T02:00:00Z"}`,
		`{"type":"message","id":"p3","timestamp":"2026-12-17T02:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Pi subagent session"}]}}`,
	)
	piMeta := filepath.Join(piSessDir, "2026-12-17T02-10-00-000Z_01a20000-0000-7000-8000-000000000003.jsonl")
	writeLines(piMeta,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000003","cwd":`+string(encodedWorkDir)+`,"timestamp":"2026-12-17T02:10:00Z"}`,
		`{"type":"message","id":"p4","timestamp":"2026-12-17T02:10:01Z","message":{"role":"user","content":[{"type":"text","text":"Generate metadata for a coding agent based on the user prompt."}]}}`,
	)

	// Listing explicitly opts into the local file-based transcript readers. No installed
	// CLI is needed or probed; the ordinary fixture's other providers stay disabled.
	home := filepath.Join(tmp, "byspace-home")
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{
		"claude": map[string]any{"enabled": true, "command": []any{filepath.Join(tmp, "missing-claude")}},
		"pi":     map[string]any{"enabled": true, "command": []any{filepath.Join(tmp, "missing-pi")}},
	}}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{
		HomeDir:      home,
		Version:      "test",
		PiSessionDir: filepath.Join(piAgentDir, "sessions"),
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Seed the already-imported Claude session so limit=1 must scan past it.
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_imported_claude", Provider: "claude", Cwd: workDir, LastStatus: "idle",
		Persistence: &store.AgentPersistenceHandle{Provider: "claude", SessionID: importedClaudeID},
	}); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewServer(srv)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	ws.SetReadLimit(4 * 1024 * 1024)

	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"import_test","clientType":"browser","protocolVersion":1}`))
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")

	faReq, _ := json.Marshal(map[string]any{
		"type":    "session",
		"message": map[string]any{"type": "fetch_agents_request", "requestId": "req_fa"},
	})
	_ = ws.Write(ctx, websocket.MessageText, faReq)
	_ = readUntilSessionType(t, ctx, ws, "fetch_agents_response", "")

	// Claude request with limit=1 must skip the already-imported session, sidecar, and metadata helper and return rootClaudeID.
	claudeReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "fetch_recent_provider_sessions_request",
			"requestId": "req_claude",
			"cwd":       workDir,
			"providers": []string{"claude"},
			"limit":     1,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, claudeReq)
	claudeResp := readUntilSessionType(t, ctx, ws, "fetch_recent_provider_sessions_response", "")
	claudeEntries, _ := claudeResp["entries"].([]any)
	if len(claudeEntries) != 1 {
		t.Fatalf("claude entries = %d, want 1: %+v", len(claudeEntries), claudeEntries)
	}
	if claudeEntries[0].(map[string]any)["providerHandleId"] != rootClaudeID {
		t.Fatalf("claude handle = %v, want %s", claudeEntries[0].(map[string]any)["providerHandleId"], rootClaudeID)
	}

	// Pi request must exclude sub_* and metadata helper while preserving both root and user fork.
	piReq, _ := json.Marshal(map[string]any{
		"type": "session",
		"message": map[string]any{
			"type":      "fetch_recent_provider_sessions_request",
			"requestId": "req_pi",
			"cwd":       workDir,
			"providers": []string{"pi"},
			"limit":     20,
		},
	})
	_ = ws.Write(ctx, websocket.MessageText, piReq)
	piResp := readUntilSessionType(t, ctx, ws, "fetch_recent_provider_sessions_response", "")
	piEntries, _ := piResp["entries"].([]any)
	if len(piEntries) != 2 {
		t.Fatalf("pi entries = %d, want 2 (root + fork): %+v", len(piEntries), piEntries)
	}
}

func mustJSONServer(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
