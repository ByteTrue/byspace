package store

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
)

var errSharedDirectoryChanged = errors.New("The original shared workspace directory is missing or has changed.")
var managedDirectoryName = regexp.MustCompile(`^wks_[0-9a-f]{16}$`)

// Bind the run to an ordinary Workspace and its filesystem object. A second
// scheduled run can inherit this evidence but cannot mint a new identity.
func (source WorkspaceRecord) sharedDirectoryID() (string, error) {
	if source.IsScheduledLocalRun() {
		return source.SharedDirectoryID, nil
	}
	info, err := os.Lstat(source.Cwd)
	if err != nil || !info.IsDir() {
		return "", errSharedDirectoryChanged
	}
	identity, err := directoryIdentity(source.Cwd, info)
	if err != nil || identity == "" {
		return "", err
	}
	return source.WorkspaceID + ":" + identity, nil
}

func (s *ProjectStore) ownsSharedDirectory(owner WorkspaceRecord) bool {
	if owner.IsManagedDirectory() {
		parent := filepath.Join(s.homeDir, "workspaces")
		root, err := os.Lstat(parent)
		validRoot := err == nil && root.IsDir()
		allocation := managedDirectoryName.MatchString(owner.WorkspaceID) && owner.Cwd == filepath.Join(parent, owner.WorkspaceID)
		return validRoot && allocation
	}
	registered := owner.WorkspaceID == s.homeWorkspaceID && owner.Cwd == s.homeWorkspaceCwd
	return registered && hasWorkspaceLabel(owner, HomeWorkspaceLabel)
}

func (s *ProjectStore) sharedDirectoryMatches(records []WorkspaceRecord, run WorkspaceRecord) bool {
	if !run.IsProjectlessScheduledRun() || run.SharedDirectoryID == "" {
		return false
	}
	for _, owner := range records {
		if owner.Cwd != run.Cwd || owner.IsScheduledLocalRun() || !s.ownsSharedDirectory(owner) {
			continue
		}
		id, err := owner.sharedDirectoryID()
		if err == nil && id == run.SharedDirectoryID {
			return true
		}
	}
	return false
}

// CheckSharedRunDirectory rechecks the binding before offering or applying Undo.
// RestoreWorkspace checks it again under the write lock.
func (s *ProjectStore) CheckSharedRunDirectory(run WorkspaceRecord) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	records, err := s.listWorkspacesLocked()
	if err != nil {
		return err
	}
	if !s.sharedDirectoryMatches(records, run) {
		return errSharedDirectoryChanged
	}
	return nil
}

func (run WorkspaceRecord) ArchivedRunAgent(a AgentRecord) bool {
	sameArchive := run.ArchivedAt != nil && a.ArchivedAt != nil && *run.ArchivedAt == *a.ArchivedAt
	return sameArchive && a.WorkspaceID == run.WorkspaceID && slices.Contains(run.RunArchiveAgentIDs, a.ID)
}

// UndoSharedRun commits prepared sessions and the verified Workspace together.
// A replacement during provider work or a later write rolls back every record
// before readers can observe an active Agent pointing at a different directory.
func (s *AgentStore) UndoSharedRun(run WorkspaceRecord, prepared []AgentRecord) (WorkspaceRecord, []AgentRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !run.IsProjectlessScheduledRun() {
		return WorkspaceRecord{}, nil, ErrArchiveChanged
	}
	txn := newFileTxn(s.storeCore)
	agents := make([]AgentRecord, 0, len(prepared))
	for _, before := range prepared {
		current, err := s.scanAgentsLocked(agentScan{targetFile: before.ID + ".json"})
		if err != nil {
			return WorkspaceRecord{}, nil, txn.rollback(err)
		}
		if !run.ArchivedRunAgent(before) || !slices.ContainsFunc(current, func(a AgentRecord) bool { return reflect.DeepEqual(a, before) }) {
			return WorkspaceRecord{}, nil, txn.rollback(ErrArchiveChanged)
		}
		updated := unarchivedAgent(before)
		if err := s.writeUniqueAgentLocked(txn, updated); err != nil {
			return WorkspaceRecord{}, nil, txn.rollback(err)
		}
		agents = append(agents, updated)
	}
	_, restored, err := s.store.ProjectStore.restoreWorkspaceLocked(txn, run)
	if err != nil {
		return WorkspaceRecord{}, nil, txn.rollback(err)
	}
	return restored, agents, nil
}
