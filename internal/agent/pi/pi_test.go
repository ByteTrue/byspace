package pi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestFinalizeThinkLockedRecordsDuration(t *testing.T) {
	newSession := func(started time.Time) *Session {
		return &Session{
			activeThinkIdx:   0,
			activeThinkStart: started,
			timeline:         []TimelineEntry{{Item: TimelineItem{Type: "reasoning", Text: "thinking"}}},
		}
	}

	s := newSession(time.Now().Add(-1500 * time.Millisecond))
	s.finalizeThinkLocked(0)
	got := s.timeline[0].Item.DurationMs
	if got == nil || *got < 1000 {
		t.Fatalf("elapsed reasoning duration = %v, want at least 1000ms", got)
	}

	// The provider's own duration wins: its clock covers the whole assistant message, not just the
	// span between the first and last delta this session happened to see.
	explicit := newSession(time.Now().Add(-10 * time.Second))
	explicit.finalizeThinkLocked(4200)
	if got := explicit.timeline[0].Item.DurationMs; got == nil || *got != 4200 {
		t.Fatalf("explicit reasoning duration = %v, want 4200", got)
	}

	// No open reasoning row: nothing to stamp, and no panic.
	empty := &Session{activeThinkIdx: -1}
	empty.finalizeThinkLocked(1000)
}

func TestBuildLaunchArgs(t *testing.T) {
	cmd, argv := BuildLaunchArgs(LaunchOptions{
		Command:          "/usr/local/bin/pi",
		Model:            "anthropic/claude-sonnet-4-5",
		ThinkingOptionID: "high",
		NoSession:        true,
		ExtensionPaths:   []string{"/tmp/ext.ts"},
	})
	if cmd != "/usr/local/bin/pi" {
		t.Fatalf("unexpected command: %s", cmd)
	}
	want := []string{
		"--mode", "rpc",
		"--model", "anthropic/claude-sonnet-4-5",
		"--thinking", "high",
		"--no-session",
		"--extension", "/tmp/ext.ts",
		"--approve",
	}
	if !slices.Equal(argv, want) {
		t.Fatalf("argv mismatch:\ngot:  %v\nwant: %v", argv, want)
	}
}

