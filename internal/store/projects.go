package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

// ProjectStore owns the project registry, workspace registry, conflict checks and the Home
// workspace bootstrap.
type ProjectStore struct {
	*storeCore
	store *Store
	// Only successful Home bootstrap establishes this binding. Labels are editable.
	homeWorkspaceID  string
	homeWorkspaceCwd string
}

// ProjectRecord is the persisted project shape documented in docs/data-model.md.
type ProjectRecord struct {
	ProjectID          string  `json:"projectId"`
	RootPath           string  `json:"rootPath"`
	Kind               string  `json:"kind"` // "git" | "non_git" | "directory"
	DisplayName        string  `json:"displayName"`
	ProjectKey         *string `json:"projectKey"`
	CustomName         *string `json:"customName"`
	CustomIconRevision *string `json:"customIconRevision"`
	CreatedAt          string  `json:"createdAt"`
	UpdatedAt          string  `json:"updatedAt"`
	ArchivedAt         *string `json:"archivedAt"`
}

// NewProjectID generates an opaque "prj_<16 hex>" identifier.
func NewProjectID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "prj_" + hex.EncodeToString(b[:])
}

func (s *ProjectStore) projectsPath() string {
	return filepath.Join(s.homeDir, home.ProjectsFile)
}

func (s *ProjectStore) listProjectsLocked() ([]ProjectRecord, error) {
	return readJSONArray[ProjectRecord](s.projectsPath())
}

func findProjectIndex(projects []ProjectRecord, projectID string) int {
	for i := range projects {
		if projects[i].ProjectID == projectID {
			return i
		}
	}
	return -1
}

// ListProjects reads all persisted projects from $BYSPACE_HOME/projects/projects.json.
func (s *ProjectStore) ListProjects() ([]ProjectRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listProjectsLocked()
}

// UpsertProject inserts or replaces a project record and persists atomically.
func (s *ProjectStore) UpsertProject(record ProjectRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upsertProjectLocked(record)
}

func (s *ProjectStore) upsertProjectLocked(record ProjectRecord) error {
	list, err := s.listProjectsLocked()
	if err != nil {
		return err
	}
	if index := findProjectIndex(list, record.ProjectID); index >= 0 {
		list[index] = record
	} else {
		list = append(list, record)
	}
	return s.writeJSONValue(s.projectsPath(), list, 0o600)
}

// UpdateProject mutates one project record atomically under the store lock.
// It returns nil when no record has that id.
func (s *ProjectStore) UpdateProject(projectID string, mutate func(*ProjectRecord) error) (*ProjectRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.listProjectsLocked()
	if err != nil {
		return nil, err
	}
	index := findProjectIndex(list, projectID)
	if index < 0 {
		return nil, nil
	}
	if err := mutate(&list[index]); err != nil {
		return nil, err
	}
	if err := s.writeJSONValue(s.projectsPath(), list, 0o600); err != nil {
		return nil, err
	}
	record := list[index]
	return &record, nil
}

func (s *ProjectStore) makeProjectRecordLocked(absCwd, displayName, now string) ProjectRecord {
	repoRoot := gitRepoRoot(absCwd)
	kind := "non_git"
	remoteURL := ""
	if repoRoot != "" {
		kind = "git"
		remoteURL = gitRemoteURL(absCwd)
	}
	prjKey := projectkey.Derive(absCwd, remoteURL, repoRoot, "", s.serverID)
	return ProjectRecord{
		ProjectID:   NewProjectID(),
		RootPath:    absCwd,
		Kind:        kind,
		DisplayName: displayName,
		ProjectKey:  &prjKey,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

// EnsureProjectForWorktree resolves the active project for projectRoot (or projectID) without
// creating a local checkout workspace on projectRoot.
func (s *ProjectStore) EnsureProjectForWorktree(projectRoot, projectID string) (ProjectRecord, error) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		absRoot = projectRoot
	}
	trimmedProjectID := strings.TrimSpace(projectID)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	s.mu.Lock()
	defer s.mu.Unlock()
	projects, err := s.listProjectsLocked()
	if err != nil {
		return ProjectRecord{}, err
	}
	if trimmedProjectID != "" {
		index := findProjectIndex(projects, trimmedProjectID)
		if index < 0 {
			return ProjectRecord{}, fmt.Errorf("unknown project: %s", trimmedProjectID)
		}
		if projects[index].ArchivedAt == nil {
			return projects[index], nil
		}
		projects[index].ArchivedAt = nil
		projects[index].UpdatedAt = now
		if err := s.writeJSONValue(s.projectsPath(), projects, 0o600); err != nil {
			return ProjectRecord{}, err
		}
		return projects[index], nil
	}
	for i := range projects {
		if projects[i].ArchivedAt == nil && pathutil.AreEquivalent(projects[i].RootPath, absRoot) {
			return projects[i], nil
		}
	}
	baseName := filepath.Base(absRoot)
	if baseName == "" || baseName == "/" || baseName == "." {
		baseName = "project"
	}
	record := s.makeProjectRecordLocked(absRoot, baseName, now)
	projects = append(projects, record)
	if err := s.writeJSONValue(s.projectsPath(), projects, 0o600); err != nil {
		return ProjectRecord{}, err
	}
	return record, nil
}

