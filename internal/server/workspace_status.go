package server

import (
	"context"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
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

func laterRFC3339(left, right string) string {
	l := strings.TrimSpace(left)
	r := strings.TrimSpace(right)
	if l == "" {
		return r
	}
	if r == "" {
		return l
	}
	lt, lErr := time.Parse(time.RFC3339Nano, l)
	rt, rErr := time.Parse(time.RFC3339Nano, r)
	if lErr == nil && rErr == nil {
		if rt.After(lt) {
			return r
		}
		return l
	}
	if r > l {
		return r
	}
	return l
}

func agentStatusTimestamp(rec store.AgentRecord) string {
	if rec.AttentionTimestamp != nil && strings.TrimSpace(*rec.AttentionTimestamp) != "" {
		return strings.TrimSpace(*rec.AttentionTimestamp)
	}
	return laterRFC3339(rec.LastActivityAt, rec.UpdatedAt)
}

func (s *Server) computeWorkspaceStatusState() (map[string]string, map[string]string, map[string]string) {
	agents, err := s.store.ListAgents()
	if err != nil {
		return map[string]string{}, map[string]string{}, map[string]string{}
	}
	active := make(map[string]store.AgentRecord, len(agents))
	for _, rec := range agents {
		if rec.ArchivedAt != nil || isClientHiddenAgent(rec) {
			continue
		}
		active[rec.ID] = rec
	}

	pendingByAgent := s.overlayLoadedAgentRecords(active)

	buckets := make(map[string]string, len(active))
	bucketTimestamps := make(map[string]string, len(active))
	activityAt := make(map[string]string, len(active))
	for _, rec := range active {
		root := resolveWorkspaceRootAgent(rec, active)
		if root == nil || root.WorkspaceID == "" {
			continue
		}
		ts := agentStatusTimestamp(rec)
		activityAt[root.WorkspaceID] = laterRFC3339(activityAt[root.WorkspaceID], laterRFC3339(rec.LastActivityAt, rec.UpdatedAt))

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
			bucketTimestamps[root.WorkspaceID] = ts
		} else if bucket == existing {
			bucketTimestamps[root.WorkspaceID] = laterRFC3339(bucketTimestamps[root.WorkspaceID], ts)
		}
	}
	return buckets, bucketTimestamps, activityAt
}

func (s *Server) overlayLoadedAgentRecords(active map[string]store.AgentRecord) map[string]int {
	counts := make(map[string]int, len(active))
	sessions := make(map[string]providers.ManagedSession)
	s.mu.Lock()
	for id := range active {
		mp := s.agents[id]
		if mp == nil {
			continue
		}
		record := mp.recordSnapshot()
		if record.ArchivedAt == nil {
			active[id] = record
		}
		if mp.session != nil {
			sessions[id] = mp.session
		}
	}
	s.mu.Unlock()
	for id, session := range sessions {
		if n := len(session.PendingPermissions()); n > 0 {
			counts[id] = n
		}
	}
	return counts
}

func (s *Server) refreshWorkspaceStatusBuckets() map[string]string {
	buckets, bucketTimestamps, activityAt := s.computeWorkspaceStatusState()
	changed := make(map[string]string)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	s.mu.Lock()
	if s.workspaceStatusEnteredAt == nil {
		s.workspaceStatusEnteredAt = make(map[string]string, len(buckets))
	}
	nextEnteredAt := make(map[string]string, len(buckets))
	for workspaceID, bucket := range buckets {
		previous, ok := s.workspaceStatusBuckets[workspaceID]
		if !ok || previous != bucket {
			changed[workspaceID] = bucket
			if ts := bucketTimestamps[workspaceID]; ts != "" {
				nextEnteredAt[workspaceID] = ts
			} else {
				nextEnteredAt[workspaceID] = now
			}
		} else if existing := s.workspaceStatusEnteredAt[workspaceID]; existing != "" {
			nextEnteredAt[workspaceID] = existing
		} else if ts := bucketTimestamps[workspaceID]; ts != "" {
			nextEnteredAt[workspaceID] = ts
		}
	}
	for workspaceID := range s.workspaceStatusBuckets {
		if _, stillPresent := buckets[workspaceID]; !stillPresent {
			changed[workspaceID] = bucketDone
		}
	}
	s.workspaceStatusBuckets = buckets
	s.workspaceStatusEnteredAt = nextEnteredAt
	s.workspaceActivityAt = activityAt
	s.mu.Unlock()
	return changed
}

