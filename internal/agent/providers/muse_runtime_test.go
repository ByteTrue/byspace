package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"os"
	"testing"
	"time"
)

func runMuseMSPHelper() {
	if os.Getenv("BYSPACE_MUSE_RECOVERY_HELPER") == "1" {
		runMuseRecoveryHelper()
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			continue
		}
		method, _ := req["method"].(string)
		result := map[string]any{}
		switch method {
		case "initialize":
			result = map[string]any{"schema": map[string]any{"fingerprint": "test"}}
		case "session/start", "session/resume":
			if os.Getenv("BYSPACE_MUSE_STARTUP_SUFFIX") == "1" {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "method": "item/updated", "params": map[string]any{"sessionId": "native-muse-1", "item": map[string]any{"itemId": "suffix-1", "revision": 3, "kind": "agentMessage", "text": "suffix"}}})
			}
			pending := []any{}
			if os.Getenv("BYSPACE_MUSE_PENDING_HELPER") == "1" {
				pending = []any{map[string]any{"userInputId": "resume-q", "toolName": "ask_user", "questions": []any{map[string]any{"id": "q", "header": "Answer", "question": "Choose", "options": []any{}, "optional": true, "selection": map[string]any{"mode": "single", "allowFreeText": true}}}}}
			}
			historyItems := []any{map[string]any{"role": "user", "text": "old request"}, map[string]any{"role": "assistant", "text": "old answer"}}
			if os.Getenv("BYSPACE_MUSE_NATIVE_HISTORY") == "1" {
				historyItems = []any{map[string]any{"itemId": "native-u", "revision": 1, "kind": "userMessage", "text": "old request", "timestamp": "2026-05-01T00:00:00Z"}, map[string]any{"itemId": "native-a", "revision": 4, "kind": "agentMessage", "text": "old answer", "timestamp": "2026-05-01T00:00:01Z"}, map[string]any{"itemId": "native-t", "revision": 2, "kind": "toolCall", "tool": "shell", "args": map[string]any{"command": "pwd"}, "status": "completed", "visibleOutput": "/workspace"}}
			}
			result = map[string]any{"session": map[string]any{"sessionId": "native-muse-1", "modelId": "model-a", "providerId": "meta"}, "viewCursor": "c1", "pendingRequests": pending, "history": map[string]any{"mode": "inline", "items": historyItems}}
		case "session/list":
			result = map[string]any{"sessions": []any{map[string]any{"sessionId": "native-listed", "workspaceRoot": "/workspace", "title": "Muse project", "updatedAt": "2026-05-01T00:00:00Z", "messageCount": 4}}}
		case "session/setModel", "session/setApprovalMode":
			result = map[string]any{}
		case "skill/list":
			result = map[string]any{"skills": []any{map[string]any{"selector": "review", "description": "Review changes", "argumentHint": "[scope]"}}}
		case "turn/start":
			if os.Getenv("BYSPACE_MUSE_EARLY_COMPLETE") == "1" {
				_, _ = json.Marshal(req)
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"sessionId": "native-muse-1", "turnId": "turn-early"}})
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"sessionId": "native-muse-1", "turnId": "turn-early"}})
				time.Sleep(40 * time.Millisecond)
			}
			if os.Getenv("BYSPACE_MUSE_EARLY_COMPLETE_NO_STARTED") == "1" {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"sessionId": "native-muse-1", "turnId": "turn-early"}})
				time.Sleep(40 * time.Millisecond)
			}
			turnID := "turn-1"
			if os.Getenv("BYSPACE_MUSE_EARLY_COMPLETE") == "1" || os.Getenv("BYSPACE_MUSE_EARLY_COMPLETE_NO_STARTED") == "1" {
				turnID = "turn-early"
			}
			result = map[string]any{"turnId": turnID, "disposition": "started", "commandId": req["params"].(map[string]any)["commandId"]}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
		if method == "turn/start" {
			return
		}
	}
}
func startMuseTest(t *testing.T, handle string) *MuseSession {
	t.Helper()
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, SessionHandle: handle}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestMuseGetCommandsUsesSkillList(t *testing.T) {
	s := startMuseTest(t, "")
	defer s.Close()
	commands, err := s.GetCommands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(commands) != 2 || commands[0].Name != "compact" || commands[1].Name != "review" || commands[1].ArgumentHint != "[scope]" {
		t.Fatalf("commands=%+v", commands)
	}
}
func TestMuseResumeRestoresInlineHistory(t *testing.T) {
	s := startMuseTest(t, "native-old")
	defer s.Close()
	entries := s.Timeline()
	if len(entries) != 2 || entries[0].Item.Type != "user_message" || entries[1].Item.Text != "old answer" || entries[1].Seq != 2 {
		t.Fatalf("timeline=%+v", entries)
	}
}
func TestMuseResumeRestoresConfiguredModelAndMode(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, SessionHandle: "native-old", Model: "model-new", ModeID: "allowAll"}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, err := s.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model.ID != "model-new" {
		t.Fatalf("state=%+v", state)
	}
}
func TestMuseSessionUsesNativeTurnStartWire(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, ModeID: "promptUnmatched", ThinkingOptionID: "high"}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "hello", []sdk.ImageContent{{Data: "aGVsbG8=", MimeType: "image/png"}}); err != nil {
		t.Fatal(err)
	}
	if s.Status() != "running" || s.activeTurnID != "turn-1" {
		t.Fatalf("status=%s turn=%s", s.Status(), s.activeTurnID)
	}
	rows := s.Timeline()
	if _, err := time.Parse(time.RFC3339Nano, rows[len(rows)-1].Timestamp); err != nil {
		t.Fatalf("optimistic user row has no renderable timestamp: %+v", rows[len(rows)-1])
	}
}

