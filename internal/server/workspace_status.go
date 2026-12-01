package server

import (
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

const pendingInitialAgentTTL = 15 * time.Second

const (
	bucketNeedsInput = "needs_input"
	bucketFailed     = "failed"
	bucketRunning    = "running"
	bucketAttention  = "attention"
	bucketDone       = "done"
)

func workspaceStateBucketPriority(bucket string) int {
	switch bucket {
	case bucketNeedsInput:
		return 0
	case bucketFailed:
		return 1
	case bucketRunning:
		return 2
	case bucketAttention:
		return 3
	default:
		return 4
	}
}

func deriveAgentStateBucket(rec store.AgentRecord, pendingPermissionCount int) string {
	attentionReason := ""
	if rec.AttentionReason != nil {
		attentionReason = *rec.AttentionReason
	}
	switch {
	case pendingPermissionCount > 0 || attentionReason == "permission":
		return bucketNeedsInput
	case rec.LastStatus == "error" || attentionReason == "error":
		return bucketFailed
	case rec.LastStatus == "running":
		return bucketRunning
	case rec.RequiresAttention:
		return bucketAttention
	default:
		return bucketDone
	}
}

func (s *Server) computeWorkspaceStatusBuckets() map[string]string {
	agents, err := s.store.ListAgents()
	if err != nil {
		return map[string]string{}
	}
	active := make(map[string]store.AgentRecord, len(agents))
	for _, rec := range agents {
		if rec.ArchivedAt != nil {
			continue
		}
		active[rec.ID] = rec
	}

	pendingByAgent := s.overlayLoadedAgentRecords(active)

	buckets := make(map[string]string, len(active))
	for _, rec := range active {
		root := resolveWorkspaceRootAgent(rec, active)
		if root == nil || root.WorkspaceID == "" {
			continue
		}
		isRoot := root.ID == rec.ID
		if !isRoot && rec.LastStatus != "running" {
			continue
		}
		bucket := bucketRunning
		if isRoot {
			bucket = deriveAgentStateBucket(rec, pendingByAgent[rec.ID])
		}
		existing, seen := buckets[root.WorkspaceID]
		if !seen || workspaceStateBucketPriority(bucket) < workspaceStateBucketPriority(existing) {
			buckets[root.WorkspaceID] = bucket
		}
	}
	return buckets
}

func (s *Server) overlayLoadedAgentRecords(active map[string]store.AgentRecord) map[string]int {
	counts := make(map[string]int, len(active))
	s.mu.Lock()
	defer s.mu.Unlock()
	for id := range active {
		mp := s.agents[id]
		if mp == nil {
			continue
		}
		if mp.record.ArchivedAt == nil {
			active[id] = mp.record
		}
		if mp.session != nil {
			if n := len(mp.session.PendingPermissions()); n > 0 {
				counts[id] = n
			}
		}
	}
	return counts
}

func (s *Server) refreshWorkspaceStatusBuckets() map[string]string {
	buckets := s.computeWorkspaceStatusBuckets()
	changed := make(map[string]string)
	s.mu.Lock()
	for workspaceID, bucket := range buckets {
		if previous, ok := s.workspaceStatusBuckets[workspaceID]; !ok || previous != bucket {
			changed[workspaceID] = bucket
		}
	}
	s.workspaceStatusBuckets = buckets
	s.mu.Unlock()
	return changed
}

func (s *Server) publishWorkspaceStatusChanges() {
	changed := s.refreshWorkspaceStatusBuckets()
	if len(changed) == 0 {
		return
	}
	namespaces, err := s.store.ListWorkspaces()
	if err != nil {
		return
	}
	projects, _ := s.store.ListProjects()
	projectsByID := make(map[string]store.ProjectRecord, len(projects))
	for _, prj := range projects {
		projectsByID[prj.ProjectID] = prj
	}
	for _, ws := range namespaces {
		if _, ok := changed[ws.WorkspaceID]; !ok {
			continue
		}
		s.broadcastWorkspaceUpsert(ws, projectsByID[ws.ProjectID])
	}
}

func (s *Server) markPendingInitialAgent(workspaceID string) {
	if strings.TrimSpace(workspaceID) == "" {
		return
	}
	s.mu.Lock()
	if s.pendingInitialAgentDeadlines == nil {
		s.pendingInitialAgentDeadlines = make(map[string]time.Time)
	}
	s.pendingInitialAgentDeadlines[workspaceID] = time.Now().Add(pendingInitialAgentTTL)
	s.mu.Unlock()
}

func (s *Server) clearPendingInitialAgent(workspaceID string) {
	if strings.TrimSpace(workspaceID) == "" {
		return
	}
	s.mu.Lock()
	delete(s.pendingInitialAgentDeadlines, workspaceID)
	s.mu.Unlock()
}

func (s *Server) workspaceStatus(workspaceID string) string {
	s.mu.Lock()
	bucket, ok := s.workspaceStatusBuckets[workspaceID]
	if !ok || bucket == bucketDone {
		if deadline, pending := s.pendingInitialAgentDeadlines[workspaceID]; pending {
			if time.Now().Before(deadline) {
				s.mu.Unlock()
				return bucketRunning
			}
			delete(s.pendingInitialAgentDeadlines, workspaceID)
		}
	}
	s.mu.Unlock()
	if !ok {
		return bucketDone
	}
	return bucket
}

func (s *Server) HasActiveAgentWork() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, mp := range s.agents {
		if mp == nil || mp.record.ArchivedAt != nil {
			continue
		}
		if mp.record.LastStatus == "running" {
			return true
		}
		if mp.session != nil && len(mp.session.PendingPermissions()) > 0 {
			return true
		}
	}
	return false
}
