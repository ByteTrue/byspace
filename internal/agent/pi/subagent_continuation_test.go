package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func continuationTranscript() []string {
	return []string{
		`{"type":"message","id":"a","parentId":null,"timestamp":"2026-12-12T05:13:48Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"call1","name":"subagent","arguments":{"agent":"explore","description":"Compare workspace controls","task":"Compare controls"}}]}}`,
		`{"type":"message","id":"b","parentId":"a","timestamp":"2026-12-12T05:13:49Z","message":{"role":"toolResult","toolName":"subagent","toolCallId":"call1","details":{"id":"first","status":"running","sessionId":"child"}}}`,
		`{"type":"custom_message","id":"c","parentId":"b","timestamp":"2026-12-12T05:25:08Z","customType":"subagent-notify","details":{"id":"first","sessionId":"child","status":"failed","limitReason":"max_turns","partial":true}}`,
		`{"type":"message","id":"d","parentId":"c","timestamp":"2026-12-12T05:25:36Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"call2","name":"subagent_steer","arguments":{"id":"first","message":"Continue then deliver report"}}]}}`,
		`{"type":"message","id":"e","parentId":"d","timestamp":"2026-12-12T05:25:37Z","message":{"role":"toolResult","toolName":"subagent_steer","toolCallId":"call2","details":{"id":"continued","status":"running","sessionId":"child","revivedFrom":"first"}}}`,
		`{"type":"custom_message","id":"f","parentId":"e","timestamp":"2026-12-12T05:28:31Z","customType":"subagent-notify","details":{"id":"continued","sessionId":"child","revivedFrom":"first","status":"succeeded","description":"Continue Compare workspace controls","sessionFile":"child.jsonl","cwd":"/repo"}}`,
	}
}

// Replay the same persisted messages through either history restoration or their native RPC
// envelopes: the two paths must describe the same child, including while a continuation runs.
func replaySubagentTranscript(t *testing.T, rows []string, live bool) (*Session, []SubagentDescriptor) {
	t.Helper()
	s := &Session{activeTextIdx: -1, activeThinkIdx: -1, subagents: make(map[string]SubagentDescriptor), toolArgsByID: make(map[string]any), toolIndexByID: make(map[string]int)}
	if !live {
		path := filepath.Join(t.TempDir(), "parent.jsonl")
		if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		s.restoreSubagents(path)
		return s, nil
	}
	var updates []SubagentDescriptor
	s.eventSubscribers = make(map[int]func(map[string]any))
	t.Cleanup(s.OnEvent(func(event map[string]any) {
		if event["type"] == "byspace_provider_subagents" {
			if sub, ok := event["subagent"].(SubagentDescriptor); ok {
				updates = append(updates, sub)
			}
		}
	}))
	s.frames = sdk.NewStreamFrames(s.flushFramesOnTimer)
	t.Cleanup(s.frames.Stop)
	for _, row := range rows {
		var entry map[string]any
		if err := json.Unmarshal([]byte(row), &entry); err != nil {
			t.Fatal(err)
		}
		msg, _ := entry["message"].(map[string]any)
		switch msg["role"] {
		case "assistant":
			blocks, _ := msg["content"].([]any)
			for _, raw := range blocks {
				call, _ := raw.(map[string]any)
				name, _ := call["name"].(string)
				if call["type"] == "toolCall" && strings.HasPrefix(name, "subagent") {
					s.handleRawEvent(map[string]any{"type": "tool_execution_start", "toolCallId": call["id"], "toolName": name, "args": call["arguments"]})
				}
			}
		case "toolResult":
			name, _ := msg["toolName"].(string)
			if strings.HasPrefix(name, "subagent") {
				s.handleRawEvent(map[string]any{"type": "tool_execution_end", "toolCallId": msg["toolCallId"], "toolName": name, "isError": msg["isError"], "result": msg})
			}
		default:
			if entry["customType"] == "subagent-notify" || entry["customType"] == "subagent-exit" {
				s.handleRawEvent(map[string]any{"type": "message_end", "message": map[string]any{"role": "custom", "customType": entry["customType"], "details": entry["details"]}})
			}
		}
	}
	return s, updates
}

func TestSubagentContinuationKeepsOneSession(t *testing.T) {
	rows := continuationTranscript()
	lateExit := `{"type":"custom_message","id":"g","parentId":"f","timestamp":"2026-12-12T05:29:00Z","customType":"subagent-notify","details":{"id":"first","sessionId":"child","status":"failed"}}`
	for _, tc := range []struct {
		name   string
		rows   []string
		status string
	}{
		{"failed initial execution", rows[:3], "failed"},
		{"running continuation", rows[:5], "running"},
		{"completed continuation", rows, "completed"},
		{"late prior exit", append(append([]string{}, rows...), lateExit), "completed"},
	} {
		for _, live := range []bool{false, true} {
			mode := "history/"
			if live {
				mode = "live/"
			}
			t.Run(mode+tc.name, func(t *testing.T) {
				s, updates := replaySubagentTranscript(t, tc.rows, live)
				if live && tc.status == "completed" {
					wantStatuses := []string{"running", "failed", "running", "completed"}
					if len(updates) != len(wantStatuses) {
						t.Fatalf("expected %v updates for the merged session, got: %+v", wantStatuses, updates)
					}
					for i, want := range wantStatuses {
						if updates[i].ID != "first" || updates[i].Status != want {
							t.Fatalf("update[%d] = (%q, %q), want (\"first\", %q)", i, updates[i].ID, updates[i].Status, want)
						}
					}
					last := updates[len(updates)-1]
					if last.Description == nil || *last.Description != "Compare workspace controls" {
						t.Fatalf("live completion must publish the merged session descriptor: %+v", last)
					}
				}
				children := s.ListSubagents("parent")
				if len(children) != 1 || children[0].Status != tc.status {
					t.Fatalf("continuation must update one native child: %+v", children)
				}
				ids := []string{"first"}
				if len(tc.rows) >= 5 {
					ids = append(ids, "continued")
				}
				for _, id := range ids {
					child, ok := s.GetSubagent("parent", id)
					if !ok || child.ID != "first" || child.Status != tc.status {
						t.Fatalf("opening via %q must resolve the current session: %+v, found=%t", id, child, ok)
					}
					if child.ToolCallID == nil || *child.ToolCallID != "call1" || child.Description == nil || *child.Description != "Compare workspace controls" {
						t.Fatalf("the original launch binding and label must survive continuation: %+v", child)
					}
					if !live && child.CreatedAt != "2026-12-12T05:13:49Z" {
						t.Fatalf("continuation changed the original creation time: %q", child.CreatedAt)
					}
					if tc.status == "completed" && (child.SessionFile != "child.jsonl" || child.Cwd == nil || *child.Cwd != "/repo") {
						t.Fatalf("completion metadata was lost: %+v", child)
					}
				}
			})
		}
	}
}
