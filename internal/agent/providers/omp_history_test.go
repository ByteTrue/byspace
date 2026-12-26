package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOMPLoadNativeHistoryMapsMessagesInOrder(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"sessionId": "s1", "sessionFile": "s1.jsonl", "sessionName": "restored", "thinkingLevel": "high", "model": map[string]any{"id": "native-model"}, "messages": []any{
		map[string]any{"role": "user", "content": "hello"},
		map[string]any{"role": "assistant", "responseId": "r1", "content": []any{map[string]any{"type": "thinking", "thinking": "plan"}, map[string]any{"type": "text", "text": "answer"}}},
		map[string]any{"role": "toolResult", "toolCallId": "tool-1", "toolName": "read", "content": map[string]any{"content": "done"}},
	}}}
	s := &OMPManagedSession{transport: transport, timeline: []sdk.TimelineEntry{}, providerID: "omp"}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.model != "native-model" || s.thinking != "high" || s.sessionName != "restored" {
		t.Fatalf("state model=%q thinking=%q name=%q", s.model, s.thinking, s.sessionName)
	}
	entries := s.Timeline()
	if len(entries) != 4 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Item.Type != "user_message" || entries[1].Item.Type != "reasoning" || entries[2].Item.Type != "assistant_message" || entries[3].Item.Type != "tool_call" {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Seq != 1 || entries[3].Seq != 4 {
		t.Fatalf("sequence=%+v", entries)
	}
}

func TestOMPLoadNativeHistoryKeepsTimestampsAndFoldsToolResults(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"sessionId": "s1", "sessionFile": "s1.jsonl", "messages": []any{
		map[string]any{"role": "user", "timestamp": "2025-02-03T04:05:06Z", "content": "run it"},
		map[string]any{"role": "assistant", "timestamp": "2025-02-03T04:05:07Z", "responseId": "r1", "content": []any{map[string]any{"type": "toolCall", "id": "tool-1", "name": "read", "arguments": map[string]any{"path": "a.go"}}}},
		map[string]any{"role": "toolResult", "timestamp": "2025-02-03T04:05:08Z", "toolCallId": "tool-1", "toolName": "read", "content": map[string]any{"content": "source"}},
	}}}
	s := &OMPManagedSession{transport: transport, timeline: []sdk.TimelineEntry{}}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries := s.Timeline()
	if len(entries) != 2 {
		t.Fatalf("tool result should update its call, got %d entries: %+v", len(entries), entries)
	}
	if entries[0].Timestamp != "2025-02-03T04:05:06Z" || entries[1].Timestamp != "2025-02-03T04:05:07Z" {
		t.Fatalf("native timestamps were not retained: %+v", entries)
	}
	if entries[1].Item.Type != "tool_call" || entries[1].Item.CallID != "tool-1" || entries[1].Item.Status != "completed" || entries[1].Item.Detail == nil {
		t.Fatalf("tool result did not fold into owning call: %+v", entries[1])
	}
}

func TestOMPLoadNativeHistoryMapsPersistedRecords(t *testing.T) {
	transport := &ompTestTransport{response: map[string]any{"sessionId": "s1", "sessionFile": "s1.jsonl", "tokens": map[string]any{"input": float64(31), "output": float64(7)}, "cost": float64(0.25), "messages": []any{
		map[string]any{"type": "compaction", "timestamp": "2025-02-03T04:05:08Z", "tokensBefore": float64(42000), "summary": "kept context"},
		map[string]any{"type": "todo", "timestamp": "2025-02-03T04:05:09Z", "items": []any{map[string]any{"content": "ship", "status": "completed"}}},
		map[string]any{"type": "custom_message", "timestamp": "2025-02-03T04:05:10Z", "customType": "omp.test", "display": true, "content": "custom"},
		map[string]any{"type": "metrics", "usage": map[string]any{"input": float64(31), "output": float64(7), "cost": float64(0.25)}},
	}}}
	s := &OMPManagedSession{transport: transport, timeline: []sdk.TimelineEntry{}}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries := s.Timeline()
	if len(entries) != 3 {
		t.Fatalf("entries=%+v", entries)
	}
	if entries[0].Item.Type != "compaction" || entries[0].Item.PreTokens != 42000 || entries[1].Item.Type != "todo" || entries[2].Item.Type != "custom_message" || entries[2].Item.CustomType != "omp.test" {
		t.Fatalf("persisted records were not restored: %+v", entries)
	}
	usage := s.Usage(context.Background())
	if usage == nil || usage.InputTokens != 31 || usage.OutputTokens != 7 || usage.TotalCostUSD != 0.25 {
		t.Fatalf("usage metrics were not restored: %+v", usage)
	}
}