func (s *Server) publishWorkspaceStatusChanges(ctx context.Context) {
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
		s.broadcastWorkspaceUpsertContext(ctx, ws, projectsByID[ws.ProjectID], "")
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

func nonEmptyTimestampPtr(value string) any {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return trimmed
}

func (s *Server) workspaceStatusMetadata(workspaceID, wsUpdatedAt string) (string, any, any) {
	s.mu.Lock()
	initialized := s.workspaceStatusBuckets != nil
	s.mu.Unlock()
	if !initialized {
		_ = s.refreshWorkspaceStatusBuckets()
	}

	s.mu.Lock()
	bucket, ok := s.workspaceStatusBuckets[workspaceID]
	entered := s.workspaceStatusEnteredAt[workspaceID]
	activity := s.workspaceActivityAt[workspaceID]
	if !ok || bucket == bucketDone {
		if deadline, pending := s.pendingInitialAgentDeadlines[workspaceID]; pending {
			if time.Now().Before(deadline) {
				s.mu.Unlock()
				enteredVal := nonEmptyTimestampPtr(entered)
				if enteredVal == nil {
					enteredVal = nonEmptyTimestampPtr(wsUpdatedAt)
				}
				return bucketRunning, enteredVal, nonEmptyTimestampPtr(laterRFC3339(activity, wsUpdatedAt))
			}
			delete(s.pendingInitialAgentDeadlines, workspaceID)
		}
	}
	s.mu.Unlock()
	if !ok {
		bucket = bucketDone
	}
	if activity == "" && bucket == bucketDone {
		activity = strings.TrimSpace(wsUpdatedAt)
	}
	return bucket, nonEmptyTimestampPtr(entered), nonEmptyTimestampPtr(activity)
}

func (s *Server) workspaceStatus(workspaceID string) string {
	status, _, _ := s.workspaceStatusMetadata(workspaceID, "")
	return status
}

func (s *Server) HasActiveAgentWork() bool {
	if s == nil {
		return false
	}
	type candidate struct {
		record   store.AgentRecord
		admitted int
		session  providers.ManagedSession
	}
	s.mu.Lock()
	candidates := make([]candidate, 0, len(s.agents))
	for _, mp := range s.agents {
		if mp == nil {
			continue
		}
		candidates = append(candidates, candidate{record: mp.recordSnapshot(), admitted: mp.admittedPrompts, session: mp.session})
	}
	s.mu.Unlock()
	for _, item := range candidates {
		if item.record.ArchivedAt != nil {
			continue
		}
		if item.record.LastStatus == "running" || item.admitted > 0 {
			return true
		}
		if item.session != nil && len(item.session.PendingPermissions()) > 0 {
			return true
		}
	}
	return false
}

func (s *Server) hasActiveAgentWorkLocked() bool {
	for _, mp := range s.agents {
		if mp == nil {
			continue
		}
		record := mp.recordSnapshot()
		if record.ArchivedAt != nil {
			continue
		}
		if record.LastStatus == "running" {
			return true
		}
		// A prompt the daemon admitted and has not handed to the provider yet has no turn and no
		// status to show, so the admission is the only thing that says work is in flight.
		if mp.admittedPrompts > 0 {
			return true
		}
		if mp.session != nil && len(mp.session.PendingPermissions()) > 0 {
			return true
		}
	}
	return false
}
