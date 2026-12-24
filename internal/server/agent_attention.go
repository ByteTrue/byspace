package server

import (
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// Agent attention state, ported from agent-manager.ts (markAgentUnread / clearAgentAttention).
//
// Attention is what the sidebar badge and the push notification key off: "this agent finished,
// look at it". Without it the badge never appears and a finished long-running task is
// indistinguishable from one that never started.
//
// Two invariants the node implementation enforces and a naive version misses:
//
//   - Marking requires the agent to be *finished and read*. Marking a running agent unread is
//     meaningless (it is already the most visible thing), and re-marking an already-unread agent
//     would move its timestamp forward and re-notify.
//   - A pending permission request blocks marking: the agent is waiting for the user, which is a
//     different state from "finished".

// AttentionReasons are the values the protocol accepts.
const (
	AttentionReasonFinished   = "finished"
	AttentionReasonPermission = "permission"
	AttentionReasonError      = "error"
)

// markAgentAttention flags an agent as needing the user's attention and notifies the user.
//
// The caller holds no lock: this takes s.mu itself.
func (s *Server) markAgentAttention(agentID, reason, timestamp string) bool {
	return s.setAgentAttention(agentID, reason, timestamp, true)
}

// markAgentUnread is the user's "Mark as unread": the finished flag without a notification.
// Node's markAgentUnread never broadcasts attention; only a real turn ending does.
func (s *Server) markAgentUnread(agentID string) bool {
	return s.setAgentAttention(agentID, AttentionReasonFinished, "", false)
}

func (s *Server) setAgentAttention(agentID, reason, timestamp string, notify bool) bool {
	// Attention is a durable lifecycle fact: serialize it with archive/delete/load and
	// keep the store write outside Server.mu, then advance memory only after the
	// durable record accepted the transition.
	release := s.beginLifecycleMutation(agentID)
	defer release()

	s.mu.Lock()
	mp := s.agents[agentID]
	var rec store.AgentRecord
	if mp != nil {
		rec = mp.recordSnapshot()
	}
	s.mu.Unlock()
	live := mp != nil
	if live {
		if rec.RequiresAttention {
			existingPermission := rec.AttentionReason != nil && *rec.AttentionReason == AttentionReasonPermission
			if existingPermission || reason != AttentionReasonPermission {
				return false
			}
		}
	} else {
		stored, err := s.store.GetAgent(agentID)
		if err != nil || stored == nil || stored.ArchivedAt != nil {
			return false
		}
		if reason == AttentionReasonFinished && stored.LastStatus != "idle" && stored.LastStatus != "closed" {
			return false
		}
		rec = *stored
		if rec.RequiresAttention {
			existingPermission := rec.AttentionReason != nil && *rec.AttentionReason == AttentionReasonPermission
			if existingPermission || reason != AttentionReasonPermission {
				return false
			}
		}
	}
	ts := timestamp
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339Nano)
	}
	r := reason
	transitioned := false
	saved, updated, err := s.store.UpdateAgent(agentID, func(current *store.AgentRecord) bool {
		if current.ArchivedAt != nil {
			return false
		}
		if !live && reason == AttentionReasonFinished && current.LastStatus != "idle" && current.LastStatus != "closed" {
			return false
		}
		if current.RequiresAttention {
			existingPermission := current.AttentionReason != nil && *current.AttentionReason == AttentionReasonPermission
			if existingPermission || reason != AttentionReasonPermission {
				return false
			}
		}
		current.RequiresAttention = true
		current.AttentionReason = &r
		current.AttentionTimestamp = &ts
		if !live {
			current.UpdatedAt = ts
		}
		transitioned = true
		return true
	})
	if err != nil {
		slog.Warn("could not save agent attention", "agentId", agentID, "reason", reason, "error", err)
		return false
	}
	if !updated || !transitioned {
		return false
	}
	broadcastRec := *saved
	if live {
		applied := false
		s.mu.Lock()
		if current := s.agents[agentID]; current == mp {
			broadcastRec = mp.mutateRecord(func(liveRec *store.AgentRecord) {
				if liveRec.ArchivedAt != nil {
					return
				}
				if liveRec.RequiresAttention {
					existingPermission := liveRec.AttentionReason != nil && *liveRec.AttentionReason == AttentionReasonPermission
					if existingPermission || reason != AttentionReasonPermission {
						return
					}
				}
				liveRec.RequiresAttention = true
				liveRec.AttentionReason = &r
				liveRec.AttentionTimestamp = &ts
				applied = true
			})
		}
		s.mu.Unlock()
		if !applied {
			broadcastRec = *saved
		}
	}
	s.broadcastAgentUpdate(broadcastRec)
	if notify && live {
		s.broadcastAgentAttention(broadcastRec, reason, ts)
	}
	return true
}

