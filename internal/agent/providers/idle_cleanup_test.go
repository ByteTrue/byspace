package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClaudeCanStopRuntimeFailsClosedWithoutCompleteNativeInventory(t *testing.T) {
	s := &ClaudeSession{status: "idle", pendingPermissions: map[string]map[string]any{}}
	if ok, err := s.CanStopRuntime(context.Background()); err != nil || ok {
		t.Fatalf("unknown Claude inventory = %t, %v; want false, nil", ok, err)
	}
	s.backgroundTasksKnown = true
	s.activeTurnID = "turn-1"
	if ok, err := s.CanStopRuntime(context.Background()); err != nil || ok {
		t.Fatalf("running Claude turn = %t, %v; want false, nil", ok, err)
	}
}

func TestCodexCanStopRuntimeChecksNativeThreadInventory(t *testing.T) {
	c := newCodexTurnScript(t)
	c.threadID = "root"
	c.status = "idle"
	done := make(chan struct{})
	go func() {
		ok, err := c.CanStopRuntime(c.ctx)
		if err != nil || !ok {
			t.Errorf("idle Codex safe-stop = %t, %v; want true, nil", ok, err)
		}
		close(done)
	}()
	request := <-c.wire
	if request["method"] != "thread/read" {
		t.Fatalf("probe request = %#v, want native thread/read", request)
	}
	if err := c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"thread": map[string]any{"id": "root", "turns": []any{map[string]any{"status": "completed"}}}}}); err != nil {
		t.Fatal(err)
	}
	<-done

	c.pendingPermissions["approval"] = map[string]any{"kind": "command"}
	if ok, err := c.CanStopRuntime(c.ctx); err != nil || ok {
		t.Fatalf("pending Codex approval = %t, %v; want false, nil", ok, err)
	}
}

func TestOpenCodeCanStopRuntimeChecksNativeActivityAndPendingWork(t *testing.T) {
	active := map[string]any{}
	permissions, forms := []any{}, []any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session/active":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": active})
		case "/api/session/session-1/permission":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": permissions})
		case "/api/session/session-1/form":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": forms})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), status: "idle", sessionID: "session-1", pendingPermissions: map[string]*openCodePending{}}
	if ok, err := s.CanStopRuntime(context.Background()); err != nil || !ok {
		t.Fatalf("idle OpenCode safe-stop = %t, %v; want true, nil", ok, err)
	}
	active["session-1"] = map[string]any{}
	if ok, err := s.CanStopRuntime(context.Background()); err != nil || ok {
		t.Fatalf("native active OpenCode session = %t, %v; want false, nil", ok, err)
	}
	clear(active)
	forms = []any{map[string]any{"id": "form-1"}}
	if ok, err := s.CanStopRuntime(context.Background()); err != nil || ok {
		t.Fatalf("pending native OpenCode form = %t, %v; want false, nil", ok, err)
	}
}
