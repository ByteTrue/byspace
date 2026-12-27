package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

// WorkspaceRecord is the persisted workspace shape documented in docs/data-model.md.
type WorkspaceRecord struct {
	WorkspaceID string `json:"workspaceId"`
	ProjectID   string `json:"projectId"`
	Cwd         string `json:"cwd"`
	Kind        string `json:"kind"` // "local_checkout" | "worktree" | "directory"
	// UntrustedSource marks a workspace checked out from someone else's change request. Its
	// byspace.json belongs to that author, so setup and scripts stay blocked until the user
	// explicitly allows them (`workspace.setup` clears it).
	UntrustedSource              *UntrustedSource `json:"untrustedSource,omitempty"`
	DisplayName                  string           `json:"displayName"`
	Branch                       *string          `json:"branch"`
	WorktreeRoot                 *string          `json:"worktreeRoot"`
	BaseBranch                   *string          `json:"baseBranch"`
	IsBySpaceOwnedWorktree       bool             `json:"isBySpaceOwnedWorktree"`
	MainRepoRoot                 *string          `json:"mainRepoRoot"`
	CreatedAt                    string           `json:"createdAt"`
	UpdatedAt                    string           `json:"updatedAt"`
	ArchivedAt                   *string          `json:"archivedAt"`
	ArchiveRequestID             string           `json:"archiveRequestId,omitempty"`
	AutoArchivedChangeRequestURL *string          `json:"autoArchivedChangeRequestUrl"`
	PinnedAt                     *string          `json:"pinnedAt"`
	Labels                       []string         `json:"labels,omitempty"`
	// BranchAutoNameEligible tracks a newly created branch-off worktree that started with a
	// generated slug (no explicit branchName) and has not yet been auto-renamed or manually touched.
	BranchAutoNameEligible bool    `json:"branchAutoNameEligible,omitempty"`
	InitialAutoBranch      *string `json:"initialAutoBranch,omitempty"`
	// Title is the user-visible workspace title, layered over the derived display name.
	Title *string `json:"title,omitempty"`
	// Metadata is the structured, JSON-serializable workspace metadata map.
	Metadata map[string]any `json:"metadata,omitempty"`
	// Background hides a workspace from default listings and the sidebar.
	Background bool `json:"background,omitempty"`
	// IsBySpaceOwnedDirectory marks a standalone, projectless managed workspace directory.
	IsBySpaceOwnedDirectory bool `json:"isBySpaceOwnedDirectory,omitempty"`
	// ParentWorkspaceID records creation ancestry, independent of placement.
	ParentWorkspaceID string `json:"parentWorkspaceId,omitempty"`
}

// UntrustedSource records the change request a workspace was checked out from.
//
// It is defined here because the workspace record persists it and the workspace package depends on the store.
type UntrustedSource struct {
	Kind           string `json:"kind"` // "change_request"
	Forge          string `json:"forge"`
	Number         int    `json:"number"`
	HeadRepository string `json:"headRepository"`
}

// IsBlocked reports whether automation must be refused for this source.
//
// A missing head repository means the change request came from this repository, which the user
// already trusts — only a cross-repository checkout blocks.
func (s *UntrustedSource) IsBlocked() bool {
	return s != nil && s.Kind == "change_request" && s.HeadRepository != ""
}

// NewWorkspaceID generates an opaque "wks_<16 hex>" identifier.
func NewWorkspaceID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "wks_" + hex.EncodeToString(b[:])
}

func (s *ProjectStore) workspacesPath() string {
	return filepath.Join(s.homeDir, home.WorkspacesFile)
}

// ListWorkspaces reads all persisted workspaces from $BYSPACE_HOME/projects/workspaces.json.
func (s *ProjectStore) ListWorkspaces() ([]WorkspaceRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readJSONArray[WorkspaceRecord](s.workspacesPath())
}

