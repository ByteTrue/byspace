package providers

import (
	"context"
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
	nativeJobReply(t, c, "thread/loaded/list", map[string]any{"data": []any{"root"}})
	nativeJobReply(t, c, "thread/backgroundTerminals/list", map[string]any{"data": []any{}, "nextCursor": nil})
	<-done

	c.pendingPermissions["approval"] = map[string]any{"kind": "command"}
	if ok, err := c.CanStopRuntime(c.ctx); err != nil || ok {
		t.Fatalf("pending Codex approval = %t, %v; want false, nil", ok, err)
	}
}
