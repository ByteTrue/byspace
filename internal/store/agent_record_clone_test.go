package store

import (
	"reflect"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func recordWithEveryReferenceField() AgentRecord {
	str := func(v string) *string { return &v }
	duration := int64(32)
	return AgentRecord{
		ProviderHistory: &ProviderHistory{
			Prefix: []sdk.TimelineEntry{
				{Item: sdk.TimelineItem{Type: "todo", Items: []sdk.TaskItem{{Text: "review"}}}},
				{Item: sdk.TimelineItem{Type: "tool_call", Error: map[string]any{"message": "failed"}}},
			},
			Snapshot: []sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "assistant_message", DurationMs: &duration}}},
		},
		ID:                "agt_1",
		ParentAgentID:     str("parent"),
		LastUserMessageAt: str("2026-01-01T00:00:00Z"),
		Title:             str("title"),
		Labels:            map[string]string{"team": "core"},
		Metadata:          map[string]any{"card": map[string]any{"nested": []any{true}}},
		LastModeID:        str("mode"),
		Config: &AgentConfig{
			ModeID:           str("mode"),
			Model:            str("model"),
			ThinkingOptionID: str("think"),
			SystemPrompt:     str("prompt"),
			FeatureValues:    map[string]any{"nested": map[string]any{"level": 1.0}, "list": []any{"a"}},
			ProviderOptions:  map[string]any{"flag": true},
			MCPServers: map[string]sdk.MCPServerConfig{
				"hub": {
					Type:    "stdio",
					Command: "byspace",
					Args:    []string{"mcp-hub", "serve"},
					Env:     map[string]string{"A": "1"},
					Headers: map[string]string{"H": "2"},
				},
			},
			Env: map[string]string{"BYSPACE_HOME": "/tmp/home"},
		},
		CapabilitySnapshot: &sdk.CapabilitySnapshot{
			AdapterKey: "observed", Capabilities: sdk.AgentCapabilities{CanSelectModel: true},
			Modes: []sdk.ModeDefinition{{ID: "ask", Label: "Ask"}},
		},
		RuntimeInfo: &AgentRuntimeInfo{
			Provider:  "pi",
			SessionID: str("sess"),
			Model:     str("model"),
			ModeID:    str("mode"),
			Extra:     map[string]any{"items": []any{1.0}},
		},
		Persistence: &AgentPersistenceHandle{
			Provider:     "pi",
			SessionID:    "sess",
			NativeHandle: "handle",
			Metadata:     map[string]any{"key": "value"},
		},
		LastError:          str("boom"),
		AttentionReason:    str("permission"),
		AttentionTimestamp: str("2026-01-02T00:00:00Z"),
		ArchivedAt:         str("2026-01-03T00:00:00Z"),
	}
}

func TestAgentRecordCloneIsDeep(t *testing.T) {
	rec := recordWithEveryReferenceField()
	clone := rec.Clone()

	*clone.ParentAgentID = "changed"
	*clone.LastUserMessageAt = "changed"
	*clone.Title = "changed"
	clone.Labels["team"] = "changed"
	clone.Metadata["card"].(map[string]any)["nested"].([]any)[0] = false
	*clone.LastModeID = "changed"
	*clone.Config.ModeID = "changed"
	*clone.Config.Model = "changed"
	*clone.Config.ThinkingOptionID = "changed"
	*clone.Config.SystemPrompt = "changed"
	clone.Config.FeatureValues["nested"].(map[string]any)["level"] = 2.0
	clone.Config.FeatureValues["list"].([]any)[0] = "changed"
	clone.Config.ProviderOptions["flag"] = false
	hub := clone.Config.MCPServers["hub"]
	hub.Args[0] = "changed"
	hub.Env["A"] = "changed"
	hub.Headers["H"] = "changed"
	clone.Config.MCPServers["hub"] = hub
	clone.Config.Env["BYSPACE_HOME"] = "changed"
	clone.CapabilitySnapshot.Capabilities.CanSelectModel = false
	clone.CapabilitySnapshot.Modes[0].ID = "changed"
	*clone.RuntimeInfo.SessionID = "changed"
	*clone.RuntimeInfo.Model = "changed"
	*clone.RuntimeInfo.ModeID = "changed"
	clone.RuntimeInfo.Extra["items"].([]any)[0] = 2.0
	clone.ProviderHistory.Prefix[0].Item.Items[0].Completed = true
	clone.ProviderHistory.Prefix[1].Item.Error.(map[string]any)["message"] = "changed"
	*clone.ProviderHistory.Snapshot[0].Item.DurationMs = 0
	clone.Persistence.Metadata["key"] = "changed"
	*clone.LastError = "changed"
	*clone.AttentionReason = "changed"
	*clone.AttentionTimestamp = "changed"
	*clone.ArchivedAt = "changed"

	if want := recordWithEveryReferenceField(); !reflect.DeepEqual(rec, want) {
		t.Fatalf("clone shares state with the original:\n got %+v\nwant %+v", rec, want)
	}
}

func TestAgentRecordCloneKeepsNilFieldsNil(t *testing.T) {
	clone := AgentRecord{ID: "agt_1"}.Clone()
	if clone.Labels != nil || clone.Config != nil || clone.RuntimeInfo != nil || clone.Persistence != nil || clone.Title != nil || clone.CapabilitySnapshot != nil {
		t.Fatalf("clone allocated fields the original left nil: %+v", clone)
	}
}