// UpsertWorkspace inserts or replaces a workspace record and persists atomically.
func (s *ProjectStore) UpsertWorkspace(record WorkspaceRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return err
	}
	found := false
	for i := range list {
		if list[i].WorkspaceID == record.WorkspaceID {
			list[i] = record
			found = true
			break
		}
	}
	if !found {
		list = append(list, record)
	}
	return writeJSONArray(s.workspacesPath(), list)
}

// UpdateWorkspace mutates one workspace record atomically under the store lock.
// It returns nil when no record has that id.
func (s *ProjectStore) UpdateWorkspace(workspaceID string, mutate func(*WorkspaceRecord) error) (*WorkspaceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].WorkspaceID != workspaceID {
			continue
		}
		if err := mutate(&list[i]); err != nil {
			return nil, err
		}
		if err := writeJSONArray(s.workspacesPath(), list); err != nil {
			return nil, err
		}
		record := list[i]
		return &record, nil
	}
	return nil, nil
}

// EnsureWorkspaceForCwd finds an active workspace matching cwd, or creates a project + workspace pair.
func (s *ProjectStore) EnsureWorkspaceForCwd(cwd string) (ProjectRecord, WorkspaceRecord, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = cwd
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	baseName := filepath.Base(absCwd)
	if baseName == "" || baseName == "/" || baseName == "." {
		baseName = "workspace"
	}

	projects, err := s.ListProjects()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	workspaces, err := s.ListWorkspaces()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}

	for _, ws := range workspaces {
		if ws.ArchivedAt == nil && pathutil.AreEquivalent(ws.Cwd, absCwd) {
			for _, prj := range projects {
				if prj.ProjectID == ws.ProjectID {
					return prj, ws, nil
				}
			}
		}
	}

	// An archived workspace at this path is the one the user means when they open it: bring it
	// back rather than creating a second workspace for a directory that already has one. Without
	// this, opening an archived workspace leaves the archive entry in place and adds a duplicate
	// — the sidebar grows a second row for the same directory every time.
	for i := range workspaces {
		ws := workspaces[i]
		if ws.ArchivedAt == nil || !pathutil.AreEquivalent(ws.Cwd, absCwd) {
			continue
		}
		var owningProject *ProjectRecord
		for j := range projects {
			if projects[j].ProjectID == ws.ProjectID {
				owningProject = &projects[j]
				break
			}
		}
		if owningProject == nil {
			// An orphaned workspace record whose project is gone: creating a fresh one is the
			// only coherent answer.
			continue
		}
		branch := ""
		if owningProject.Kind == "git" && ws.Kind != "directory" && !hasWorkspaceLabel(ws, HomeWorkspaceLabel) {
			if b, bErr := gitCurrentBranch(ws.Cwd); bErr == nil && b != "" && b != "HEAD" {
				branch = b
				ws.Branch = &branch
			}
		}
		if !hasWorkspaceLabel(ws, HomeWorkspaceLabel) {
			if conflict, cErr := s.FindActiveWorkspaceConflict(ws.Cwd, ws.ProjectID, owningProject.Kind, branch, owningProject.RootPath, ws.WorkspaceID); cErr != nil {
				return ProjectRecord{}, WorkspaceRecord{}, cErr
			} else if conflict != nil {
				return ProjectRecord{}, WorkspaceRecord{}, conflict
			}
			ws.DisplayName = DeriveWorkspaceDisplayName(ws.Cwd)
		}
		if owningProject.ArchivedAt != nil {
			// The project itself is archived. Reopening a single workspace would leave it in an
			// archived project that the sidebar does not render.
			unarchivedProject := *owningProject
			unarchivedProject.ArchivedAt = nil
			unarchivedProject.UpdatedAt = now
			if err := s.UpsertProject(unarchivedProject); err != nil {
				return ProjectRecord{}, WorkspaceRecord{}, err
			}
			*owningProject = unarchivedProject
		}
		ws.ArchivedAt = nil
		ws.ArchiveRequestID = ""
		ws.UpdatedAt = now
		if err := s.UpsertWorkspace(ws); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
		return *owningProject, ws, nil
	}

	var matchedProject *ProjectRecord
	for i := range projects {
		if projects[i].ArchivedAt == nil && pathutil.AreEquivalent(projects[i].RootPath, absCwd) {
			matchedProject = &projects[i]
			break
		}
	}
	if matchedProject == nil {
		repoRoot := gitRepoRoot(absCwd)
		kind := "non_git"
		remoteURL := ""
		if repoRoot != "" {
			kind = "git"
			remoteURL = gitRemoteURL(absCwd)
		}
		prjKey := projectkey.Derive(absCwd, remoteURL, repoRoot, "", s.serverID)
		newPrj := ProjectRecord{
			ProjectID:   NewProjectID(),
			RootPath:    absCwd,
			Kind:        kind,
			DisplayName: baseName,
			ProjectKey:  &prjKey,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := s.UpsertProject(newPrj); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
		matchedProject = &newPrj
	}

	wsKind := "directory"
	var branchPtr *string
	branchStr := ""
	if matchedProject.Kind == "git" {
		wsKind = "local_checkout"
		if b, bErr := gitCurrentBranch(absCwd); bErr == nil && b != "" && b != "HEAD" {
			branchStr = b
			branchPtr = &branchStr
		}
	}
	if conflict, cErr := s.FindActiveWorkspaceConflict(absCwd, matchedProject.ProjectID, matchedProject.Kind, branchStr, matchedProject.RootPath, ""); cErr != nil {
		return ProjectRecord{}, WorkspaceRecord{}, cErr
	} else if conflict != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflict
	}
	rootCopy := absCwd
	newWS := WorkspaceRecord{
		WorkspaceID:  NewWorkspaceID(),
		ProjectID:    matchedProject.ProjectID,
		Cwd:          absCwd,
		Kind:         wsKind,
		DisplayName:  DeriveWorkspaceDisplayName(absCwd),
		Branch:       branchPtr,
		WorktreeRoot: &rootCopy,
		MainRepoRoot: &rootCopy,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.UpsertWorkspace(newWS); err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	return *matchedProject, newWS, nil
}