// clearAgentAttention removes the flag and reports whether anything changed.
func (s *Server) clearAgentAttention(agentID string) bool {
	release := s.beginLifecycleMutation(agentID)
	defer release()

	s.mu.Lock()
	mp := s.agents[agentID]
	var liveRec store.AgentRecord
	if mp != nil {
		liveRec = mp.recordSnapshot()
	}
	s.mu.Unlock()
	live := mp != nil && liveRec.RequiresAttention
	if !live {
		stored, err := s.store.GetAgent(agentID)
		if err != nil || stored == nil || !stored.RequiresAttention {
			return false
		}
	}
	cleared := false
	saved, updated, err := s.store.UpdateAgent(agentID, func(rec *store.AgentRecord) bool {
		if !rec.RequiresAttention {
			return false
		}
		rec.RequiresAttention = false
		rec.AttentionReason = nil
		rec.AttentionTimestamp = nil
		cleared = true
		return true
	})
	if err != nil {
		slog.Warn("could not save cleared agent attention", "agentId", agentID, "error", err)
		return false
	}
	if !updated || !cleared {
		return false
	}
	broadcastRec := *saved
	if live {
		s.mu.Lock()
		if current := s.agents[agentID]; current == mp {
			broadcastRec = mp.mutateRecord(func(rec *store.AgentRecord) {
				if !rec.RequiresAttention {
					return
				}
				rec.RequiresAttention = false
				rec.AttentionReason = nil
				rec.AttentionTimestamp = nil
			})
		}
		s.mu.Unlock()
	}
	s.broadcastAgentUpdate(broadcastRec)
	return true
}

// canMarkUnread mirrors the node precondition list for a workspace-level mark.
func (s *Server) canMarkUnread(rec store.AgentRecord) bool {
	if rec.ArchivedAt != nil || rec.Internal || rec.RequiresAttention {
		return false
	}
	if rec.LastStatus != "idle" && rec.LastStatus != "closed" {
		return false
	}
	// A pending permission request is "waiting for you", not "finished".
	s.mu.Lock()
	mp := s.agents[rec.ID]
	s.mu.Unlock()
	if mp == nil || mp.session == nil {
		return true
	}
	return len(mp.session.PendingPermissions()) == 0
}

// workspaceAttentionCandidates lists the agents a workspace-level operation applies to.
func (s *Server) workspaceAttentionCandidates(workspaceID string) []store.AgentRecord {
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil
	}
	out := make([]store.AgentRecord, 0, 4)
	for _, rec := range agents {
		if rec.WorkspaceID != workspaceID || rec.ArchivedAt != nil || isClientHiddenAgent(rec) {
			continue
		}
		out = append(out, rec)
	}
	return out
}

// firstMarkableAgent picks the agent a "mark unread" request should flag.
//
// A workspace can hold several agents; Node (handleWorkspaceMarkUnreadRequest) marks one: the
// most recently updated finished conversation root, ties broken by id. A subagent is never the
// one marked — its finished turn is not the workspace's.
func (s *Server) firstMarkableAgent(workspaceID string) (store.AgentRecord, bool) {
	agents, err := s.store.ListAgents()
	if err != nil {
		return store.AgentRecord{}, false
	}
	byID := make(map[string]store.AgentRecord, len(agents))
	for _, rec := range agents {
		byID[rec.ID] = rec
	}
	var best store.AgentRecord
	found := false
	for _, rec := range agents {
		if rec.WorkspaceID != workspaceID || rec.ArchivedAt != nil || isClientHiddenAgent(rec) {
			continue
		}
		if root := resolveWorkspaceRootAgent(rec, byID); root == nil || root.ID != rec.ID {
			continue
		}
		if !s.canMarkUnread(rec) {
			continue
		}
		if !found || rec.UpdatedAt > best.UpdatedAt || (rec.UpdatedAt == best.UpdatedAt && rec.ID < best.ID) {
			best = rec
			found = true
		}
	}
	return best, found
}

// isDuplicateAttentionTimestamp guards against re-marking on a replayed event.
func isDuplicateAttentionTimestamp(existing *string, next string) bool {
	return existing != nil && strings.TrimSpace(*existing) == next
}

// pushTitleFor / pushBodyFor build the notification text.
//
// The title says what happened, the body says which conversation: a bare "Task finished" leaves
// the user to guess which of several agents wants them.
func pushTitleFor(reason string) string {
	switch reason {
	case AttentionReasonPermission:
		return "Agent needs your input"
	case AttentionReasonError:
		return "Agent failed"
	default:
		return "Agent finished"
	}
}

func pushBodyFor(rec store.AgentRecord) string {
	if rec.Title != nil && strings.TrimSpace(*rec.Title) != "" {
		return *rec.Title
	}
	if rec.LastUserMessageAt != nil && *rec.LastUserMessageAt != "" {
		return "in " + filepath.Base(rec.Cwd)
	}
	return filepath.Base(rec.Cwd)
}
