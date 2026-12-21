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
			result = map[string]any{"session": map[string]any{"sessionId": "native-muse-1", "modelId": "model-a", "providerId": "meta"}, "viewCursor": "c1", "pendingRequests": []any{}, "history": map[string]any{"mode": "inline", "items": []any{map[string]any{"role": "user", "text": "old request"}, map[string]any{"role": "assistant", "text": "old answer"}}}}
		case "session/setModel", "session/setApprovalMode":
			result = map[string]any{}
		case "skill/list":
			result = map[string]any{"skills": []any{map[string]any{"selector": "review", "description": "Review changes", "argumentHint": "[scope]"}}}
		case "turn/start":
			result = map[string]any{"turnId": "turn-1", "disposition": "started"}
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
}