const (
	WorkspaceConflictAlreadyExists  = "workspace_already_exists"
	WorkspaceConflictBranchOccupied = "branch_already_occupied"
)

// WorkspaceConflictError reports that creating or restoring a workspace would violate the
// one-active-workspace-per-branch-and-directory invariant (ADR-0001).
type WorkspaceConflictError struct {
	Code                string
	ExistingWorkspaceID string
	Cwd                 string
	Branch              string
	Message             string
}

func (e *WorkspaceConflictError) Error() string {
	return e.Message
}

// FindActiveWorkspaceConflict checks whether an unarchived workspace already occupies cwd,
// the non-Git project, or the target Git branch in the same repository.
func (s *ProjectStore) FindActiveWorkspaceConflict(cwd, projectID, projectKind, branch, repoRootFallback, excludeWorkspaceID string) (*WorkspaceConflictError, error) {
	absCwd := strings.TrimSpace(cwd)
	if absCwd != "" {
		if abs, err := filepath.Abs(absCwd); err == nil {
			absCwd = abs
		}
	}
	targetBranch := strings.TrimSpace(branch)
	if targetBranch == "HEAD" {
		targetBranch = ""
	}
	targetRepoRoot := ""
	if absCwd != "" {
		targetRepoRoot = gitRepoRoot(absCwd)
		if targetBranch == "" && targetRepoRoot != "" {
			if b, err := gitCurrentBranch(absCwd); err == nil && b != "" && b != "HEAD" {
				targetBranch = b
			}
		}
	}
	if targetRepoRoot == "" && strings.TrimSpace(repoRootFallback) != "" {
		fallback := strings.TrimSpace(repoRootFallback)
		if abs, err := filepath.Abs(fallback); err == nil {
			fallback = abs
		}
		targetRepoRoot = gitRepoRoot(fallback)
		if targetRepoRoot == "" {
			targetRepoRoot = fallback
		}
	}

	workspaces, err := s.ListWorkspaces()
	if err != nil {
		return nil, err
	}
	for _, ws := range workspaces {
		if ws.ArchivedAt != nil || ws.WorkspaceID == excludeWorkspaceID {
			continue
		}
		if absCwd != "" && pathutil.AreEquivalent(ws.Cwd, absCwd) {
			return &WorkspaceConflictError{
				Code:                WorkspaceConflictAlreadyExists,
				ExistingWorkspaceID: ws.WorkspaceID,
				Cwd:                 ws.Cwd,
				Branch:              targetBranch,
				Message:             "An active workspace already exists for this directory.",
			}, nil
		}
		if projectKind == "non_git" && projectID != "" && ws.ProjectID == projectID {
			return &WorkspaceConflictError{
				Code:                WorkspaceConflictAlreadyExists,
				ExistingWorkspaceID: ws.WorkspaceID,
				Cwd:                 ws.Cwd,
				Message:             "An active workspace already exists for this project.",
			}, nil
		}
		if targetBranch != "" && workspaceMatchesGitScope(ws, projectID, targetRepoRoot) {
			wsBranch := activeWorkspaceBranch(ws)
			if wsBranch == targetBranch {
				return &WorkspaceConflictError{
					Code:                WorkspaceConflictBranchOccupied,
					ExistingWorkspaceID: ws.WorkspaceID,
					Cwd:                 ws.Cwd,
					Branch:              targetBranch,
					Message:             fmt.Sprintf("Branch %q already has an active workspace.", targetBranch),
				}, nil
			}
		}
	}
	return nil, nil
}

