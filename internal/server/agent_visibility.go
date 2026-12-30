package server

import (
	"context"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace/directorysync"
)

// isClientHiddenAgent reports whether a record is a daemon-owned throwaway that no client may see.
//
// The Chief archiver, a Dream run and a temporary Chief task run as real agents so that the
// provider enforces their tool policy, but they are not conversations: each exists for one turn and
// is deleted afterwards. Announcing one puts a tab in the workspace for a session the user never
// started, and the tab is left asking for the timeline of an agent that is already gone.
func isClientHiddenAgent(rec store.AgentRecord) bool {
	return rec.Internal || agentlabels.IsEphemeralSession(rec.Labels)
}

// Each view owns its own generation. A background change must not advance
// the default cursor, even when both views have active subscribers.
func (s *Server) broadcastAgentDirectoryChange(ctx context.Context, rec store.AgentRecord, entry directorysync.Entry) {
	background := rec.Background
	if !background && rec.WorkspaceID != "" {
		ws := s.findWorkspaceRecord(rec.WorkspaceID)
		background = ws != nil && ws.Background
	}
	for _, inclusive := range []bool{false, true} {
		if background && !inclusive {
			continue
		}
		directory := s.directory
		if inclusive {
			directory = s.inclusiveAgents
		}
		s.broadcastDirectoryView(ctx, "agent_update", inclusive, func(sequenced bool) map[string]any {
			payload := map[string]any{"kind": "remove", "agentId": rec.ID}
			if entry != nil {
				payload = map[string]any{"kind": "upsert", "agent": entry["agent"], "project": entry["project"]}
			}
			return directory.SequenceAgentUpdate(payload, entry, rec.ID, sequenced)
		})
	}
}
