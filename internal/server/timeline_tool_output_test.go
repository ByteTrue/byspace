package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const toolOutputReply = "The synthetic commands finished."

type toolOutputCase struct {
	id, status, raw, want string
}

func toolOutputCases() []toolOutputCase {
	const limit = 65_536
	below := "below\n" + strings.Repeat("a", limit-7)
	at := "at\n" + strings.Repeat("界", (limit-4)/3) + "!"
	prefix := "diagnostic\n" + strings.Repeat("x", limit-12)
	return []toolOutputCase{
		{"below", "completed", below, below},
		{"at", "completed", at, at},
		{"above", "failed", prefix + "é", prefix},
	}
}

func checkShellToolOutput(t *testing.T, path string, item map[string]any, c toolOutputCase, status string) {
	t.Helper()
	detail, _ := item["detail"].(map[string]any)
	if item["type"] != "tool_call" || item["callId"] != c.id || item["name"] != "bash" ||
		item["status"] != status || detail["type"] != "shell" || detail["command"] != "synthetic "+c.id {
		t.Fatalf("%s: wrong identity or status for %s: type=%v call=%v name=%v status=%v kind=%v command=%v",
			path, c.id, item["type"], item["callId"], item["name"], item["status"], detail["type"], detail["command"])
	}
	checkText := func(field string, value any) {
		t.Helper()
		got, _ := value.(string)
		t.Logf("%s %s %s %s: source=%d bytes, projected=%d bytes, want=%d",
			path, c.id, status, field, len(c.raw), len(got), len(c.want))
		if !utf8.ValidString(got) || got != c.want {
			t.Errorf("%s %s %s %s: expected an exact valid UTF-8 prefix of %d bytes, got %d bytes",
				path, c.id, status, field, len(c.want), len(got))
		}
	}
	checkText("detail.output", detail["output"])
	if status == "failed" {
		checkText("error", item["error"])
	} else if item["error"] != nil {
		t.Errorf("%s %s %s: unexpected error", path, c.id, status)
	}
}

func projectionBrowserSocket(t *testing.T, ctx context.Context, srv *Server) *websocket.Conn {
	t.Helper()
	httpServer := httptest.NewServer(srv)
	t.Cleanup(httpServer.Close)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpServer.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	ws.SetReadLimit(1 << 20)
	if err := ws.Write(ctx, websocket.MessageText, helloFrame(t)); err != nil {
		t.Fatal(err)
	}
	readUntilSessionType(t, ctx, ws, "status", "server_info")
	return ws
}

func writeToolOutputPiPeer(t *testing.T, cases []toolOutputCase) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses /bin/sh")
	}
	dir := t.TempDir()
	peer := filepath.Join(dir, "pi")
	if err := os.WriteFile(peer, []byte(`#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"type":"prompt"'*)
      printf '%s\n' '{"type":"response","id":"req_1","command":"prompt","success":true,"data":{"agentInvoked":true}}'
      cat "$0.progress"
      while [ ! -f "$0.finish" ]; do sleep 0.01; done
      cat "$0.finish-events"
      ;;
  esac
done
`), 0o700); err != nil {
		t.Fatal(err)
	}

	progress := []map[string]any{{"type": "agent_start"}, {"type": "turn_start"}}
	var finish []map[string]any
	for _, c := range cases {
		start := map[string]any{"type": "tool_execution_start", "toolCallId": c.id, "toolName": "bash", "args": map[string]any{"command": "synthetic " + c.id}}
		result := map[string]any{"content": []any{map[string]any{"type": "text", "text": c.raw}}}
		end := map[string]any{
			"type": "tool_execution_end", "toolCallId": c.id, "toolName": "bash", "result": result, "isError": c.status == "failed",
		}
		progress = append(progress, start)
		if c.status == "failed" {
			// Wait for the client to read the running row before allowing completion.
			progress = append(progress, map[string]any{
				"type": "tool_execution_update", "toolCallId": c.id, "toolName": "bash", "partialResult": result,
			})
			finish = append(finish, end)
		} else {
			progress = append(progress, end)
		}
	}
	finish = append(finish,
		map[string]any{"type": "message_start", "message": map[string]any{"role": "assistant", "content": []any{}}},
		map[string]any{"type": "message_end", "message": map[string]any{
			"role": "assistant", "stopReason": "stop", "content": []any{map[string]any{"type": "text", "text": toolOutputReply}},
		}},
		map[string]any{"type": "turn_end"},
		map[string]any{"type": "agent_end", "willRetry": false},
		map[string]any{"type": "agent_settled"},
	)
	writeToolOutputJSONL(t, peer+".progress", progress)
	writeToolOutputJSONL(t, peer+".finish-events", finish)
	return peer, peer + ".finish"
}