func workspaceMatchesGitScope(ws WorkspaceRecord, projectID, targetRepoRoot string) bool {
	if projectID != "" && ws.ProjectID == projectID {
		return true
	}
	if targetRepoRoot == "" {
		return false
	}
	if ws.MainRepoRoot != nil && strings.TrimSpace(*ws.MainRepoRoot) != "" && pathutil.AreEquivalent(*ws.MainRepoRoot, targetRepoRoot) {
		return true
	}
	return pathutil.AreEquivalent(ws.Cwd, targetRepoRoot)
}

func activeWorkspaceBranch(ws WorkspaceRecord) string {
	if strings.TrimSpace(ws.Cwd) != "" {
		if b, err := gitCurrentBranch(ws.Cwd); err == nil && b != "" && b != "HEAD" {
			return b
		}
	}
	if ws.Branch != nil {
		b := strings.TrimSpace(*ws.Branch)
		if b != "" && b != "HEAD" {
			return b
		}
	}
	return ""
}

// ListOccupiedBranchesForRepo returns active workspace branches whose project/repo root matches
// cwd or mainRepoRoot.
func (s *ProjectStore) ListOccupiedBranchesForRepo(cwd, mainRepoRoot string) []string {
	targetRoot := strings.TrimSpace(mainRepoRoot)
	if targetRoot == "" {
		absCwd := strings.TrimSpace(cwd)
		if absCwd != "" {
			if abs, err := filepath.Abs(absCwd); err == nil {
				absCwd = abs
			}
			targetRoot = gitRepoRoot(absCwd)
			if targetRoot == "" {
				targetRoot = absCwd
			}
		}
	}
	if targetRoot == "" {
		return nil
	}
	workspaces, err := s.ListWorkspaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, ws := range workspaces {
		if ws.ArchivedAt != nil || !workspaceMatchesGitScope(ws, "", targetRoot) {
			continue
		}
		if b := activeWorkspaceBranch(ws); b != "" {
			out = append(out, b)
		}
	}
	return out
}

