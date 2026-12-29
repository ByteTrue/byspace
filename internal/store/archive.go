package store

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
)

// ArchivePlan is the exact set of sessions to prepare natively. The store
// reselects this set at commit, so an intervening move, detach or new child
// cannot silently change which sessions the provider operation covered.
type ArchivePlan struct {
	Root        *AgentRecord
	Workspaces  []WorkspaceRecord
	Project     *ProjectRecord
	Agents      []AgentRecord
	Detached    []AgentRecord
	ArchivedIDs []string
}

var ErrArchiveChanged = errors.New("archive targets changed during preparation")
var ErrArchiveRollback = errors.New("archive rollback failed")

func (s *AgentStore) PlanAgentArchive(id string) (ArchivePlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id == "" {
		return ArchivePlan{}, nil
	}
	return s.planArchiveLocked(id, nil, nil)
}

var errScheduledArchive = errors.New("scheduled local workspaces require an individual archive")

func (s *AgentStore) PlanWorkspaceArchive(workspaces []WorkspaceRecord, project *ProjectRecord) (ArchivePlan, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, ws := range workspaces {
		if ws.IsScheduledLocalRun() && (project != nil || len(workspaces) != 1) {
			return ArchivePlan{}, errScheduledArchive
		}
	}
	return s.planArchiveLocked("", workspaces, project)
}

func (s *AgentStore) planArchiveLocked(id string, workspaces []WorkspaceRecord, project *ProjectRecord) (ArchivePlan, error) {
	records, err := s.scanAgentsLocked(agentScan{strict: true})
	if err != nil {
		return ArchivePlan{}, err
	}
	plan := ArchivePlan{Workspaces: slices.Clone(workspaces), Project: project}
	selected := make(map[string]bool, len(workspaces))
	for _, ws := range workspaces {
		selected[ws.WorkspaceID] = true
	}
	children := make(map[string][]AgentRecord)
	for i := range records {
		rec := &records[i]
		if rec.ID == id {
			plan.Root = rec
		}
		if parent := rec.Labels[ParentAgentIDLabel]; parent != "" {
			children[parent] = append(children[parent], *rec)
		}
	}
	runOnly := len(workspaces) == 1 && workspaces[0].IsScheduledLocalRun()
	visited := make(map[string]bool)
	var visit func(AgentRecord)
	visit = func(rec AgentRecord) {
		visited[rec.ID] = true
		for _, child := range children[rec.ID] {
			if visited[child.ID] || (runOnly && !selected[child.WorkspaceID]) {
				continue
			}
			if !selected[child.WorkspaceID] && child.ArchivedAt == nil && detachOnArchive(rec, child) {
				plan.Detached = append(plan.Detached, child)
				continue
			}
			visit(child)
		}
		// Traverse historical archives without touching their original Undo stamp.
		if rec.ArchivedAt == nil {
			plan.Agents = append(plan.Agents, rec)
		} else {
			plan.ArchivedIDs = append(plan.ArchivedIDs, rec.ID)
		}
	}
	if plan.Root != nil {
		visit(*plan.Root)
	}
	// A workspace owns every active session, including open tabs and
	// parent cycles with no top-level node. Each is archived exactly once.
	for _, rec := range records {
		if selected[rec.WorkspaceID] && rec.ArchivedAt == nil && !visited[rec.ID] {
			visit(rec)
		}
	}
	return plan, nil
}

func detachOnArchive(parent, child AgentRecord) bool {
	if parent.WorkspaceID != "" && child.WorkspaceID != "" && parent.WorkspaceID != child.WorkspaceID {
		return true
	}
	for key, value := range child.Labels {
		if value == "true" && strings.HasPrefix(key, OpenAgentTabLabelPrefix) {
			return true
		}
	}
	return false
}

// Keep unrelated activity and renames from the fresh record. Session identity,
// parentage and the set of protected/visible sessions must still match.
func sameArchiveTargets(before, current []AgentRecord) bool {
	if len(before) != len(current) {
		return false
	}
	byID := make(map[string]AgentRecord, len(before))
	for _, rec := range before {
		byID[rec.ID] = rec
	}
	for _, rec := range current {
		old, ok := byID[rec.ID]
		if !ok || old.Cwd != rec.Cwd || old.WorkspaceID != rec.WorkspaceID || old.Provider != rec.Provider ||
			old.Labels[ParentAgentIDLabel] != rec.Labels[ParentAgentIDLabel] || old.ChiefAdoptionID != rec.ChiefAdoptionID ||
			agentlabels.IsChiefMainSession(old.Labels) != agentlabels.IsChiefMainSession(rec.Labels) ||
			!reflect.DeepEqual(old.Persistence, rec.Persistence) || !old.ProviderHistory.SameSegment(rec.ProviderHistory) {
			return false
		}
		delete(byID, rec.ID)
	}
	return true
}

