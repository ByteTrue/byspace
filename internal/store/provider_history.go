package store

import (
	"reflect"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ProviderHistory belongs to the BySpace chat, not to any native provider session.
// Private context never enters the public snapshot or a user timeline row.
type ProviderHistory struct {
	Previous       []PreviousProviderSession `json:"previous"`
	Prefix         []sdk.TimelineEntry       `json:"prefix"`
	Snapshot       []sdk.TimelineEntry       `json:"snapshot"`
	Context        string                    `json:"context"`
	ContextPending bool                      `json:"contextPending"`
	// A durable attempt without a durable outcome makes restoration uncertain.
	ContextAttemptID string `json:"contextAttemptId,omitempty"`
}

type PreviousProviderSession struct {
	Provider    string                  `json:"provider"`
	Persistence *AgentPersistenceHandle `json:"persistence,omitempty"`
	SwitchedAt  string                  `json:"switchedAt"`
}

// SameSegment compares the frozen prefix, prior owners and handoff journal.
// Snapshot grows as the current session produces rows; it is not its identity.
func (a *ProviderHistory) SameSegment(b *ProviderHistory) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Context == b.Context &&
		a.ContextPending == b.ContextPending &&
		a.ContextAttemptID == b.ContextAttemptID &&
		reflect.DeepEqual(a.Prefix, b.Prefix) &&
		reflect.DeepEqual(a.Previous, b.Previous)
}

func (h *ProviderHistory) clone() *ProviderHistory {
	if h == nil {
		return nil
	}
	out := *h
	out.Previous = append([]PreviousProviderSession(nil), h.Previous...)
	for i := range out.Previous {
		out.Previous[i].Persistence = out.Previous[i].Persistence.clone()
	}
	out.Prefix = cloneHistory(h.Prefix)
	out.Snapshot = cloneHistory(h.Snapshot)
	return &out
}

func cloneHistory(rows []sdk.TimelineEntry) []sdk.TimelineEntry {
	out := append([]sdk.TimelineEntry(nil), rows...)
	for i := range out {
		out[i].Item.Metadata = cloneAnyMap(out[i].Item.Metadata)
		out[i].Item.Detail = cloneAny(out[i].Item.Detail)
		out[i].Item.Details = cloneAny(out[i].Item.Details)
	}
	return out
}