// CreateWorkspaceForDirectory creates a new workspace for an existing directory, enforcing the
// one-active-workspace-per-branch-and-directory invariant (ADR-0001).
func (s *ProjectStore) CreateWorkspaceForDirectory(cwd, projectID string) (ProjectRecord, WorkspaceRecord, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = cwd
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	trimmedProjectID := strings.TrimSpace(projectID)

	wsKind := "directory"
	var branchPtr *string
	if gitRepoRoot(absCwd) != "" {
		wsKind = "local_checkout"
		if b, bErr := gitCurrentBranch(absCwd); bErr == nil && b != "" && b != "HEAD" {
			branchPtr = &b
		}
	}
	branchName := ""
	if branchPtr != nil {
		branchName = *branchPtr
	}

	// Check active workspace conflicts before resolving/creating a project so a rejected call on
	// an already-active worktree directory cannot leave an orphan standalone project behind.
	if trimmedProjectID == "" {
		if conflict, conflictErr := s.FindActiveWorkspaceConflict(absCwd, "", "", branchName, absCwd, ""); conflictErr != nil {
			return ProjectRecord{}, WorkspaceRecord{}, conflictErr
		} else if conflict != nil {
			return ProjectRecord{}, WorkspaceRecord{}, conflict
		}
	}

	project, archived, err := s.resolveProjectForDirectory(absCwd, trimmedProjectID)
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}

	if conflict, conflictErr := s.FindActiveWorkspaceConflict(absCwd, project.ProjectID, project.Kind, branchName, project.RootPath, ""); conflictErr != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflictErr
	} else if conflict != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflict
	}

	// Reopen only now that the create is going ahead: a rejected call must not leave an
	// unarchived project behind.
	if archived {
		project, err = s.reopenProject(project)
		if err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
	}

	rootCopy := absCwd
	record := WorkspaceRecord{
		WorkspaceID:  NewWorkspaceID(),
		ProjectID:    project.ProjectID,
		Cwd:          absCwd,
		Kind:         wsKind,
		DisplayName:  DeriveWorkspaceDisplayName(absCwd),
		Branch:       branchPtr,
		WorktreeRoot: &rootCopy,
		MainRepoRoot: &rootCopy,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.UpsertWorkspace(record); err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	return project, record, nil
}

