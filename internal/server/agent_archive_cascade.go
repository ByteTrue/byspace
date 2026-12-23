package server

import (
	"errors"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// OpenAgentTabLabelPrefix marks labels recording that a user opened this agent in a tab.
//
// Ported from @bytetrue/protocol/agent-labels. The label matters when a parent is archived: a
// child the user is looking at must not vanish, so it is detached instead of archived.
const OpenAgentTabLabelPrefix = store.OpenAgentTabLabelPrefix

// isOpenAgentTabLabel reports whether a label records an open tab.
func isOpenAgentTabLabel(label string) bool {
	return strings.HasPrefix(label, OpenAgentTabLabelPrefix)
}

// hasOpenAgentTab reports whether any of the agent's tab labels is set to "true".
func hasOpenAgentTab(labels map[string]string) bool {
	for label, value := range labels {
		if isOpenAgentTabLabel(label) && value == "true" {
			return true
		}
	}
	return false
}

// shouldDetachFromArchivedParent decides what happens to a child when its parent is archived.
//
// Ported from shouldDetachFromArchivedParent. A child in a different workspace belongs to that
// workspace, not to the parent's; a child the user has open is being read right now. Archiving
// either would delete work the user can still see.
func shouldDetachFromArchivedParent(parent, child store.AgentRecord) bool {
	crossWorkspace := parent.WorkspaceID != "" && child.WorkspaceID != "" && parent.WorkspaceID != child.WorkspaceID
	return crossWorkspace || hasOpenAgentTab(child.Labels)
}

// detachedLabelPatch drops the parent link and every open-tab marker.
func detachedLabelPatch(labels map[string]string) map[string]string {
	patch := map[string]string{ParentAgentIDLabel: ""}
	for label := range labels {
		if isOpenAgentTabLabel(label) {
			patch[label] = ""
		}
	}
	return patch
}

// cascadeArchiveChildren archives the delegated agents of an archived parent.
//
// Without this, archiving a conversation leaves every subagent it spawned running: they keep
// consuming tokens and hold their provider processes for a conversation the user removed.
func (s *Server) cascadeArchiveChildren(parentID string) {
	_ = s.archiveChildren(parentID, time.Now().UTC().Format(time.RFC3339Nano), "")
}

func (s *Server) archiveChildren(parentID, now, archivingWorkspace string) error {
	parent, err := s.store.GetAgent(parentID)
	if err != nil || parent == nil {
		return err
	}
	records, err := s.store.ListAgents()
	if err != nil {
		return err
	}
	var shutdownErr error

	for i := range records {
		child := &records[i]
		if child.ArchivedAt != nil || parentAgentIDFromLabels(child.Labels) != parentID {
			continue
		}
		// The workspace loop owns every same-workspace session, including
		// children in open tabs. Do not close it twice or lose its close error.
		if archivingWorkspace != "" && child.WorkspaceID == archivingWorkspace {
			continue
		}
		if shouldDetachFromArchivedParent(*parent, *child) {
			// Keep it: drop the parent link so it stops appearing under a deleted conversation.
			for label, value := range detachedLabelPatch(child.Labels) {
				if value == "" {
					delete(child.Labels, label)
				} else {
					child.Labels[label] = value
				}
			}
			child.UpdatedAt = now
			_ = s.store.UpsertAgent(*child)
			s.broadcastAgentUpdate(*child)
			continue
		}

		// Stop the provider before archiving: an archived record with a live process keeps
		// spending tokens. The lifecycle gate waits for an idle collection that is already closing
		// this runtime and keeps a new one away: a sweep that interleaved would close the session
		// twice and write its own record over the archived one.
		release := s.beginLifecycleMutation(child.ID)
		s.mu.Lock()
		mp := s.agents[child.ID]
		delete(s.agents, child.ID)
		s.mu.Unlock()
		if mp != nil && mp.session != nil {
			if archivingWorkspace != "" {
				shutdownErr = errors.Join(shutdownErr, mp.closeForWorkspaceArchive())
			} else {
				_ = mp.closeSession()
			}
		}
		s.revokeAgentMCPTokenQuietly(child.ID)

		archivedChild := store.BuildArchivedAgentRecord(*child, now)
		*child = archivedChild
		_ = s.store.UpsertAgent(archivedChild)
		release()
		s.noteAgentArchived(archivedChild.ID)
		s.broadcastAgentUpdate(archivedChild)
		s.broadcastSessionMsg("agent_archived", map[string]any{
			"agentId":    child.ID,
			"archivedAt": now,
		})
		// A grandchild may exist: recurse so the whole subtree is handled.
		shutdownErr = errors.Join(shutdownErr, s.archiveChildren(child.ID, now, archivingWorkspace))
	}
	return shutdownErr
}