func TestListOMPSessionsReadsNativeFilesWithoutChangingThem(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "-work", "2025-02-03T04-05-00Z_session-1.jsonl")
	content := "{\"type\":\"title\",\"title\":\"Persisted title\"}\n" +
		"{\"type\":\"session\",\"version\":3,\"id\":\"session-1\",\"timestamp\":\"2025-02-03T04:05:00Z\",\"cwd\":\"/work/repo\"}\n" +
		"{\"type\":\"message\",\"timestamp\":\"2025-02-03T04:05:01Z\",\"message\":{\"role\":\"user\",\"content\":\"first task\"}}\n" +
		"{\"type\":\"message\",\"timestamp\":\"2025-02-03T04:05:02Z\",\"message\":{\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"done\"}]}}\n" +
		"{\"type\":\"message\",\"timestamp\":\"2025-02-03T04:05:03Z\",\"message\":{\"role\":\"user\",\"content\":\"follow up\"}}\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ListOMPSessions(root, "/work/repo", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ProviderHandleID != path || got[0].SessionID != "session-1" || got[0].Title != "Persisted title" || got[0].MessageCount != 3 || got[0].FirstPromptPreview == nil || *got[0].FirstPromptPreview != "first task" || got[0].LastPromptPreview == nil || *got[0].LastPromptPreview != "follow up" || got[0].LastActivityAt != "2025-02-03T04:05:03Z" {
		t.Fatalf("sessions=%+v", got)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("listing changed the persisted OMP session")
	}
}

func TestListOMPProviderSessionsUsesOMPHomeWithoutStartingOMP(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "agent", "sessions", "project", "session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"type\":\"session\",\"id\":\"native-1\",\"cwd\":\"/repo\"}\n{\"type\":\"message\",\"timestamp\":\"2025-01-01T00:00:00Z\",\"message\":{\"role\":\"user\",\"content\":\"hello\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ListOMPProviderSessions(LaunchConfig{Provider: "omp", Env: []string{"OMP_HOME=" + root}}, "/repo", 10)
	if err != nil || len(got) != 1 || got[0].ProviderHandleID != path || got[0].SessionID != "native-1" {
		t.Fatalf("sessions=%+v err=%v", got, err)
	}
}

func TestOMPNativeHistoryReadsWithoutStartingTurnOrSendingPrompt(t *testing.T) {
	requests := make(chan map[string]any, 4)
	transport := &ompTestTransport{response: map[string]any{"sessionId": "s1", "sessionFile": "s1.jsonl", "messages": []any{map[string]any{"role": "user", "content": "existing"}}}, requests: requests}
	s := &OMPManagedSession{transport: transport, timeline: []sdk.TimelineEntry{}, status: "idle", finish: closedSignal()}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	turnID, turnToken := s.ActiveTurn()
	if s.Status() != "idle" || turnID != "" || turnToken != "" || s.StreamSeq() != 1 {
		t.Fatalf("history hydration changed interactive state: status=%q turn=%q token=%q seq=%d", s.Status(), turnID, turnToken, s.StreamSeq())
	}
	if got := <-requests; got["type"] != "get_state" {
		t.Fatalf("first request=%v", got)
	}
	if got := <-requests; got["type"] != "get_messages" {
		t.Fatalf("second request=%v", got)
	}
	if got := <-requests; got["type"] != "get_subagents" {
		t.Fatalf("third request=%v", got)
	}
	if len(requests) != 0 {
		t.Fatalf("history hydration sent extra native operations")
	}
}
