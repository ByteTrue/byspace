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

	"github.com/coder/websocket"
)

func TestRefreshAgentRestartsLoadedProviderAndPreservesTimeline(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	tmp := t.TempDir()
	fakePi := writeFakePiScript(t, tmp)
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: fakePi}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"refresh-test","clientType":"browser","protocolVersion":1}`)); err != nil {
		t.Fatal(err)
	}
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")

	writeRequest := func(message map[string]any) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"type": "session", "message": message})
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.Write(ctx, websocket.MessageText, raw); err != nil {
			t.Fatal(err)
		}
	}
	writeRequest(map[string]any{
		"type": "create_agent_request", "requestId": "create",
		"initialPrompt": "remember this",
		"config":        map[string]any{"provider": "pi", "cwd": tmp},
	})
	created := readUntilSessionType(t, ctx, ws, "status", "agent_created")
	agentID := created["agentId"].(string)
	writeRequest(map[string]any{
		"type": "wait_for_finish_request", "requestId": "wait", "agentId": agentID, "timeoutMs": 3000,
	})
	_ = readUntilSessionType(t, ctx, ws, "wait_for_finish_response", "")

	srv.mu.Lock()
	before := srv.agents[agentID].session
	srv.mu.Unlock()
	// The fake Pi reports a session path but does not write JSONL itself. Provide the transcript
	// an explicit refresh now reads from disk.
	sessionPath := fakePi + ".jsonl"
	sessionRows := strings.Join([]string{
		`{"type":"session","version":3,"id":"sess_fake_1","cwd":` + string(mustJSONServer(t, tmp)) + `,"timestamp":"2026-12-19T00:00:00Z"}`,
		`{"type":"message","id":"m1","parentId":null,"timestamp":"2026-12-19T00:00:01Z","message":{"role":"user","content":[{"type":"text","text":"remember this"}]}}`,
		`{"type":"message","id":"m2","parentId":"m1","timestamp":"2026-12-19T00:00:02Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Thinking in Pi..."},{"type":"text","text":"Pi reply from Go daemon!"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessionPath, []byte(sessionRows), 0o600); err != nil {
		t.Fatal(err)
	}
	writeRequest(map[string]any{"type": "refresh_agent_request", "requestId": "refresh", "agentId": agentID})
	response := readUntilSessionType(t, ctx, ws, "status", "agent_refreshed")
	if response["agentId"] != agentID || response["timelineSize"] != float64(3) {
		t.Fatalf("refresh response = %+v", response)
	}

	srv.mu.Lock()
	after := srv.agents[agentID].session
	srv.mu.Unlock()
	if before == after {
		t.Fatal("refresh retained the old provider session instead of restarting it")
	}
	if got := len(after.Timeline()); got != 3 {
		t.Fatalf("timeline entries after refresh = %d, want 3", got)
	}
}