// CommitArchive owns the read/validate/write boundary. A failed later write
// restores earlier records before other readers can see a partial cascade.
func (s *AgentStore) CommitArchive(plan ArchivePlan, stamp string) (ArchivePlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rootID string
	if plan.Root != nil {
		rootID = plan.Root.ID
	}
	current, err := s.planArchiveLocked(rootID, plan.Workspaces, plan.Project)
	if err != nil {
		return ArchivePlan{}, err
	}
	rootChanged := plan.Root != nil && (current.Root == nil || !reflect.DeepEqual(current.Root.ArchivedAt, plan.Root.ArchivedAt))
	if rootChanged ||
		!sameArchiveTargets(plan.Agents, current.Agents) || !sameArchiveTargets(plan.Detached, current.Detached) {
		return ArchivePlan{}, ErrArchiveChanged
	}
	var written []AgentRecord
	rollback := func(cause error) (ArchivePlan, error) {
		for i := len(written) - 1; i >= 0; i-- {
			if err := s.upsertAgentLocked(written[i]); err != nil {
				cause = errors.Join(cause, fmt.Errorf("%w for %s: %w", ErrArchiveRollback, written[i].ID, err))
			}
		}
		return ArchivePlan{}, cause
	}
	for i, before := range current.Agents {
		after := BuildArchivedAgentRecord(before, stamp)
		if err := s.upsertAgentLocked(after); err != nil {
			return rollback(err)
		}
		written = append(written, before)
		current.Agents[i] = after
		if before.ID == rootID {
			current.Root = &current.Agents[i]
		}
	}
	for i, before := range current.Detached {
		after := before.Clone()
		after.Detach()
		after.UpdatedAt = stamp
		if err := s.upsertAgentLocked(after); err != nil {
			return rollback(err)
		}
		written = append(written, before)
		current.Detached[i] = after
	}
	if len(current.Workspaces) != 0 || current.Project != nil {
		if err := s.saveArchiveRegistriesLocked(&current, stamp); err != nil {
			return rollback(err)
		}
	}
	for _, detached := range current.Detached {
		if s.detached == nil {
			s.detached = make(map[string]chiefAdoption)
		}
		s.detached[detached.ID] = chiefAdoption{}
		s.inboxRevision++
	}
	return current, nil
}

// Write each registry once. Workspaces precede the project; restore the
// original registry if the final write fails. Other workspaces and unrelated
// fields come from the commit-time snapshot, never from the provider phase.
func (s *AgentStore) saveArchiveRegistriesLocked(plan *ArchivePlan, stamp string) error {
	before, err := s.store.ProjectStore.listWorkspacesLocked()
	if err != nil {
		return err
	}
	workspaces := slices.Clone(before)
	byID := make(map[string]int, len(plan.Workspaces))
	for i, ws := range plan.Workspaces {
		byID[ws.WorkspaceID] = i
	}
	for i, ws := range workspaces {
		index, selected := byID[ws.WorkspaceID]
		if !selected {
			if plan.Project != nil && ws.ProjectID == plan.Project.ProjectID && ws.ArchivedAt == nil {
				return ErrArchiveChanged
			}
			continue
		}
		target := plan.Workspaces[index]
		if ws.ScheduledRunID != target.ScheduledRunID {
			return ErrArchiveChanged
		}
		individualArchive := plan.Project == nil && len(plan.Workspaces) == 1
		if ws.IsScheduledLocalRun() && (!individualArchive || target.ownsFiles()) {
			return errScheduledArchive
		}
		if ws.ArchivedAt != nil || ws.ProjectID != target.ProjectID || ws.Cwd != target.Cwd || ws.UpdatedAt != target.UpdatedAt {
			return ErrArchiveChanged
		}
		ws.ArchivedAt, ws.UpdatedAt = &stamp, stamp
		ws.ArchiveRequestID = target.ArchiveRequestID
		if ws.IsScheduledLocalRun() {
			// Timestamps alone cannot distinguish an independently archived session.
			ws.RunArchiveAgentIDs = nil
			for _, agent := range plan.Agents {
				ws.RunArchiveAgentIDs = append(ws.RunArchiveAgentIDs, agent.ID)
			}
		}
		ws.AutoArchivedChangeRequestURL = target.AutoArchivedChangeRequestURL
		if target.IsBySpaceOwnedWorktree && target.WorktreeRoot != nil && target.MainRepoRoot != nil {
			ws.Kind, ws.IsBySpaceOwnedWorktree = "worktree", true
			ws.WorktreeRoot, ws.MainRepoRoot = target.WorktreeRoot, target.MainRepoRoot
			ws.DisplayName = target.DisplayName
			if !reflect.DeepEqual(ws.Branch, target.Branch) {
				ws.Branch = target.Branch
				ws.BranchAutoNameEligible = false
			}
		}
		workspaces[i], plan.Workspaces[index] = ws, ws
		delete(byID, ws.WorkspaceID)
	}
	if len(byID) != 0 {
		return ErrArchiveChanged
	}
	var projects []ProjectRecord
	if plan.Project != nil {
		projects, err = readJSONArray[ProjectRecord](s.store.ProjectStore.projectsPath())
		if err != nil {
			return err
		}
		idx := slices.IndexFunc(projects, func(p ProjectRecord) bool { return p.ProjectID == plan.Project.ProjectID })
		if idx < 0 || !reflect.DeepEqual(projects[idx], *plan.Project) {
			return ErrArchiveChanged
		}
		projects[idx].ArchivedAt, projects[idx].UpdatedAt = &stamp, stamp
		plan.Project = &projects[idx]
	}
	if len(plan.Workspaces) != 0 {
		if err := writeJSONArray(s.store.ProjectStore.workspacesPath(), workspaces); err != nil {
			return err
		}
	}
	if plan.Project == nil {
		return nil
	}
	if err := writeJSONArray(s.store.ProjectStore.projectsPath(), projects); err != nil {
		if len(plan.Workspaces) != 0 {
			if restoreErr := writeJSONArray(s.store.ProjectStore.workspacesPath(), before); restoreErr != nil {
				return errors.Join(err, fmt.Errorf("%w for workspaces: %w", ErrArchiveRollback, restoreErr))
			}
		}
		return err
	}
	return nil
}
