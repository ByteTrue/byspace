package store

import (
	"crypto/sha256"
	"fmt"
	"os"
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

func (s *Store) inputsPath(agentID string) string {
	return filepath.Join(s.homeDir, "agent-inputs", fmt.Sprintf("%x.json", sha256.Sum256([]byte(agentID))))
}

func (s *Store) RecentAgentInputs(agentID string) ([]AgentInput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readJSONArray[AgentInput](s.inputsPath(agentID))
}

func (s *Store) RecordAgentInput(agentID string, input AgentInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.inputsPath(agentID)
	rows, err := readJSONArray[AgentInput](path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	rows = append(rows, input)
	const limit = 24
	if len(rows) > limit {
		rows = rows[len(rows)-limit:]
	}
	return writeJSONArray(path, rows)
}
