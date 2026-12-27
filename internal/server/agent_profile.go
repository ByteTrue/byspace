package server

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

// AgentProfileSummary is the launch summary visible to Agent creators and configuration readers. Only the daemon
// needs the creation-only system prompt to start a worker.
type AgentProfileSummary struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	Icon             string         `json:"icon,omitempty"`
	Color            string         `json:"color,omitempty"`
	Provider         string         `json:"provider"`
	Model            string         `json:"model,omitempty"`
	ModeID           string         `json:"modeId,omitempty"`
	ThinkingOptionID string         `json:"thinkingOptionId,omitempty"`
	FeatureValues    map[string]any `json:"featureValues,omitempty"`
	Tier             string         `json:"tier,omitempty"`
	Notes            string         `json:"notes,omitempty"`
	HasSystemPrompt  bool           `json:"hasSystemPrompt"`
}

type agentProfile struct {
	AgentProfileSummary
	SystemPrompt string `json:"systemPrompt"`
}

func profileValue(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func (s *Server) agentProfiles(target string) ([]agentProfile, error) {
	raw := s.store.LoadDaemonConfig()["agentProfiles"]
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var profiles []agentProfile
	if _, keyed := raw.(map[string]any); keyed {
		var entries map[string]agentProfile
		if err := json.Unmarshal(data, &entries); err != nil {
			return nil, fmt.Errorf("invalid Agent profiles: %w", err)
		}
		for _, key := range slices.Sorted(maps.Keys(entries)) {
			p := entries[key]
			p.Name = firstNonEmptyTrimmed(p.Name, key)
			p.ID = firstNonEmptyTrimmed(p.ID, key)
			profiles = append(profiles, p)
		}
	} else if err := json.Unmarshal(data, &profiles); err != nil {
		return nil, fmt.Errorf("invalid Agent profiles: %w", err)
	}
	var matches []agentProfile
	for _, p := range profiles {
		p.ID = strings.TrimSpace(p.ID)
		p.Name = strings.TrimSpace(p.Name)
		p.HasSystemPrompt = strings.TrimSpace(p.SystemPrompt) != ""
		if target == "" || p.ID == target || p.Name == target {
			matches = append(matches, p)
		}
	}
	if target != "" {
		if len(matches) == 0 {
			return nil, fmt.Errorf("Agent profile %q not found", target)
		}
		if len(matches) > 1 {
			return nil, fmt.Errorf("ambiguous Agent profile %q: use a unique ID or name", target)
		}
	}
	return matches, nil
}

func (s *Server) handleAgentProfileList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	req, decodeErr := protocoldto.DecodeProtocolRequest[protocoldto.AgentProfileListRequestMessage]("agent.profile.list.request", raw)
	if decodeErr != nil {
		return
	}
	profiles, err := s.queries().agentProfiles(derefString(req.Target))
	summaries := make([]AgentProfileSummary, 0, len(profiles))
	for _, p := range profiles {
		summaries = append(summaries, p.AgentProfileSummary)
	}
	payload := map[string]any{"requestId": req.RequestId, "profiles": summaries}
	if err != nil {
		payload["error"] = err.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "agent.profile.list.response", payload)
}
