package store

import (
	"crypto/sha256"
	"fmt"
	"path/filepath"
)

// AgentInput records an accepted message reference or response. Provider timelines do not reliably
// include question answers. Never copy modified tool inputs or permission rules.
type AgentInput struct {
	Timestamp        string         `json:"timestamp"`
	ActorAgentID     string         `json:"actorAgentId,omitempty"`
	MessageID        string         `json:"messageId,omitempty"`
	MessageDigest    string         `json:"messageDigest,omitempty"`
	RequestID        string         `json:"requestId,omitempty"`
	Kind             string         `json:"kind"`
	RequestKind      string         `json:"requestKind,omitempty"`
	Behavior         string         `json:"behavior,omitempty"`
	Answers          map[string]any `json:"answers,omitempty"`
	SelectedActionID string         `json:"selectedActionId,omitempty"`
}

func (s *AgentStore) inputsPath(agentID string) string {
	return filepath.Join(s.homeDir, "agent-inputs", fmt.Sprintf("%x.json", sha256.Sum256([]byte(agentID))))
}

func (s *AgentStore) RecentAgentInputs(agentID string) ([]AgentInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readJSONArray[AgentInput](s.inputsPath(agentID))
}

func (s *AgentStore) RecordAgentInput(agentID string, input AgentInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.inputsPath(agentID)
	rows, err := readJSONArray[AgentInput](path)
	if err != nil {
		return err
	}
	rows = append(rows, input)
	const limit = 24
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	return writeJSONArray(path, rows)
}