// FindOrCreateProjectForDirectory returns the project that owns cwd, creating only the project.
//
// This is the split Node makes: `findOrCreateProjectForDirectory` adds a project, and a
// workspace appears only when the user opens or creates one. Keeping the two together makes
// "add project" silently produce an empty workspace, which the sidebar then shows as a
// project with content the user never asked for.
func (s *ProjectStore) FindOrCreateProjectForDirectory(cwd string) (ProjectRecord, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = cwd
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	baseName := filepath.Base(absCwd)
	if baseName == "" || baseName == "/" || baseName == "." {
		baseName = "project"
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	projects, err := s.listProjectsLocked()
	if err != nil {
		return ProjectRecord{}, err
	}
	for i := range projects {
		if projects[i].ArchivedAt == nil && pathutil.AreEquivalent(projects[i].RootPath, absCwd) {
			return projects[i], nil
		}
	}
	record := s.makeProjectRecordLocked(absCwd, baseName, now)
	projects = append(projects, record)
	if err := s.writeJSONValue(s.projectsPath(), projects, 0o600); err != nil {
		return ProjectRecord{}, err
	}
	return record, nil
}

// gitRemoteURL reads origin's URL for the repository at repoPath, or "" when there is none.
func gitRemoteURL(repoPath string) string {
	out, err := proc.Command("git", "-C", repoPath, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// SetServerID records the daemon's own identity for project-key derivation.
func (s *ProjectStore) SetServerID(serverID string) {
	s.mu.Lock()
	s.serverID = serverID
	s.mu.Unlock()
}

// gitRepoRoot returns the repository root that contains repoPath, or "" when it is not in a
// repository. The value feeds project-key derivation: a repo root and one of its subdirectories
// are different projects (`#subdir:` suffix), while being the root itself is not.
func gitRepoRoot(repoPath string) string {
	// Most stores operate on ordinary directories. Walk ancestors for .git first so a non-repository
	// does not spawn a git process on every conflict check; still honour explicit git environment.
	if root, ok := enclosingGitRoot(repoPath); ok {
		return root
	}
	if strings.TrimSpace(os.Getenv("GIT_DIR")) == "" && strings.TrimSpace(os.Getenv("GIT_WORK_TREE")) == "" {
		return ""
	}
	out, err := proc.Command("git", "-C", repoPath, "rev-parse", "--show-toplevel").Output()
	if err == nil {
		if root := strings.TrimSpace(string(out)); root != "" {
			return root
		}
	}
	// A directory holding a `.git` entry is a repository root even when the git binary is
	// missing or the entry is a plain directory (worktrees, fixtures).
	if _, statErr := os.Stat(filepath.Join(repoPath, ".git")); statErr == nil {
		return repoPath
	}
	return ""
}

func enclosingGitRoot(repoPath string) (string, bool) {
	abs, err := filepath.Abs(repoPath)
	if err != nil {
		abs = filepath.Clean(repoPath)
	}
	current := abs
	for {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			return current, true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", false
		}
		current = parent
	}
}

// RebuildWorkspaceRegistryFromAgents recreates the workspace registry from agent records.
//
// Ported from bootstrapWorkspaceRegistries. The registry can be lost while agent records survive
// (a partial home copy, a failed write, an old install upgraded in place). Without this the
// sidebar shows nothing and every agent becomes unreachable, even though its session file and
// history are intact.
//
// Only agents whose working directory still exists are considered: a missing directory cannot be
// registered, and inventing a workspace for it would put an entry in the sidebar that fails the
// moment it is opened.
func (s *ProjectStore) RebuildWorkspaceRegistryFromAgents() (int, error) {
	workspaces, err := s.ListWorkspaces()
	if err != nil {
		return 0, err
	}
	if len(workspaces) > 0 {
		// Registry is intact; nothing to rebuild.
		return 0, nil
	}

	agents, err := s.store.AgentStore.ListAgents()
	if err != nil {
		return 0, err
	}

	type candidate struct {
		cwd       string
		createdAt string
		updatedAt string
	}
	byDir := make(map[string]*candidate)
	for _, rec := range agents {
		if rec.ArchivedAt != nil || strings.TrimSpace(rec.Cwd) == "" {
			continue
		}
		info, statErr := os.Stat(rec.Cwd)
		if statErr != nil || !info.IsDir() {
			continue
		}
		resolved := filepath.Clean(rec.Cwd)
		existing, ok := byDir[resolved]
		if !ok {
			byDir[resolved] = &candidate{cwd: resolved, createdAt: rec.CreatedAt, updatedAt: rec.UpdatedAt}
			continue
		}
		// The workspace takes the earliest creation and the latest activity across its agents.
		if rec.CreatedAt != "" && (existing.createdAt == "" || rec.CreatedAt < existing.createdAt) {
			existing.createdAt = rec.CreatedAt
		}
		if rec.UpdatedAt > existing.updatedAt {
			existing.updatedAt = rec.UpdatedAt
		}
	}

	// Sorted so a rebuild is deterministic instead of following map order.
	dirs := make([]string, 0, len(byDir))
	for dir := range byDir {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)

	created := 0
	for _, dir := range dirs {
		c := byDir[dir]
		if _, _, err := s.EnsureWorkspaceForCwd(c.cwd); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}

const (
	HomeWorkspaceLabel   = "byspace.home-workspace"
	HomeWorkspaceTitle   = "Chief"
	HomeProjectName      = "BySpace-WorkSpace"
	HomeWorkspaceDirName = "chief"
)

func hasWorkspaceLabel(ws WorkspaceRecord, target string) bool {
	for _, lbl := range ws.Labels {
		if lbl == target {
			return true
		}
	}
	return false
}

// EnsureHomeWorkspace ensures the daemon-owned Chief home workspace ($BYSPACE_HOME/chief)
// exists with the reserved "byspace.home-workspace" label and "BySpace-WorkSpace" project name.
func (s *ProjectStore) EnsureHomeWorkspace(serverID string) error {
	return s.EnsureHomeWorkspaceAt(serverID, filepath.Join(s.homeDir, HomeWorkspaceDirName))
}

// EnsureHomeWorkspaceAt applies the optional Chief workspace setting while preserving the
// reserved Home identity. Existing agent records keep their workspace ID when the path changes.
func (s *ProjectStore) EnsureHomeWorkspaceAt(serverID, homeCwd string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(homeCwd) == "" {
		homeCwd = filepath.Join(s.homeDir, HomeWorkspaceDirName)
	}
	homeCwd = filepath.Clean(homeCwd)
	registerHome := func(ws WorkspaceRecord) {
		s.homeWorkspaceID, s.homeWorkspaceCwd = ws.WorkspaceID, ws.Cwd
	}
	if err := os.MkdirAll(homeCwd, 0o700); err != nil {
		return err
	}

	projects, err := s.listProjectsLocked()
	if err != nil {
		return err
	}
	workspaces, err := s.listWorkspacesLocked()
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	projectsDirty := false
	workspacesDirty := false
	homeIndex := -1
	labelled := false

	// Presentation is re-asserted on every boot, not only at creation: the names and the label
	// are the daemon's, and a release may change them. A record whose label was lost (hand
	// edit, older build, a bad merge) otherwise stops being recognised as Home, so Chief is no
	// longer pinned and gains a `+` button like an ordinary project.
	for i := range workspaces {
		if !hasWorkspaceLabel(workspaces[i], HomeWorkspaceLabel) {
			continue
		}
		labelled = true
		homeIndex = i
		if workspaces[i].DisplayName != HomeWorkspaceTitle {
			workspaces[i].DisplayName = HomeWorkspaceTitle
			workspacesDirty = true
		}
		if !pathutil.AreEquivalent(workspaces[i].Cwd, homeCwd) {
			workspaces[i].Cwd = homeCwd
			workspaces[i].ProjectID = ""
			workspaces[i].UpdatedAt = now
			workspacesDirty = true
		}
		break
	}

	if labelled && workspaces[homeIndex].ProjectID != "" {
		txn := newFileTxn(s.storeCore)
		if workspacesDirty {
			if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
				return err
			}
		}
		if err := s.moveHomeAgentsLocked(txn, workspaces[homeIndex].WorkspaceID, homeCwd, now); err != nil {
			return txn.rollback(err)
		}
		registerHome(workspaces[homeIndex])
		return nil
	}

	if !labelled {
		// No record carries the label. If one lives at the Home directory, re-badge it instead of
		// creating a duplicate.
		for i := range workspaces {
			if !workspaces[i].IsActiveOrdinary() || !pathutil.AreEquivalent(workspaces[i].Cwd, homeCwd) {
				continue
			}
			workspaces[i].Labels = append(workspaces[i].Labels, HomeWorkspaceLabel)
			workspacesDirty = true
			if pIdx := findProjectIndex(projects, workspaces[i].ProjectID); pIdx >= 0 && projects[pIdx].CustomName == nil {
				customName := HomeProjectName
				projects[pIdx].CustomName = &customName
				projectsDirty = true
			}
			txn := newFileTxn(s.storeCore)
			if projectsDirty {
				if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
					return err
				}
			}
			if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
				return txn.rollback(err)
			}
			registerHome(workspaces[i])
			return nil
		}
	}

	prjID := ""
	for i := range projects {
		if projects[i].ArchivedAt == nil && pathutil.AreEquivalent(projects[i].RootPath, homeCwd) {
			prjID = projects[i].ProjectID
			if projects[i].CustomName == nil {
				customName := HomeProjectName
				projects[i].CustomName = &customName
				projectsDirty = true
			}
			break
		}
	}
	if prjID == "" {
		customName := HomeProjectName
		prjKey := "host:" + serverID + ":" + homeCwd
		prj := ProjectRecord{
			ProjectID:   NewProjectID(),
			RootPath:    homeCwd,
			Kind:        "directory",
			DisplayName: HomeWorkspaceDirName,
			ProjectKey:  &prjKey,
			CustomName:  &customName,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		projects = append(projects, prj)
		projectsDirty = true
		prjID = prj.ProjectID
	}
	if homeIndex >= 0 {
		workspaces[homeIndex].ProjectID = prjID
		workspacesDirty = true
		txn := newFileTxn(s.storeCore)
		if projectsDirty {
			if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
				return err
			}
		}
		if workspacesDirty {
			if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
				return txn.rollback(err)
			}
		}
		if err := s.moveHomeAgentsLocked(txn, workspaces[homeIndex].WorkspaceID, homeCwd, now); err != nil {
			return txn.rollback(err)
		}
		registerHome(workspaces[homeIndex])
		return nil
	}

	ws := WorkspaceRecord{
		WorkspaceID: NewWorkspaceID(),
		ProjectID:   prjID,
		Cwd:         homeCwd,
		Kind:        "directory",
		DisplayName: HomeWorkspaceTitle,
		Labels:      []string{HomeWorkspaceLabel},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	workspaces = append([]WorkspaceRecord{ws}, workspaces...)
	txn := newFileTxn(s.storeCore)
	if projectsDirty {
		if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
			return err
		}
	}
	if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
		return txn.rollback(err)
	}
	registerHome(ws)
	return nil
}

func (s *ProjectStore) moveHomeAgentsLocked(txn *fileTxn, workspaceID, homeCwd, now string) error {
	agents, err := s.store.AgentStore.listAgentsLocked()
	if err != nil {
		return err
	}
	base := s.store.AgentStore.agentsBaseDir()
	for _, record := range agents {
		if record.WorkspaceID != workspaceID || pathutil.AreEquivalent(record.Cwd, homeCwd) {
			continue
		}
		paths, err := s.store.AgentStore.agentRecordPathsLocked(record.ID)
		if err != nil {
			return err
		}
		record.Cwd = homeCwd
		record.UpdatedAt = now
		target := filepath.Join(base, ProjectDirNameFromCwd(record.Cwd), record.ID+".json")
		if err := txn.writeJSON(target, record, 0o600); err != nil {
			return err
		}
		for _, path := range paths {
			if path == target {
				continue
			}
			if err := txn.remove(path); err != nil {
				return err
			}
		}
	}
	return nil
}