// ClearWorkspaceBranchAutoNameEligibility clears branch auto-naming eligibility atomically for one workspace.
func (s *ProjectStore) ClearWorkspaceBranchAutoNameEligibility(workspaceID string) error {
	if strings.TrimSpace(workspaceID) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return err
	}
	changed := false
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for i := range list {
		if list[i].WorkspaceID == workspaceID && list[i].BranchAutoNameEligible {
			list[i].BranchAutoNameEligible = false
			list[i].UpdatedAt = now
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeJSONArray(s.workspacesPath(), list)
}

// ClearWorkspaceBranchAutoNameEligibilityAtCwd clears branch auto-naming eligibility for every
// active workspace at cwd atomically under the store mutex.
func (s *ProjectStore) ClearWorkspaceBranchAutoNameEligibilityAtCwd(cwd string) error {
	if strings.TrimSpace(cwd) == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return err
	}
	changed := false
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for i := range list {
		if list[i].ArchivedAt == nil && pathutil.AreEquivalent(list[i].Cwd, cwd) && list[i].BranchAutoNameEligible {
			list[i].BranchAutoNameEligible = false
			list[i].UpdatedAt = now
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return writeJSONArray(s.workspacesPath(), list)
}

// ArchiveWorkspace sets ArchivedAt on a workspace record and returns the updated record.
func (s *ProjectStore) ArchiveWorkspace(workspaceID, archivedAt string) (*WorkspaceRecord, error) {
	return s.ArchiveWorkspaceForRequest(workspaceID, archivedAt, "", "", "")
}

// ArchiveWorkspaceForRequest writes the Undo identity and archive stamp atomically.
func (s *ProjectStore) ArchiveWorkspaceForRequest(workspaceID, archivedAt, requestID, worktreeRoot, mainRepoRoot string) (*WorkspaceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].WorkspaceID == workspaceID {
			list[i].ArchivedAt = &archivedAt
			list[i].ArchiveRequestID = requestID
			if worktreeRoot != "" && mainRepoRoot != "" {
				list[i].WorktreeRoot = &worktreeRoot
				list[i].MainRepoRoot = &mainRepoRoot
				list[i].Kind = "worktree"
				list[i].IsBySpaceOwnedWorktree = true
			}
			list[i].UpdatedAt = archivedAt
			if err := writeJSONArray(s.workspacesPath(), list); err != nil {
				return nil, err
			}
			cp := list[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// ResolveWorkspaceIDForPath maps a bare filesystem path to one workspace.
//
// Ported from resolve-workspace-id-for-path.ts. Callers pass a path with no id (archive-by-path,
// auto-archive-after-merge, the MCP archive tool), and the rule is: an exact directory match
// wins, otherwise the **deepest** enclosing workspace, and never the user's home directory
// (which would swallow every path).
func (s *ProjectStore) ResolveWorkspaceIDForPath(cwd string) string {
	list, err := s.ListWorkspaces()
	if err != nil || strings.TrimSpace(cwd) == "" {
		return ""
	}
	resolved := filepath.Clean(cwd)

	// Exact match goes through path equivalence, not string equality: the same directory can
	// arrive as /tmp/x or /private/tmp/x (macOS symlink), with a trailing separator, or with
	// different case. A string comparison reports the path as unowned, and the caller creates a
	// second workspace for a directory it already has one for.
	for _, ws := range list {
		if pathutil.AreEquivalent(ws.Cwd, resolved) {
			return ws.WorkspaceID
		}
	}

	homeDir, _ := os.UserHomeDir()
	bestLen := 0
	bestID := ""
	for _, ws := range list {
		if ws.ArchivedAt != nil {
			continue
		}
		wsCwd := filepath.Clean(ws.Cwd)
		if homeDir != "" && wsCwd == filepath.Clean(homeDir) {
			continue
		}
		prefix := wsCwd
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if !strings.HasPrefix(resolved, prefix) {
			continue
		}
		if len(wsCwd) > bestLen {
			bestLen = len(wsCwd)
			bestID = ws.WorkspaceID
		}
	}
	return bestID
}

// DeriveWorkspaceDisplayName names a workspace strictly from runtime state:
// Git branch -> detached-HEAD short commit SHA -> directory basename.
func DeriveWorkspaceDisplayName(cwd string) string {
	if branch, err := gitCurrentBranch(cwd); err == nil {
		if trimmed := strings.TrimSpace(branch); trimmed != "" && !strings.EqualFold(trimmed, "HEAD") {
			return trimmed
		}
	}
	if sha := gitShortHeadSHA(cwd); sha != "" {
		return sha
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(cwd), "\\", "/")
	segments := make([]string, 0, 4)
	for _, seg := range strings.Split(cleaned, "/") {
		if seg != "" {
			segments = append(segments, seg)
		}
	}
	if len(segments) == 0 {
		return cwd
	}
	return segments[len(segments)-1]
}

// gitCurrentBranch reports the checked-out branch, or "" when detached.
//
// Separate from gitRepoRoot because a failure to read the branch must not make the repository
// look like a non-repository.
func gitCurrentBranch(repoPath string) (string, error) {
	out, err := proc.Command("git", "-C", repoPath, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// gitShortHeadSHA reports the abbreviated commit SHA for a detached git HEAD.
func gitShortHeadSHA(repoPath string) string {
	out, err := proc.Command("git", "-C", repoPath, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
