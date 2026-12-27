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
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

// ProjectStore owns the project registry, workspace registry, conflict checks and the Home
// workspace bootstrap.
type ProjectStore struct {
	*storeCore
	store *Store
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

// ListProjects reads all persisted projects from $BYSPACE_HOME/projects/projects.json.
func (s *ProjectStore) ListProjects() ([]ProjectRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readJSONArray[ProjectRecord](s.projectsPath())
}

// UpsertProject inserts or replaces a project record and persists atomically.
func (s *ProjectStore) UpsertProject(record ProjectRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readJSONArray[ProjectRecord](s.projectsPath())
	if err != nil {
		return err
	}
	found := false
	for i := range list {
		if list[i].ProjectID == record.ProjectID {
			list[i] = record
			found = true
			break
		}
	}
	if !found {
		list = append(list, record)
	}
	return writeJSONArray(s.projectsPath(), list)
}

// resolveProjectForDirectory resolves the project a caller named, or derives one for the directory,
// without touching persisted state. archived reports that the named project is currently archived, so
// the caller can reopen it only once it has decided to go ahead.
//
// A named archived project is not an error: project.list hides archived projects, but a projectId
// still reaches workspace.create from routes and workspace descriptors the client cached earlier, and
// a bare "archived project" refusal leaves the user with a directory they can see and no way to open
// a workspace in it. EnsureWorkspaceForCwd already reopens the owning project when an archived
// workspace is reopened, for the same reason.
func (s *ProjectStore) resolveProjectForDirectory(absCwd, projectID string) (ProjectRecord, bool, error) {
	if projectID != "" {
		projects, listErr := s.ListProjects()
		if listErr != nil {
			return ProjectRecord{}, false, listErr
		}
		for _, candidate := range projects {
			if candidate.ProjectID == projectID {
				return candidate, candidate.ArchivedAt != nil, nil
			}
		}
		return ProjectRecord{}, false, fmt.Errorf("unknown project: %s", projectID)
	}
	project, err := s.FindOrCreateProjectForDirectory(absCwd)
	if err != nil {
		return ProjectRecord{}, false, err
	}
	return project, false, nil
}

// reopenProject clears a project's archive stamp and persists it.
func (s *ProjectStore) reopenProject(project ProjectRecord) (ProjectRecord, error) {
	project.ArchivedAt = nil
	project.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.UpsertProject(project); err != nil {
		return ProjectRecord{}, err
	}
	return project, nil
}

func (s *ProjectStore) resolveActiveProjectForDirectory(absCwd, projectID string) (ProjectRecord, error) {
	project, archived, err := s.resolveProjectForDirectory(absCwd, projectID)
	if err != nil {
		return ProjectRecord{}, err
	}
	if archived {
		return s.reopenProject(project)
	}
	return project, nil
}

// EnsureProjectForWorktree resolves the active project for projectRoot (or projectID) without
// creating a local checkout workspace on projectRoot.
func (s *ProjectStore) EnsureProjectForWorktree(projectRoot, projectID string) (ProjectRecord, error) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		absRoot = projectRoot
	}
	return s.resolveActiveProjectForDirectory(absRoot, strings.TrimSpace(projectID))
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

	projects, err := s.ListProjects()
	if err != nil {
		return ProjectRecord{}, err
	}
	for i := range projects {
		if projects[i].ArchivedAt == nil && projects[i].RootPath == absCwd {
			return projects[i], nil
		}
	}

	// A project's directory is not necessarily a repository root: `packages/app` inside a repo
	// is a project too. Asking git for the containing root is what makes "root vs subdirectory"
	// distinguishable in the derived key.
	repoRoot := gitRepoRoot(absCwd)
	kind := "non_git"
	remoteURL := ""
	if repoRoot != "" {
		kind = "git"
		remoteURL = gitRemoteURL(absCwd)
	}
	prjKey := projectkey.Derive(absCwd, remoteURL, repoRoot, "", s.serverID)
	record := ProjectRecord{
		ProjectID:   NewProjectID(),
		RootPath:    absCwd,
		Kind:        kind,
		DisplayName: baseName,
		ProjectKey:  &prjKey,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.UpsertProject(record); err != nil {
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
	if err := os.MkdirAll(homeCwd, 0o700); err != nil {
		return err
	}

	projects, err := readJSONArray[ProjectRecord](s.projectsPath())
	if err != nil {
		return err
	}
	workspaces, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	customName := HomeProjectName
	prjKey := "host:" + serverID + ":" + homeCwd
	homeIndex := -1

	// Presentation is re-asserted on every boot, not only at creation: the names and the label
	// are the daemon's, and a release may change them. A record whose label was lost (hand
	// edit, older build, a bad merge) otherwise stops being recognised as Home, so Chief is no
	// longer pinned and gains a `+` button like an ordinary project.
	for i := range workspaces {
		if !hasWorkspaceLabel(workspaces[i], HomeWorkspaceLabel) {
			continue
		}
		changed := false
		if workspaces[i].DisplayName != HomeWorkspaceTitle {
			workspaces[i].DisplayName = HomeWorkspaceTitle
			changed = true
		}
		if filepath.Clean(workspaces[i].Cwd) != homeCwd {
			workspaces[i].Cwd = homeCwd
			workspaces[i].ProjectID = ""
			workspaces[i].UpdatedAt = now
			changed = true
		}
		if changed {
			if err := writeJSONArray(s.workspacesPath(), workspaces); err != nil {
				return err
			}
		}
		if workspaces[i].ProjectID == "" {
			homeIndex = i
			break
		}
		return s.moveHomeAgentsLocked(workspaces[i].WorkspaceID, homeCwd, now)
	}

	// No record carries the label. If one lives at the Home directory, re-badge it instead of
	// creating a duplicate.
	for i := range workspaces {
		if homeIndex >= 0 {
			break
		}
		if filepath.Clean(workspaces[i].Cwd) != filepath.Clean(homeCwd) || workspaces[i].ArchivedAt != nil {
			continue
		}
		workspaces[i].Labels = append(workspaces[i].Labels, HomeWorkspaceLabel)
		for j := range projects {
			if projects[j].ProjectID == workspaces[i].ProjectID && projects[j].CustomName == nil {
				customName := HomeProjectName
				projects[j].CustomName = &customName
				if err := writeJSONArray(s.projectsPath(), projects); err != nil {
					return err
				}
				break
			}
		}
		return writeJSONArray(s.workspacesPath(), workspaces)
	}

	var prjID string
	for i := range projects {
		if projects[i].RootPath == homeCwd && projects[i].ArchivedAt == nil {
			prjID = projects[i].ProjectID
			if projects[i].CustomName == nil {
				projects[i].CustomName = &customName
				if err := writeJSONArray(s.projectsPath(), projects); err != nil {
					return err
				}
			}
			break
		}
	}
	if prjID == "" {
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
		if err := writeJSONArray(s.projectsPath(), projects); err != nil {
			return err
		}
		prjID = prj.ProjectID
	}
	if homeIndex >= 0 {
		workspaces[homeIndex].ProjectID = prjID
		if err := writeJSONArray(s.workspacesPath(), workspaces); err != nil {
			return err
		}
		return s.moveHomeAgentsLocked(workspaces[homeIndex].WorkspaceID, homeCwd, now)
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
	return writeJSONArray(s.workspacesPath(), workspaces)
}

func (s *ProjectStore) moveHomeAgentsLocked(workspaceID, homeCwd, now string) error {
	agents, err := s.store.AgentStore.listAgentsLocked()
	if err != nil {
		return err
	}
	for _, record := range agents {
		if record.WorkspaceID != workspaceID || filepath.Clean(record.Cwd) == filepath.Clean(homeCwd) {
			continue
		}
		oldPath := filepath.Join(s.store.AgentStore.agentsBaseDir(), ProjectDirNameFromCwd(record.Cwd), record.ID+".json")
		record.Cwd = homeCwd
		record.UpdatedAt = now
		if err := s.store.AgentStore.upsertAgentLocked(record); err != nil {
			return err
		}
		newPath := filepath.Join(s.store.AgentStore.agentsBaseDir(), ProjectDirNameFromCwd(record.Cwd), record.ID+".json")
		if oldPath != newPath {
			if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}