func TestMuseCompletedTurnBeforeStartResponseStaysSettled(t *testing.T) {
	s := &MuseSession{id: "m", status: "running", activeTurnID: "turn-1", finish: make(chan struct{}), subs: map[int]func(map[string]any){}}
	s.handleNotification("turn/completed", map[string]any{"sessionId": "m", "turnId": "turn-1"})
	if s.Status() != "idle" {
		t.Fatalf("status before response = %s", s.Status())
	}
}

func TestMuseStartResponseDoesNotReinstallCompletedTurn(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_EARLY_COMPLETE=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if s.Status() != "idle" {
		t.Fatalf("completed turn reinstalled: status=%s active=%s", s.Status(), s.activeTurnID)
	}
}

func TestMuseTerminalNotificationBeforeStartResponseIsApplied(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_EARLY_COMPLETE_NO_STARTED=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if s.Status() != "idle" {
		t.Fatalf("terminal notification before response was lost: status=%s active=%s", s.Status(), s.activeTurnID)
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := s.WaitForFinish(waitCtx); err != nil {
		t.Fatalf("wait after early terminal notification = %v", err)
	}
}

func TestMuseProcessExitSettlesRunningTurn(t *testing.T) {
	s := startMuseTest(t, "")
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), time.Second)
	defer waitCancel()
	if err := s.WaitForFinish(waitCtx); err == nil {
		t.Fatal("process exit completed a running turn successfully")
	}
	if s.Status() != "closed" {
		t.Fatalf("status=%s", s.Status())
	}
}

func TestMuseResumeNormalizesPendingPermissionSnapshot(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_PENDING_HELPER=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, SessionHandle: "native-old"}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	pending := s.PendingPermissions()
	if len(pending) != 1 || pending[0]["id"] != "resume-q" || pending[0]["kind"] != "question" {
		t.Fatalf("pending snapshot = %#v", pending)
	}
}

func TestMuseResumeBuffersAndAppliesStartupSuffixAfterNativeHistory(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_STARTUP_SUFFIX=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, SessionHandle: "native-old"}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows := s.Timeline()
	if len(rows) != 3 || rows[0].Item.Type != "user_message" || rows[1].Item.Text != "old answer" || rows[2].Item.Text != "suffix" || rows[2].Item.MessageID != "suffix-1" {
		t.Fatalf("startup history/suffix order or identity: %+v", rows)
	}
}

func TestMuseNativeSessionListingUsesMSPWithoutStartingTurn(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1")
	sessions, err := ListMuseSessions(context.Background(), LaunchConfig{Provider: "muse", Env: env}, os.Args[0], []string{"-test.run=^$"}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ProviderHandleID != "native-listed" || sessions[0].Title != "Muse project" || sessions[0].Cwd != "/workspace" {
		t.Fatalf("sessions=%+v", sessions)
	}
}

func TestMuseResumeFoldsFullNativeInlineItems(t *testing.T) {
	env := append(os.Environ(), "BYSPACE_MUSE_HELPER=1", "BYSPACE_MUSE_NATIVE_HISTORY=1")
	s, err := StartMuseSession(LaunchConfig{Provider: "muse", Cwd: t.TempDir(), Env: env, SessionHandle: "native-old"}, os.Args[0], []string{"-test.run=^$"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rows := s.Timeline()
	if len(rows) != 3 || rows[0].Item.MessageID != "native-u" || rows[1].Item.MessageID != "native-a" || rows[1].Timestamp != "2026-05-01T00:00:01Z" || rows[2].Item.Type != "tool_call" || rows[2].Item.Status != "completed" {
		t.Fatalf("native rows lost identity/details: %+v", rows)
	}
}
