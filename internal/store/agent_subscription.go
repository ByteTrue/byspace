package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/home"
)

// A subscription grants no access. The daemon revalidates both endpoints
// against the original sender before using an edge.
type AgentSubscription struct {
	CreatedAt                    string              `json:",omitempty"`
	Remote                       *RemoteSubscription `json:",omitempty"`
	Caller, Target               string
	CallerCreated, TargetCreated string
	Authority                    json.RawMessage
	MutedParent, BoundParent     bool
	LastTurn                     string
	Interrupted                  bool `json:",omitempty"`
	Pending                      []AgentReport
}

// ID distinguishes two subscriptions to the same target across removal.
// Registration is pinned even when the same server is added again.
type RemoteSubscription struct {
	ID, ServerID, Registration string
	Busy                       bool
}

func (s *AgentStore) AgentSubscriptions() ([]AgentSubscription, error) {
	var rows []AgentSubscription
	err := home.ReadJSONFile(filepath.Join(s.homeDir, "agent-subscriptions.json"), &rows)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return rows, err
}

func (s *AgentStore) SaveAgentSubscriptions(rows []AgentSubscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.writeJSONValue(filepath.Join(s.homeDir, "agent-subscriptions.json"), rows, 0600)
}

// A durable delivery must not pick a preferred copy of a duplicate ID.
func (s *AgentStore) SubscriptionAgent(id string) (*AgentRecord, error) {
	if !validAgentID(id) {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.scanAgentsLocked(agentScan{targetFile: id + ".json", strict: true})
	if err != nil || len(rows) != 1 {
		return nil, err
	}
	return &rows[0], nil
}

// Attempt is written before provider I/O. An uncertain provider effect
// remains fenced even if the daemon dies before it can save the ACK.
type AgentReport struct {
	Turn    string   `json:",omitempty"`
	Trail   []string `json:",omitempty"`
	At      int64
	Body    string
	Attempt string
	Failure bool `json:",omitempty"`
}