func TestPiSessionPromptStreamingToolCallsAndWaitForFinish(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi.sh")
	script := `#!/bin/sh
# Read first RPC command (get_state)
read line
echo '{"type":"response","id":"req_1","command":"get_state","success":true,"data":{"sessionId":"pi_sess_01","thinkingLevel":"medium","isStreaming":false,"isCompacting":false,"messageCount":0,"pendingMessageCount":0}}'

# Read second RPC command (prompt)
read line
echo '{"type":"response","id":"req_2","command":"prompt","success":true,"data":{"agentInvoked":true}}'
echo '{"type":"agent_start"}'
echo '{"type":"turn_start"}'
echo '{"type":"message_start","message":{"role":"assistant","content":[]}}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","delta":"Analyzing request..."}}'
echo '{"type":"tool_execution_start","toolCallId":"call_1","toolName":"bash","args":{"command":"ls"}}'
echo '{"type":"tool_execution_end","toolCallId":"call_1","toolName":"bash","result":"main.go","isError":false}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Hello from "}}'
echo '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"Go Pi Host!"}}'
echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"Hello from Go Pi Host!"}]}}'
echo '{"type":"agent_end","willRetry":false}'
echo '{"type":"agent_settled"}'
sleep 1
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	sess, err := StartSession(LaunchOptions{
		Command: fakePi,
		Cwd:     tmp,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	st, err := sess.GetState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.SessionID != "pi_sess_01" || st.ThinkingLevel != "medium" {
		t.Fatalf("unexpected state: %+v", st)
	}

	if err := sess.Prompt(ctx, "Run ls and greet me", nil); err != nil {
		t.Fatal(err)
	}

	if err := sess.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}

	if sess.Status() != "idle" {
		t.Fatalf("expected idle status after settle, got %s", sess.Status())
	}

	if got := sess.LastAssistantText(); got != "Hello from Go Pi Host!" {
		t.Fatalf("unexpected assistant text: %q", got)
	}

	tl := sess.Timeline()
	if len(tl) != 4 {
		t.Fatalf("expected 4 timeline entries (user, reasoning, tool_call, assistant), got %d: %+v", len(tl), tl)
	}
	if tl[0].Item.Type != "user_message" || tl[0].Item.Text != "Run ls and greet me" {
		t.Fatalf("unexpected entry 0: %+v", tl[0])
	}
	if tl[1].Item.Type != "reasoning" || tl[1].Item.Text != "Analyzing request..." {
		t.Fatalf("unexpected entry 1: %+v", tl[1])
	}
	if tl[2].Item.Type != "tool_call" || tl[2].Item.Name != "bash" || tl[2].Item.Status != "completed" {
		t.Fatalf("unexpected entry 2: %+v", tl[2])
	}
	if tl[3].Item.Type != "assistant_message" || tl[3].Item.Text != "Hello from Go Pi Host!" {
		t.Fatalf("unexpected entry 3: %+v", tl[3])
	}
}

func TestListImportableSessionsAndLoadTimelineFromJSONL(t *testing.T) {
	tmp := t.TempDir()
	workCwd := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(tmp, "session-1.jsonl")
	// Marshalled rather than concatenated: a Windows path is full of backslashes, which are JSON escapes.
	encodedCwd, err := json.Marshal(workCwd)
	if err != nil {
		t.Fatal(err)
	}
	jsonlContent := strings.Join([]string{
		`{"type":"session","id":"sess_abc","cwd":` + string(encodedCwd) + `,"timestamp":"2026-04-20T01:00:00.000Z"}`,
		`{"type":"session_info","name":"Refactor Go Session"}`,
		`{"type":"model_change","provider":"anthropic","modelId":"claude-sonnet-4-5"}`,
		`{"type":"thinking_level_change","thinkingLevel":"high"}`,
		`{"type":"message","timestamp":"2026-04-20T01:01:00.000Z","message":{"role":"user","content":"Check main.go"}}`,
		`{"type":"message","timestamp":"2026-04-20T01:01:02.000Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"Reading main.go"},{"type":"toolCall","id":"tc_1","name":"read","arguments":{"path":"main.go"}},{"type":"text","text":"main.go looks clean."}],"durationMs":3500}}`,
		`{"type":"message","timestamp":"2026-04-20T01:01:03.000Z","message":{"role":"toolResult","toolCallId":"tc_1","toolName":"read","content":"package main","isError":false}}`,
	}, "\n") + "\n"

	if err := os.WriteFile(sessFile, []byte(jsonlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	sessions, err := ListImportableSessions(HistoryOptions{
		SessionDir: tmp,
		Cwd:        workCwd,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("expected 1 importable session, got %d", len(sessions))
	}
	s0 := sessions[0]
	if s0.Title == nil || *s0.Title != "Refactor Go Session" {
		t.Fatalf("unexpected title: %+v", s0.Title)
	}
	if s0.Model == nil || *s0.Model != "anthropic/claude-sonnet-4-5" {
		t.Fatalf("unexpected model: %+v", s0.Model)
	}
	if s0.ThinkingOptionID == nil || *s0.ThinkingOptionID != "high" {
		t.Fatalf("unexpected thinkingOptionId: %+v", s0.ThinkingOptionID)
	}

	entries, err := LoadTimelineFromJSONL(sessFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 timeline entries from JSONL, got %d: %+v", len(entries), entries)
	}
	if entries[0].Item.Type != "user_message" || entries[0].Item.Text != "Check main.go" {
		t.Fatalf("unexpected entry 0: %+v", entries[0])
	}
	if entries[1].Item.Type != "reasoning" || entries[1].Item.DurationMs == nil || *entries[1].Item.DurationMs != 3500 {
		t.Fatalf("unexpected entry 1: %+v", entries[1])
	}
	if entries[2].Item.Type != "tool_call" || entries[2].Item.Name != "read" || entries[2].Item.Status != "completed" {
		t.Fatalf("unexpected entry 2: %+v", entries[2])
	}
	if entries[3].Item.Type != "assistant_message" || entries[3].Item.Text != "main.go looks clean." {
		t.Fatalf("unexpected entry 3: %+v", entries[3])
	}
}

func TestStructuredToolDetailsPermissionsAndSubagents(t *testing.T) {
	bashDetail := BuildToolCallDetail("bash", map[string]any{"command": "go test ./..."}, "ok\n")
	if bashDetail["type"] != "shell" || bashDetail["command"] != "go test ./..." || bashDetail["output"] != "ok\n" {
		t.Fatalf("unexpected bash detail: %+v", bashDetail)
	}

	editDetail := BuildToolCallDetail("edit", map[string]any{
		"path":    "main.go",
		"oldText": "v1",
		"newText": "v2",
	}, nil)
	if editDetail["type"] != "edit" || editDetail["filePath"] != "main.go" || editDetail["oldString"] != "v1" || editDetail["newString"] != "v2" {
		t.Fatalf("unexpected edit detail: %+v", editDetail)
	}

	perm := MapExtensionUIRequestToPermission(map[string]any{
		"type":    "extension_ui_request",
		"id":      "ui_1",
		"method":  "select",
		"title":   "Pick a branch",
		"options": []any{"main", "refactor/go"},
	})
	if perm == nil || perm["id"] != "ui_1" || perm["kind"] != "question" {
		t.Fatalf("unexpected mapped permission: %+v", perm)
	}

	uiResp := BuildExtensionUIResponse("ui_1", perm, map[string]any{
		"behavior": "allow",
		"updatedInput": map[string]any{
			"answers": map[string]any{"Answer": "refactor/go"},
		},
	})
	if uiResp["value"] != "refactor/go" {
		t.Fatalf("unexpected extension_ui_response: %+v", uiResp)
	}

	subs := ParseSubagentDetails("tc_sub_1", map[string]any{"agent": "reviewer", "task": "Review diff"}, map[string]any{
		"id":          "sub_01",
		"status":      "completed",
		"sessionId":   "sess_child_01",
		"sessionFile": "/tmp/child.jsonl",
	}, "")
	if len(subs) != 1 || subs[0].ID != "sub_01" || subs[0].Status != "completed" || subs[0].SessionFile != "/tmp/child.jsonl" {
		t.Fatalf("unexpected parsed subagents: %+v", subs)
	}
}

func TestPromptForwardsImageBlocksToPi(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi-echo-images.sh")
	// Echo back the raw prompt command line so the test can assert image blocks survived.
	// No get_state response precedes the prompt, so its model capabilities are still unknown.
	script := `#!/bin/sh
while read line; do
  case "$line" in
    *'"type":"prompt"'*)
      echo "{\"type\":\"response\",\"id\":\"r1\",\"command\":\"prompt\",\"success\":true,\"data\":{\"agentInvoked\":true}}"
      echo '{"type":"agent_start"}'
      echo '{"type":"turn_start"}'
      echo '{"type":"message_start","message":{"role":"assistant","content":[]}}'
      printf '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"ECHO:%s"}}\n' "$(printf '%s' "$line" | sed 's/"/\\"/g')"
      echo '{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}'
      echo '{"type":"agent_end","willRetry":false}'
      echo '{"type":"agent_settled"}'
      ;;
  esac
done
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	sess, err := StartSession(LaunchOptions{Command: fakePi, Cwd: tmp})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	const b64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
	if err := sess.Prompt(context.Background(), "what colour", []ImageContent{
		{Type: "image", Data: b64, MimeType: "image/png"},
	}); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(3 * time.Second)
	var text string
	for time.Now().Before(deadline) {
		text = sess.LastAssistantText()
		if strings.Contains(text, "ECHO:") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(text, `"type":"image"`) || !strings.Contains(text, b64) || !strings.Contains(text, `"mimeType":"image/png"`) {
		t.Fatalf("image block was not forwarded to pi prompt: %s", text)
	}
}

func TestModelInputDistinguishesUnknownFromExplicitEmpty(t *testing.T) {
	for _, testCase := range []struct {
		name      string
		input     []string
		wantKnown bool
	}{
		{name: "omitted", input: nil, wantKnown: false},
		{name: "explicit empty", input: []string{}, wantKnown: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			copied := cloneModelInput(testCase.input)
			if (copied == nil) != (testCase.input == nil) {
				t.Fatalf("cloneModelInput nil-ness = %v, want %v", copied == nil, testCase.input == nil)
			}
			sess := &Session{modelInput: copied}
			known, supported := sess.imageInputSupport()
			if known != testCase.wantKnown || supported {
				t.Fatalf("imageInputSupport() = (%v, %v), want (%v, false)", known, supported, testCase.wantKnown)
			}
		})
	}
}

func TestPromptRejectsImagesForNegotiatedTextOnlyModel(t *testing.T) {
	sess := &Session{modelInput: []string{"text"}}
	err := sess.Prompt(context.Background(), "what colour", []ImageContent{
		{Type: "image", Data: "aGVsbG8=", MimeType: "image/png"},
	})
	if err == nil || err.Error() != "the selected Pi model does not support image input" {
		t.Fatalf("Prompt error = %v, want text-only rejection", err)
	}
}

// newEventSession is a Session with no child process, for tests that feed pi's runtime events
// straight into handleRawEvent.
func newEventSession(t *testing.T) (*Session, *[]map[string]any) {
	t.Helper()
	s := &Session{
		status:             "idle",
		activeTextIdx:      -1,
		activeThinkIdx:     -1,
		toolIndexByID:      map[string]int{},
		toolArgsByID:       map[string]any{},
		pendingPermissions: map[string]map[string]any{},
		subagents:          map[string]SubagentDescriptor{},
		commandWaiters:     map[string]chan commandResult{},
		eventSubscribers:   map[int]func(map[string]any){},
	}
	s.frames = sdk.NewStreamFrames(func() {})
	var got []map[string]any
	s.OnEvent(func(ev map[string]any) { got = append(got, ev) })
	return s, &got
}

func eventTypes(got []map[string]any) []string {
	out := make([]string, 0, len(got))
	for _, ev := range got {
		if typ, _ := ev["type"].(string); strings.HasPrefix(typ, "byspace_turn") {
			out = append(out, typ)
		}
	}
	return out
}

func TestAgentEndWaitsForFollowUpAndSettlement(t *testing.T) {
	s, got := newEventSession(t)
	s.handleRawEvent(map[string]any{"type": "agent_start"})
	turnID, _ := s.ActiveTurn()
	s.handleRawEvent(map[string]any{"type": "agent_end", "willRetry": false})
	if s.Status() != "running" || len(eventTypes(*got)) != 0 {
		t.Fatalf("before follow-up: status=%s events=%v", s.Status(), eventTypes(*got))
	}
	// An extension can queue another low-level run after agent_end.
	s.handleRawEvent(map[string]any{"type": "agent_start"})
	s.handleRawEvent(map[string]any{"type": "message_end", "message": map[string]any{
		"role": "assistant", "stopReason": "error", "errorMessage": "follow-up failed",
	}})
	s.handleRawEvent(map[string]any{"type": "agent_end", "willRetry": false})
	if id, _ := s.ActiveTurn(); id != turnID || len(eventTypes(*got)) != 0 {
		t.Fatalf("before settlement: turn=%q want %q events=%v", id, turnID, eventTypes(*got))
	}
	s.handleRawEvent(map[string]any{"type": "agent_settled", "aborted": false})
	if s.Status() != "idle" || !slices.Equal(eventTypes(*got), []string{"byspace_turn_failed"}) {
		t.Fatalf("after settlement: status=%s events=%v", s.Status(), eventTypes(*got))
	}
}

// A failed model call arrives as stopReason "error" plus errorMessage, never as an error of its
// own; the turn must not read as completed.
func TestModelFailureEndsTurnAsFailed(t *testing.T) {
	s, got := newEventSession(t)
	for _, ev := range []map[string]any{
		{"type": "agent_start"},
		{"type": "turn_start"},
		{"type": "message_end", "message": map[string]any{
			"role":         "assistant",
			"content":      []any{},
			"stopReason":   "error",
			"errorMessage": "OpenCode Zen Free: Free usage limit reached (429: you can retry your request)",
		}},
		{"type": "agent_end", "willRetry": false},
		{"type": "agent_settled", "aborted": false},
	} {
		s.handleRawEvent(ev)
	}

	if want := []string{"byspace_turn_failed"}; !slices.Equal(eventTypes(*got), want) {
		t.Fatalf("turn events = %v, want %v", eventTypes(*got), want)
	}
	for _, ev := range *got {
		if ev["type"] == "byspace_turn_failed" && ev["error"] != "OpenCode Zen Free: Free usage limit reached (429: you can retry your request)" {
			t.Fatalf("failed turn carries no provider message: %+v", ev)
		}
	}
	if s.Status() != "idle" {
		t.Fatalf("session must settle idle, got %s", s.Status())
	}
	if token, _ := (*got)[0]["turnToken"].(string); token != s.TurnToken() {
		t.Fatalf("failed turn carries turnToken %q, want %q", token, s.TurnToken())
	}
}

// A retried call that finally answers is a completed turn: the last assistant message decides.
func TestRetryThatSettlesCompletesTurn(t *testing.T) {
	s, got := newEventSession(t)
	for _, ev := range []map[string]any{
		{"type": "agent_start"},
		{"type": "message_end", "message": map[string]any{
			"role": "assistant", "content": []any{}, "stopReason": "error", "errorMessage": "429",
		}},
		{"type": "agent_end", "willRetry": true},
		{"type": "message_end", "message": map[string]any{
			"role":    "assistant",
			"content": []any{map[string]any{"type": "text", "text": "here you go"}},
		}},
		{"type": "agent_end", "willRetry": false},
		{"type": "agent_settled", "aborted": false},
	} {
		s.handleRawEvent(ev)
	}

	if want := []string{"byspace_turn_completed"}; !slices.Equal(eventTypes(*got), want) {
		t.Fatalf("turn events = %v, want %v", eventTypes(*got), want)
	}
}

// A stop mid-request arrives as stopReason "aborted" with errorMessage "Operation aborted"; it is
// a cancellation, not a failure, so no system-error row.
func TestAbortedTurnStillCompletes(t *testing.T) {
	s, got := newEventSession(t)
	for _, ev := range []map[string]any{
		{"type": "agent_start"},
		{"type": "message_end", "message": map[string]any{
			"role": "assistant", "content": []any{}, "stopReason": "aborted", "errorMessage": "Operation aborted",
		}},
		{"type": "agent_end", "willRetry": false},
		{"type": "agent_settled", "aborted": false},
	} {
		s.handleRawEvent(ev)
	}

	if want := []string{"byspace_turn_completed"}; !slices.Equal(eventTypes(*got), want) {
		t.Fatalf("turn events = %v, want %v", eventTypes(*got), want)
	}
}

// omp shares pi's JSONL RPC transport but not its flags: it has no --extension and no --approve,
// and rejects unknown flags outright, so reusing pi's argument list made it exit immediately.
// A prompt the runtime refuses never reaches a model message, so no other path can report it: the
// turn has to fail here, or the record stays running and the transcript gets no row explaining why.
func TestRefusedPromptFailsTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("spawns /bin/sh")
	}
	tmp := t.TempDir()
	fakePi := filepath.Join(tmp, "fake-pi-refuse.sh")
	script := `#!/bin/sh
read line
echo '{"type":"response","id":"req_1","command":"get_state","success":true,"data":{"sessionId":"pi_refuse","thinkingLevel":"medium","isStreaming":false,"isCompacting":false,"messageCount":0,"pendingMessageCount":0}}'
read line
echo '{"type":"response","id":"req_2","command":"prompt","success":false,"error":"model router refused the prompt"}'
sleep 1
`
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	sess, err := StartSession(LaunchOptions{Command: fakePi, Cwd: tmp})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	failures := make(chan map[string]any, 4)
	sess.OnEvent(func(ev map[string]any) {
		if ev["type"] == "byspace_turn_failed" {
			failures <- ev
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := sess.GetState(ctx); err != nil {
		t.Fatal(err)
	}
	if err := sess.Prompt(ctx, "hello", nil); err != nil {
		t.Fatal(err)
	}
	if err := sess.WaitForFinish(ctx); err == nil || !strings.Contains(err.Error(), "model router refused the prompt") {
		t.Fatalf("WaitForFinish = %v, want the refusal", err)
	}
	if sess.Status() != "idle" {
		t.Fatalf("refused prompt must settle idle, got %s", sess.Status())
	}

	select {
	case failure := <-failures:
		if failure["error"] != "model router refused the prompt" {
			t.Fatalf("failed turn carries no runtime message: %+v", failure)
		}
		if id, _ := failure["turnId"].(string); id == "" {
			t.Fatalf("failed turn carries no turnId: %+v", failure)
		}
		if token, _ := failure["turnToken"].(string); token == "" {
			t.Fatalf("failed turn carries no turnToken: %+v", failure)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a refused prompt emitted no failed-turn event")
	}
}

// A stop during the retry backoff is a cancellation too, and it reaches the provider with no new
// assistant message: only agent_settled{aborted:true}, while the previous attempt's error is still
// the last one it saw. Reading that error as the turn's outcome would blame the model for a stop.
func TestAbortDuringRetryBackoffCancels(t *testing.T) {
	s, got := newEventSession(t)
	for _, ev := range []map[string]any{
		{"type": "agent_start"},
		{"type": "message_end", "message": map[string]any{
			"role": "assistant", "content": []any{}, "stopReason": "error", "errorMessage": "429",
		}},
		{"type": "agent_end", "willRetry": true},
		{"type": "agent_settled", "aborted": true},
	} {
		s.handleRawEvent(ev)
	}

	if want := []string{"byspace_turn_canceled"}; !slices.Equal(eventTypes(*got), want) {
		t.Fatalf("turn events = %v, want %v", eventTypes(*got), want)
	}
	if s.Status() != "idle" {
		t.Fatalf("aborted turn must settle idle, got %s", s.Status())
	}
}

func TestPiQuestionResponses(t *testing.T) {
	s := probeSession(t, `{}`)
	frames := make(chan map[string]any, 8)
	s.OnEvent(func(ev map[string]any) {
		if ev["type"] == "extension_ui_response" {
			frames <- ev
		}
	})
	for _, tc := range []struct {
		method   string
		response map[string]any
		key      string
		want     any
	}{
		{"select", map[string]any{"behavior": "allow", "selectedActionId": "main"}, "value", "main"},
		{"confirm", map[string]any{"behavior": "allow", "selectedActionId": "No"}, "confirmed", false},
		{"input", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"Answer": ""}}}, "value", ""},
		{"editor", map[string]any{"behavior": "deny"}, "cancelled", true},
	} {
		s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": tc.method, "id": tc.method, "options": []any{"main"}})
		if err := s.RespondToPermission(tc.method, tc.response); err != nil {
			t.Fatal(err)
		}
		select {
		case frame := <-frames:
			if frame["id"] != tc.method || frame[tc.key] != tc.want {
				t.Errorf("%s response = %v, want %s=%v", tc.method, frame, tc.key, tc.want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing response")
		}
	}
}

func TestAbortReleasesPiConfirmation(t *testing.T) {
	s := probeSession(t, `{}`)
	frames := make(chan map[string]any, 4)
	s.OnEvent(func(ev map[string]any) {
		if ev["type"] == "extension_ui_response" || ev["type"] == "permission_resolved" {
			frames <- ev
		}
	})
	s.handleRawEvent(map[string]any{"type": "agent_start"})
	s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": "confirm", "id": "read"})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := s.Abort(ctx); err != nil {
		t.Fatal(err)
	}
	// An extension may follow the first dialog with another before the turn settles.
	s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": "confirm", "id": "follow-up"})
	if len(s.PendingPermissions()) != 0 {
		t.Fatal("confirmation still blocking stop")
	}
	var canceled []string
	var resolved bool
	for len(canceled) < 2 || !resolved {
		select {
		case ev := <-frames:
			if ev["type"] == "permission_resolved" {
				resolved = ev["requestId"] == "read"
			} else if ev["cancelled"] == true {
				canceled = append(canceled, ev["id"].(string))
			}
		case <-ctx.Done():
			t.Fatalf("canceled = %v, resolved = %t", canceled, resolved)
		}
	}
	if !slices.Equal(canceled, []string{"read", "follow-up"}) {
		t.Fatalf("canceled = %v", canceled)
	}
	s.handleRawEvent(map[string]any{"type": "agent_settled", "aborted": true})
	s.handleRawEvent(map[string]any{"type": "agent_start"})
	s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": "confirm", "id": "retry"})
	if got := s.PendingPermissions(); len(got) != 1 || got[0]["id"] != "retry" {
		t.Fatalf("retry confirmation = %v", got)
	}
}

func TestPiExpiredConfirmationRetiresAtSettlement(t *testing.T) {
	s, events := newEventSession(t)
	s.handleRawEvent(map[string]any{"type": "agent_start"})
	s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": "confirm", "id": "expired", "timeout": 250.0})
	s.handleRawEvent(map[string]any{"type": "agent_end", "willRetry": false})
	s.handleRawEvent(map[string]any{"type": "agent_settled", "aborted": false})
	if len(s.PendingPermissions()) != 0 {
		t.Fatal("timed-out confirmation survived settlement")
	}
	if !slices.ContainsFunc(*events, func(ev map[string]any) bool {
		return ev["type"] == "permission_resolved" && ev["requestId"] == "expired"
	}) {
		t.Fatal("missing permission resolution")
	}
}

func TestPiQuestionWriteFailure(t *testing.T) {
	s := probeSession(t, `{}`)
	s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": "input", "id": "q"})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "deny"}); err == nil || len(s.PendingPermissions()) != 1 {
		t.Fatalf("failed write: err=%v pending=%v", err, s.PendingPermissions())
	}
}

func TestPiQuestionRetry(t *testing.T) {
	s := probeSession(t, `{}`)
	s.handleRawEvent(map[string]any{"type": "extension_ui_request", "method": "select", "id": "q", "options": []any{"main"}})
	for _, answer := range []string{"", "missing"} {
		if err := s.RespondToPermission("q", map[string]any{"behavior": "allow", "selectedActionId": answer}); err == nil || len(s.PendingPermissions()) != 1 {
			t.Errorf("invalid answer %q: err=%v pending=%v", answer, err, s.PendingPermissions())
		}
	}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "deny"}); err != nil || len(s.PendingPermissions()) != 0 {
		t.Fatalf("deny: %v", err)
	}
	if err := s.RespondToPermission("q", map[string]any{"behavior": "deny"}); err == nil {
		t.Fatal("duplicate reply accepted")
	}
}

func TestModelFailureBeforeAbortRejection(t *testing.T) {
	t.Setenv("BYSPACE_PI_REFUSE", "abort")
	t.Setenv("BYSPACE_PI_FAIL_BEFORE_REPLY", "1")
	s := probeSession(t, `{}`)
	terminal := make(chan map[string]any, 1)
	s.OnEvent(func(ev map[string]any) {
		if typ, _ := ev["type"].(string); strings.HasPrefix(typ, "byspace_turn_") {
			terminal <- ev
		}
	})
	s.handleRawEvent(map[string]any{"type": "agent_start"})
	if err := s.Abort(t.Context()); err == nil || err.Error() != "stop refused" {
		t.Fatalf("Abort = %v", err)
	}
	select {
	case ev := <-terminal:
		if ev["type"] != "byspace_turn_failed" || ev["error"] != "model failed" {
			t.Fatalf("terminal = %v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing terminal")
	}
}

func TestRejectedAbortPreservesOutcome(t *testing.T) {
	for _, command := range []string{"clear_queue", "abort"} {
		t.Run(command, func(t *testing.T) {
			t.Setenv("BYSPACE_PI_REFUSE", command)
			s := probeSession(t, `{}`)
			var events []map[string]any
			s.OnEvent(func(ev map[string]any) { events = append(events, ev) })
			s.handleRawEvent(map[string]any{"type": "agent_start"})
			if err := s.Abort(t.Context()); err == nil || err.Error() != "stop refused" {
				t.Fatalf("Abort = %v", err)
			}
			want := "byspace_turn_completed"
			if command == "abort" {
				s.handleRawEvent(map[string]any{"type": "message_end", "message": map[string]any{
					"role": "assistant", "stopReason": "error", "errorMessage": "model failed",
				}})
				want = "byspace_turn_failed"
			}
			s.handleRawEvent(map[string]any{"type": "agent_end"})
			s.handleRawEvent(map[string]any{"type": "agent_start"})
			s.handleRawEvent(map[string]any{"type": "agent_end"})
			if got := eventTypes(events); !slices.Equal(got, []string{want, "byspace_turn_completed"}) {
				t.Fatalf("turns = %v, want %s then completed", got, want)
			}
		})
	}
}

func TestBuildLaunchArgsAddsPiFlags(t *testing.T) {
	_, argv := BuildLaunchArgs(LaunchOptions{
		Command:        "pi",
		ProtocolMode:   "rpc",
		ExtensionPaths: []string{"/tmp/ext.mjs"},
	})
	joined := strings.Join(argv, " ")
	if !strings.Contains(joined, "--extension") || !strings.Contains(joined, "--approve") {
		t.Fatalf("pi needs both flags: %s", joined)
	}
	if !strings.Contains(joined, "--mode rpc") {
		t.Fatalf("pi runs in rpc mode: %s", joined)
	}
}

// Pi 1.5.1+ installs its launcher under ~/.pi and a desktop daemon does not inherit the shell
// PATH. A bare `pi` must still resolve to that managed install when the catalog is probed or a
// naming helper starts the CLI directly.
func TestBuildLaunchArgsResolvesPiManagedInstall(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("PI_COMMAND", "")
	t.Setenv("PI_ACP_PI_COMMAND", "")

	dir := filepath.Join(home, ".pi", "agent", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	name, body := "pi", "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		name, body = "pi.cmd", "@exit /b 0\r\n"
	}
	want := filepath.Join(dir, name)
	if err := os.WriteFile(want, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd, _ := BuildLaunchArgs(LaunchOptions{})
	if cmd != want {
		t.Fatalf("command = %q, want the managed install %q", cmd, want)
	}
}

// A compaction the provider ended on its own threshold or on an overflow is the moment a session
// lost its older context: the row carries the reason so the Chief archiver can checkpoint. A
// compaction that failed or was aborted compacted nothing.
func TestPiCompactionEndCarriesWhyTheProviderCompacted(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  map[string]any
		want string
	}{
		{"threshold", map[string]any{"type": "compaction_end", "reason": "threshold"}, "threshold"},
		{"overflow", map[string]any{"type": "compaction_end", "reason": "overflow"}, "overflow"},
		{"manual", map[string]any{"type": "compaction_end", "reason": "manual"}, "manual"},
		{"failed", map[string]any{"type": "compaction_end", "reason": "overflow", "errorMessage": "model refused"}, ""},
		{"aborted", map[string]any{"type": "compaction_end", "reason": "threshold", "aborted": true}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newEventSession(t)
			s.handleRawEvent(map[string]any{"type": "compaction_start", "reason": tc.end["reason"]})
			s.handleRawEvent(tc.end)
			got := s.timeline[0].Item
			if got.Type != "compaction" || got.Status != "completed" || got.CompactionReason != tc.want {
				t.Fatalf("compaction = %+v, want reason %q", got, tc.want)
			}
		})
	}
}

func TestPiCompactionEndCapturesSummaryForHandoff(t *testing.T) {
	s, _ := newEventSession(t)
	s.handleRawEvent(map[string]any{"type": "compaction_start", "reason": "threshold"})
	s.handleRawEvent(map[string]any{
		"type": "compaction_end", "reason": "threshold",
		"result": map[string]any{"summary": "  the ledger uses Postgres  "},
	})
	if got := s.LastCompactionSummary(); got != "the ledger uses Postgres" {
		t.Fatalf("captured summary = %q", got)
	}
	s.handleRawEvent(map[string]any{"type": "compaction_start", "reason": "overflow"})
	s.handleRawEvent(map[string]any{"type": "compaction_end", "reason": "overflow", "aborted": true, "result": map[string]any{"summary": "ignored"}})
	if got := s.LastCompactionSummary(); got != "" {
		t.Fatalf("aborted compaction kept summary %q", got)
	}
}

func TestListImportableSessionsExcludesSubagentsWhileKeepingForks(t *testing.T) {
	tmp := t.TempDir()
	agentDir := filepath.Join(tmp, "agent")
	sessionsDir := filepath.Join(agentDir, "sessions")
	projDir := filepath.Join(sessionsDir, "proj-a")
	subagentOwnershipDir := filepath.Join(agentDir, "subagent-sessions")
	nestedArtifactsDir := filepath.Join(projDir, "subagent-artifacts", "run-1")
	nestedSubagentsDir := filepath.Join(projDir, "subagents")
	for _, dir := range []string{projDir, subagentOwnershipDir, nestedArtifactsDir, nestedSubagentsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)

	workCwd := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workCwd, 0o755); err != nil {
		t.Fatal(err)
	}
	encodedCwd, err := json.Marshal(workCwd)
	if err != nil {
		t.Fatal(err)
	}

	writeJSONL := func(path string, lines ...string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Root session: must appear.
	rootFile := filepath.Join(projDir, "2026-12-17T01-00-00-000Z_01a20000-0000-7000-8000-000000000001.jsonl")
	writeJSONL(rootFile,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000001","cwd":`+string(encodedCwd)+`,"timestamp":"2026-12-17T01:00:00Z"}`,
		`{"type":"message","id":"m1","timestamp":"2026-12-17T01:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Root prompt"}]}}`,
	)

	// 2. Normal user /fork session with parentSession header: must appear.
	forkFile := filepath.Join(projDir, "2026-12-17T01-10-00-000Z_01a20000-0000-7000-8000-000000000002.jsonl")
	writeJSONL(forkFile,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000002","cwd":`+string(encodedCwd)+`,"parentSession":`+string(mustJSONBytes(t, rootFile))+`,"timestamp":"2026-12-17T01:10:00Z"}`,
		`{"type":"message","id":"m2","timestamp":"2026-12-17T01:10:01Z","message":{"role":"user","content":[{"type":"text","text":"Forked prompt"}]}}`,
	)

	// 3. pi-extensions-collection subagent with sub_ id: must be excluded.
	subIDFile := filepath.Join(projDir, "2026-12-17T02-00-00-000Z_sub_b550ad3c51d8.jsonl")
	writeJSONL(subIDFile,
		`{"type":"session","version":3,"id":"sub_b550ad3c51d8","cwd":`+string(encodedCwd)+`,"timestamp":"2026-12-17T02:00:00Z"}`,
		`{"type":"message","id":"m3","timestamp":"2026-12-17T02:00:01Z","message":{"role":"user","content":[{"type":"text","text":"Subagent sub_ prompt"}]}}`,
	)

	// 4. UUID-id child session backed by subagent-sessions/<id>.json sidecar: must be excluded.
	sidecarSubFile := filepath.Join(projDir, "2026-12-17T02-10-00-000Z_01a20000-0000-7000-8000-000000000003.jsonl")
	writeJSONL(sidecarSubFile,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000003","cwd":`+string(encodedCwd)+`,"timestamp":"2026-12-17T02:10:00Z"}`,
		`{"type":"message","id":"m4","timestamp":"2026-12-17T02:10:01Z","message":{"role":"user","content":[{"type":"text","text":"Owned sidecar child"}]}}`,
	)
	if err := os.WriteFile(filepath.Join(subagentOwnershipDir, "01a20000-0000-7000-8000-000000000003.json"), []byte(`{"parentSessionId":"01a20000-0000-7000-8000-000000000001"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. edxeth/pi-subagents child with pi-subagents_launch_metadata custom entry: must be excluded.
	edxethFile := filepath.Join(projDir, "2026-12-17T02-20-00-000Z_01a20000-0000-7000-8000-000000000004.jsonl")
	writeJSONL(edxethFile,
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000004","cwd":`+string(encodedCwd)+`,"parentSession":`+string(mustJSONBytes(t, rootFile))+`,"timestamp":"2026-12-17T02:20:00Z"}`,
		`{"type":"custom","customType":"pi-subagents_launch_metadata","data":{"name":"marker"},"id":"c1","parentId":null,"timestamp":"2026-12-17T02:20:01Z"}`,
		`{"type":"message","id":"m5","timestamp":"2026-12-17T02:20:02Z","message":{"role":"user","content":[{"type":"text","text":"Edxeth child"}]}}`,
	)

	// 6. Nested subagent artifact & subagents dirs: must be excluded.
	writeJSONL(filepath.Join(nestedArtifactsDir, "session.jsonl"),
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000005","cwd":`+string(encodedCwd)+`,"timestamp":"2026-12-17T02:30:00Z"}`,
		`{"type":"message","id":"m6","timestamp":"2026-12-17T02:30:01Z","message":{"role":"user","content":[{"type":"text","text":"Nested artifact"}]}}`,
	)
	writeJSONL(filepath.Join(nestedSubagentsDir, "child.jsonl"),
		`{"type":"session","version":3,"id":"01a20000-0000-7000-8000-000000000006","cwd":`+string(encodedCwd)+`,"timestamp":"2026-12-17T02:40:00Z"}`,
		`{"type":"message","id":"m7","timestamp":"2026-12-17T02:40:01Z","message":{"role":"user","content":[{"type":"text","text":"Nested subagent"}]}}`,
	)

	sessions, err := ListImportableSessions(HistoryOptions{
		SessionDir: sessionsDir,
		Cwd:        workCwd,
		Limit:      50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("got %d sessions, want 2 (root + user fork): %+v", len(sessions), sessions)
	}
	gotIDs := map[string]bool{}
	for _, s := range sessions {
		gotIDs[s.SessionID] = true
	}
	if !gotIDs["01a20000-0000-7000-8000-000000000001"] || !gotIDs["01a20000-0000-7000-8000-000000000002"] {
		t.Fatalf("unexpected remaining session IDs: %+v", gotIDs)
	}

	// Explicit ParseSessionFile still resolves a subagent file when targeted directly.
	parsed, err := ParseSessionFile(subIDFile, time.Now())
	if err != nil || parsed == nil {
		t.Fatalf("ParseSessionFile(subagent) = %+v, err=%v; want non-nil", parsed, err)
	}
}

func mustJSONBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
