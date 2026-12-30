package store

import (
	"maps"
	"slices"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Clone returns a deep copy of the record: every map, slice and pointer the
// record owns is copied, so the copy can be read or changed while another
// goroutine still holds the original. Values held in any fields are copied
// when they are JSON containers; any other value, such as a usage snapshot
// owned by a session, is shared and must be replaced rather than changed in
// place.
func (r AgentRecord) Clone() AgentRecord {
	out := r
	if r.Rewind != nil {
		v := *r.Rewind
		out.Rewind = &v
	}
	out.RewindReceipts = slices.Clone(r.RewindReceipts)
	out.ParentAgentID = cloneStringPtr(r.ParentAgentID)
	out.ChiefReviewKey = cloneStringPtr(r.ChiefReviewKey)
	out.LastUserMessageAt = cloneStringPtr(r.LastUserMessageAt)
	out.Title = cloneStringPtr(r.Title)
	out.Labels = maps.Clone(r.Labels)
	out.Metadata = cloneAnyMap(r.Metadata)
	out.LastModeID = cloneStringPtr(r.LastModeID)
	out.Config = r.Config.clone()
	out.RuntimeInfo = r.RuntimeInfo.clone()
	if r.CapabilitySnapshot != nil {
		capabilities := *r.CapabilitySnapshot
		capabilities.Modes = slices.Clone(capabilities.Modes)
		out.CapabilitySnapshot = &capabilities
	}
	out.Persistence = r.Persistence.clone()
	out.ProviderHistory = r.ProviderHistory.clone()
	out.LastError = cloneStringPtr(r.LastError)
	out.AttentionReason = cloneStringPtr(r.AttentionReason)
	out.AttentionTimestamp = cloneStringPtr(r.AttentionTimestamp)
	out.ArchivedAt = cloneStringPtr(r.ArchivedAt)
	return out
}

func (c *AgentConfig) clone() *AgentConfig {
	if c == nil {
		return nil
	}
	out := *c
	out.ModeID = cloneStringPtr(c.ModeID)
	out.Model = cloneStringPtr(c.Model)
	out.ThinkingOptionID = cloneStringPtr(c.ThinkingOptionID)
	out.SystemPrompt = cloneStringPtr(c.SystemPrompt)
	out.FeatureValues = cloneAnyMap(c.FeatureValues)
	out.ProviderOptions = cloneAnyMap(c.ProviderOptions)
	out.MCPServers = cloneMCPServers(c.MCPServers)
	out.Env = maps.Clone(c.Env)
	return &out
}

func (i *AgentRuntimeInfo) clone() *AgentRuntimeInfo {
	if i == nil {
		return nil
	}
	out := *i
	out.SessionID = cloneStringPtr(i.SessionID)
	out.Model = cloneStringPtr(i.Model)
	out.ThinkingOptionID = cloneStringPtr(i.ThinkingOptionID)
	out.ModeID = cloneStringPtr(i.ModeID)
	out.Extra = cloneAnyMap(i.Extra)
	return &out
}

func (p *AgentPersistenceHandle) clone() *AgentPersistenceHandle {
	if p == nil {
		return nil
	}
	out := *p
	out.Metadata = cloneAnyMap(p.Metadata)
	return &out
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneMCPServers(in map[string]sdk.MCPServerConfig) map[string]sdk.MCPServerConfig {
	if in == nil {
		return nil
	}
	out := make(map[string]sdk.MCPServerConfig, len(in))
	for name, cfg := range in {
		cfg.Args = slices.Clone(cfg.Args)
		cfg.Env = maps.Clone(cfg.Env)
		cfg.Headers = maps.Clone(cfg.Headers)
		out[name] = cfg
	}
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneAnyMap(t)
	case map[string]string:
		return maps.Clone(t)
	case []any:
		if t == nil {
			return v
		}
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = cloneAny(item)
		}
		return out
	case []string:
		return slices.Clone(t)
	case []byte:
		return slices.Clone(t)
	default:
		return v
	}
}
