package server

import (
	"crypto/sha256"
	"fmt"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

func isClarification(request map[string]any) bool {
	metadata, _ := request["metadata"].(map[string]any)
	return request["kind"] == "question" && metadata["extensionUiMethod"] != "confirm"
}

// A parent or explicitly assigned Chief can supply a technical answer. Pi also uses questions
// for confirmations, and a tool response can carry new permission rules.
func canAnswerQuestion(actor string, target store.AgentRecord, pending, response map[string]any) bool {
	following := actor == parentAgentIDFromLabels(target.Labels) || actor == target.Labels[agentlabels.ChiefFollowAgentIDLabel]
	if actor == target.ID || !following || !isClarification(pending) {
		return false
	}
	if response["behavior"] != "allow" || len(response) != 2 {
		return false
	}
	input, _ := response["updatedInput"].(map[string]any)
	answers, _ := input["answers"].(map[string]any)
	return len(input) == 1 && len(answers) > 0
}

type recentAgentInput struct {
	store.AgentInput
	Text *string `json:"text,omitempty"`
}

// Re-read only the active timeline. Native history may lose the optimistic ID
// after a restart, so require the exact text digest even when the ID is absent.
func (s *Server) recentAgentInputs(agentID string) ([]recentAgentInput, error) {
	inputs, err := s.store.RecentAgentInputs(agentID)
	if err != nil {
		return nil, err
	}
	result := make([]recentAgentInput, len(inputs))
	byDigest := make(map[string][]int)
	for i, input := range inputs {
		result[i].AgentInput = input
		if input.Kind == "message" {
			byDigest[input.MessageDigest] = append(byDigest[input.MessageDigest], i)
			result[i].MessageDigest = ""
		}
	}
	if len(byDigest) == 0 {
		return result, nil
	}
	read, err := s.historyForRead(agentID)
	if err != nil {
		return nil, err
	}
	for _, row := range read.rows {
		if row.Item.Type != "user_message" {
			continue
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(row.Item.Text)))
		for _, i := range byDigest[digest] {
			if id := row.Item.OptimisticMessageID; id == "" || id == result[i].MessageID {
				result[i].Text = &row.Item.Text
			}
		}
	}
	return result, nil
}
