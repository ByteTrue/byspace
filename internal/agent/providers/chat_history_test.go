package providers

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestCodexChatHistoryIsInputNotDeveloperInstructions(t *testing.T) {
	c := newCodexTurnScript(t)
	ctx := sdk.WithChatHistory(c.ctx, "private source")
	params, reply := c.call("turn/start", func() error { return c.Prompt(ctx, "visible", nil) })
	input := params["input"].([]any)
	if len(input) != 2 || !strings.Contains(input[0].(map[string]any)["text"].(string), "private source") || input[1].(map[string]any)["text"] != "visible" {
		t.Fatalf("input=%v", input)
	}
	reply(map[string]any{"turn": map[string]any{"id": "native-1"}})
	c.mu.Lock()
	c.startCodexItemLocked(map[string]any{"type": "userMessage", "id": "native-user", "content": input})
	c.mu.Unlock()
	rows := c.Timeline()
	if len(rows) != 1 || rows[0].Item.Text != "visible" || rows[0].Item.MessageID != "native-user" {
		t.Fatalf("native echo duplicated/leaked: %#v", rows)
	}
	if params["developerInstructions"] != nil {
		t.Fatal("history gained developer privilege")
	}
}

func TestClaudeChatHistoryIsSeparateInputAndNotReplay(t *testing.T) {
	ctx, s, _, next := claudeWithdrawalSession(t)
	ctx = sdk.WithChatHistory(ctx, "private source")
	if err := s.Prompt(ctx, "visible", nil); err != nil {
		t.Fatal(err)
	}
	input := next()
	content := input["message"].(map[string]any)["content"].([]any)
	if len(content) != 2 || content[1].(map[string]any)["text"] != "visible" || !strings.Contains(content[0].(map[string]any)["text"].(string), "private source") {
		t.Fatalf("content=%v", content)
	}
	path := filepath.Join(t.TempDir(), "native.jsonl")
	row, _ := json.Marshal(input)
	if err := os.WriteFile(path, append(row, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	rows, err := LoadClaudeTimelineFromJSONL(path)
	if err != nil || len(rows) != 1 || rows[0].Item.Text != "visible" {
		t.Fatalf("replay=%#v err=%v", rows, err)
	}
}

func TestOMPChatHistoryIsNotUserEcho(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"requestId": "prompt-1"}, requests: make(chan map[string]any, 10)}
	s := &OMPManagedSession{transport: transport, status: "idle", finish: closedSignal(), pendingPromptResults: map[string]map[string]any{}, pendingPermissions: map[string]map[string]any{}, subs: map[int]func(map[string]any){}}
	s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Prompt(sdk.WithChatHistory(t.Context(), "private source"), "visible", nil); err != nil {
		t.Fatal(err)
	}
	if rows := s.Timeline(); len(rows) != 1 || rows[0].Item.Text != "visible" {
		t.Fatalf("echo=%#v", rows)
	}
	request := <-transport.requests
	if request["type"] != "prompt" {
		t.Fatalf("unexpected native request: %v", request)
	}
	text, _ := request["message"].(string)
	if !strings.Contains(text, "private source") || sdk.StripChatHistory(text) != "visible" {
		t.Fatalf("native input=%s", text)
	}
}
