package store

import (
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestProviderHistoryComparesFrozenToolDataAsStored(t *testing.T) {
	detail := map[string]any{"type": "shell", "exitCode": 17, "args": []string{"status"}}
	tool := sdk.TimelineItem{Type: "tool_call", CallID: "source:1", Name: "run", Status: "completed", Detail: detail}
	history := &ProviderHistory{Prefix: []sdk.TimelineEntry{{Seq: 1, Item: tool}}}
	rec := AgentRecord{ID: "switched", Cwd: t.TempDir(), Provider: "target", ProviderHistory: history}
	s := New(t.TempDir())
	if err := s.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	saved, err := s.GetAgent(rec.ID)
	if err != nil || saved == nil || saved.ProviderHistory == nil {
		t.Fatalf("reload: %+v, %v", saved, err)
	}
	if !saved.ProviderHistory.SameSegment(history) {
		t.Error("JSON numeric and array representations changed the session owner")
	}
	detail["exitCode"] = 1
	if saved.ProviderHistory.SameSegment(history) {
		t.Fatal("a changed tool result was treated as the same frozen prefix")
	}
}

func TestProviderHistoryPreservesFrozenRowsAfterReload(t *testing.T) {
	for _, item := range []sdk.TimelineItem{
		{Type: "custom_message", CustomType: "byspace-provider-switch", Display: true, Content: "Switched", Details: map[string]any{"fromProvider": "source", "toProvider": "target"}},
		{Type: "tool_call", CallID: "child", Name: "run", Status: "completed", Metadata: map[string]any{"parentToolCallId": "parent"}},
		{Type: "todo", Items: []sdk.TaskItem{{Text: "complete the handoff", Completed: true}}},
		{Type: "compaction", Status: "completed", Trigger: "manual", PreTokens: 123},
	} {
		t.Run(item.Type, func(t *testing.T) {
			home := t.TempDir()
			rows := []sdk.TimelineEntry{{Seq: 1, Item: item}}
			history := &ProviderHistory{ContextPending: true, Prefix: rows, Snapshot: rows}
			rec := AgentRecord{ID: "switched", Cwd: t.TempDir(), Provider: "target", ProviderHistory: history}
			if err := New(home).UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			reloaded, err := New(home).GetAgent(rec.ID)
			if err != nil || reloaded == nil || reloaded.ProviderHistory == nil {
				t.Fatalf("reload: %+v, %v", reloaded, err)
			}
			got := reloaded.ProviderHistory
			if !got.SameSegment(history) || !reflect.DeepEqual(got, history) {
				t.Fatalf("frozen row changed on disk: %+v, want %+v", got.Prefix, rows)
			}
		})
	}
}