func writeToolOutputJSONL(t *testing.T, path string, events []map[string]any) {
	t.Helper()
	var data strings.Builder
	encoder := json.NewEncoder(&data)
	for _, event := range events {
		if err := encoder.Encode(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte(data.String()), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestToolOutputProjectionLiveAndTimeline(t *testing.T) {
	cases := toolOutputCases()
	peer, finish := writeToolOutputPiPeer(t, cases)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test", PiCommand: peer, SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	ws := projectionBrowserSocket(t, ctx, srv)
	rpc := projectionBrowserSocket(t, ctx, srv)
	created := localRequest(t, ctx, rpc, "agent.create.request", map[string]any{
		"requestId": "create", "config": map[string]any{"provider": "pi", "cwd": t.TempDir()},
	})
	agentID, _ := created["agentId"].(string)
	if created["status"] != "agent_created" || agentID == "" {
		t.Fatalf("create failed: %v", created)
	}
	localRequest(t, ctx, ws, "agent.timeline.set_subscription.request", map[string]any{
		"requestId": "subscribe", "agentIds": []string{agentID},
	})

	sendSessionFrame(t, ctx, rpc, map[string]any{
		"type": "agent.message.send.request", "requestId": "prompt", "agentId": agentID,
		"messageId": "synthetic-prompt", "text": "Run the synthetic commands.",
	})
	fetch := func(path string) []any {
		t.Helper()
		page := localRequest(t, ctx, rpc, "agent.timeline.get.request", map[string]any{
			"requestId": path, "agentId": agentID, "direction": "tail", "limit": 8,
		})
		rows, _ := page["entries"].([]any)
		if page["error"] != nil {
			t.Fatalf("%s failed: %v", path, page["error"])
		}
		return rows
	}

	above := cases[2]
	var finished []map[string]any
	for {
		frame := readUntilSessionType(t, ctx, ws, "agent_stream", "")
		event := frame["event"].(map[string]any)
		item, _ := event["item"].(map[string]any)
		detail, _ := item["detail"].(map[string]any)
		if item["callId"] == above.id && detail["output"] != "" {
			checkShellToolOutput(t, "live", item, above, "running")
			break
		}
		if item["type"] == "tool_call" && item["status"] != "running" {
			finished = append(finished, item)
		}
	}
	rows := fetch("running timeline")
	if len(rows) != 4 {
		t.Fatalf("running timeline has %d rows, want prompt and all three tools", len(rows))
	}
	checkShellToolOutput(t, "running timeline", entryItem(t, rows[3]), above, "running")

	if err := os.WriteFile(finish, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var reply any
	for {
		frame := readUntilSessionType(t, ctx, ws, "agent_stream", "")
		event := frame["event"].(map[string]any)
		if event["type"] == "turn_completed" {
			break
		}
		item, _ := event["item"].(map[string]any)
		switch item["type"] {
		case "tool_call":
			if item["status"] != "running" {
				finished = append(finished, item)
			}
		case "assistant_message":
			reply = item["text"]
		}
	}
	if len(finished) != len(cases) || reply != toolOutputReply {
		t.Fatalf("live stream delivered %d tool completions and reply %q", len(finished), reply)
	}
	for i, c := range cases {
		checkShellToolOutput(t, "live", finished[i], c, c.status)
	}

	rows = fetch("completed timeline")
	if len(rows) != 5 || entryItem(t, rows[0])["text"] != "Run the synthetic commands." || entryItem(t, rows[4])["text"] != toolOutputReply {
		t.Fatalf("completed timeline with %d rows did not retain prompt, tools, and reply", len(rows))
	}
	for i, c := range cases {
		checkShellToolOutput(t, "completed timeline", entryItem(t, rows[i+1]), c, c.status)
	}
}

func TestToolOutputProjectionReopenedTimeline(t *testing.T) {
	cases := toolOutputCases()
	path := filepath.Join(t.TempDir(), "pi-session.jsonl")
	const prompt = "Run the synthetic commands."
	var transcript []map[string]any
	addMessage := func(id string, message map[string]any) {
		transcript = append(transcript, map[string]any{
			"type": "message", "id": id, "timestamp": "2026-01-01T00:00:00Z", "message": message,
		})
	}
	addMessage("prompt", map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": prompt}}})
	for _, c := range cases {
		addMessage("call-"+c.id, map[string]any{"role": "assistant", "content": []any{map[string]any{
			"type": "toolCall", "id": c.id, "name": "bash", "arguments": map[string]any{"command": "synthetic " + c.id},
		}}})
		addMessage("result-"+c.id, map[string]any{
			"role": "toolResult", "toolCallId": c.id, "toolName": "bash", "isError": c.status == "failed",
			"content": []any{map[string]any{"type": "text", "text": c.raw}},
		})
	}
	addMessage("reply", map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": toolOutputReply}}})
	writeToolOutputJSONL(t, path, transcript)
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	rec := storedAgent(t, srv, "agent_tool_output", "pi", path)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	ws := projectionBrowserSocket(t, ctx, srv)

	fetch := func(direction string, cursor any, start, end int) ([]any, any) {
		t.Helper()
		page := localRequest(t, ctx, ws, "agent.timeline.get.request", map[string]any{
			"requestId": direction, "agentId": rec.ID, "direction": direction, "cursor": cursor, "limit": 2,
		})
		rows, _ := page["entries"].([]any)
		startCursor, _ := page["startCursor"].(map[string]any)
		endCursor, _ := page["endCursor"].(map[string]any)
		epoch, _ := page["epoch"].(string)
		minSeq, maxSeq, nextSeq := responseWindow(t, page)
		if page["error"] != nil || len(rows) != end-start+1 ||
			page["hasOlder"] != (start > 1) || page["hasNewer"] != (end < 5) ||
			minSeq != 1 || maxSeq != 5 || nextSeq != 6 ||
			startCursor["seq"] != float64(start) || endCursor["seq"] != float64(end) ||
			epoch == "" || startCursor["epoch"] != epoch || endCursor["epoch"] != epoch {
			t.Fatalf("%s page: rows=%d cursors=%v to %v older=%v newer=%v window=%v error=%v",
				direction, len(rows), startCursor, endCursor, page["hasOlder"], page["hasNewer"], page["window"], page["error"])
		}
		for i, row := range rows {
			entry := row.(map[string]any)
			seq := float64(start + i)
			if entry["seqStart"] != seq || entry["seqEnd"] != seq {
				t.Fatalf("%s row %d has range %v..%v", direction, start+i, entry["seqStart"], entry["seqEnd"])
			}
		}
		t.Logf("reopened %s: cursors=%d..%d rows=%d hasOlder=%v hasNewer=%v", direction, start, end, len(rows), page["hasOlder"], page["hasNewer"])
		return rows, startCursor
	}

	tail, cursor := fetch("tail", nil, 4, 5)
	checkShellToolOutput(t, "reopened tail", entryItem(t, tail[0]), cases[2], cases[2].status)
	reply := entryItem(t, tail[1])
	if reply["type"] != "assistant_message" || reply["text"] != toolOutputReply {
		t.Fatal("reopened tail lost the final reply")
	}
	older, cursor := fetch("before", cursor, 2, 3)
	for i, item := range older {
		checkShellToolOutput(t, "reopened older page", entryItem(t, item), cases[i], cases[i].status)
	}
	first, _ := fetch("before", cursor, 1, 1)
	user := entryItem(t, first[0])
	if user["type"] != "user_message" || user["text"] != prompt {
		t.Fatal("reopened history lost the original prompt")
	}
}
