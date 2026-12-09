package server

import (
	"strings"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

// isClientHiddenAgent reports whether a record is a daemon-owned throwaway that no client may see.
//
// The Chief archiver, a Dream run and a temporary Chief task run as real agents so that the
// provider enforces their tool policy, but they are not conversations: each exists for one turn and
// is deleted afterwards. Announcing one puts a tab in the workspace for a session the user never
// started, and the tab is left asking for the timeline of an agent that is already gone.
func isClientHiddenAgent(rec store.AgentRecord) bool {
	return agentlabels.IsEphemeralSession(rec.Labels)
}

// broadcastAgentRemoval tells every client to drop an agent row it may still hold.
//
// A delete that only answers the socket that asked leaves every other client's replica holding a
// row whose record is gone, which is a tab that can never load again.
func (s *Server) broadcastAgentRemoval(agentID string) {
	if strings.TrimSpace(agentID) == "" {
		return
	}
	s.broadcastDirectoryUpdate("agent_update", func(includeSequence bool) map[string]any {
		payload := map[string]any{"kind": "remove", "agentId": agentID}
		return s.directory.SequenceAgentUpdate(payload, nil, agentID, includeSequence)
	})
}
