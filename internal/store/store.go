package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/proc"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

// ProjectRecord mirrors PersistedProjectRecord in packages/server/src/server/workspace-registry.ts.
type ProjectRecord struct {
	ProjectID          string  `json:"projectId"`
	RootPath           string  `json:"rootPath"`
	Kind               string  `json:"kind"` // "git" | "non_git"
	DisplayName        string  `json:"displayName"`
	ProjectKey         *string `json:"projectKey"`
	CustomName         *string `json:"customName"`
	CustomIconRevision *string `json:"customIconRevision"`
	CreatedAt          string  `json:"createdAt"`
	UpdatedAt          string  `json:"updatedAt"`
	ArchivedAt         *string `json:"archivedAt"`
}

// WorkspaceRecord mirrors PersistedWorkspaceRecord in packages/server/src/server/workspace-registry.ts.
// PreapprovedTool names one MCP tool the user pre-approved.
type PreapprovedTool struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
}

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

// AgentRuntimeInfo mirrors runtimeInfo in StoredAgentRecord.
type AgentRuntimeInfo struct {
	Provider         string         `json:"provider"`
	SessionID        *string        `json:"sessionId"`
	Model            *string        `json:"model,omitempty"`
	ThinkingOptionID *string        `json:"thinkingOptionId,omitempty"`
	ModeID           *string        `json:"modeId,omitempty"`
	Extra            map[string]any `json:"extra,omitempty"`
}

// AgentPersistenceHandle mirrors persistence in StoredAgentRecord.
type AgentPersistenceHandle struct {
	Provider     string         `json:"provider"`
	SessionID    string         `json:"sessionId"`
	NativeHandle any            `json:"nativeHandle,omitempty"`
	Metadata     map[string]any `json:"metadata,omitempty"`
}

// AgentConfig mirrors SerializableAgentConfig in StoredAgentRecord.
type AgentConfig struct {
	ModeID           *string                        `json:"modeId,omitempty"`
	Model            *string                        `json:"model,omitempty"`
	ThinkingOptionID *string                        `json:"thinkingOptionId,omitempty"`
	FeatureValues    map[string]any                 `json:"featureValues,omitempty"`
	ProviderOptions  map[string]any                 `json:"providerOptions,omitempty"`
	SystemPrompt     *string                        `json:"systemPrompt,omitempty"`
	MCPServers       map[string]sdk.MCPServerConfig `json:"mcpServers,omitempty"`
	// Env is the per-agent environment the wire has always carried. It rides on top of the daemon's
	// own, with the BySpace identity variables applied last so an agent cannot rename itself.
	Env map[string]string `json:"env,omitempty"`
}

const ParentAgentIDLabel = "byspace.parent-agent-id"
const OpenAgentTabLabelPrefix = "byspace.open-agent-tab."

func (r *AgentRecord) Detach() {
	r.ParentAgentID = nil
	r.ChiefReviewKey = nil
	r.ChiefAdoptionID = ""
	delete(r.Labels, agentlabels.ChiefFollowAgentIDLabel)
	for label := range r.Labels {
		if label == ParentAgentIDLabel || strings.HasPrefix(label, OpenAgentTabLabelPrefix) {
			delete(r.Labels, label)
		}
	}
}

// AgentRecord mirrors StoredAgentRecord in packages/server/src/server/agent/agent-storage.ts.
type AgentRecord struct {
	ID                 string                  `json:"id"`
	Provider           string                  `json:"provider"`
	Cwd                string                  `json:"cwd"`
	WorkspaceID        string                  `json:"workspaceId,omitempty"`
	ParentAgentID      *string                 `json:"parentAgentId,omitempty"`
	ChiefReviewKey     *string                 `json:"chiefReviewKey,omitempty"` // empty means Web only
	ChiefAdoptionID    string                  `json:"chiefAdoptionId,omitempty"`
	CreatedAt          string                  `json:"createdAt"`
	UpdatedAt          string                  `json:"updatedAt"`
	LastActivityAt     string                  `json:"lastActivityAt,omitempty"`
	LastUserMessageAt  *string                 `json:"lastUserMessageAt,omitempty"`
	Title              *string                 `json:"title"`
	ManualTitleSet     bool                    `json:"manualTitleSet,omitempty"`
	AutoTitleApplied   bool                    `json:"autoTitleApplied,omitempty"`
	Labels             map[string]string       `json:"labels"`
	LastStatus         string                  `json:"lastStatus"`
	LastModeID         *string                 `json:"lastModeId,omitempty"`
	Config             *AgentConfig            `json:"config,omitempty"`
	CapabilitySnapshot *sdk.CapabilitySnapshot `json:"capabilitySnapshot,omitempty"`
	RuntimeInfo        *AgentRuntimeInfo       `json:"runtimeInfo,omitempty"`
	Usage              any                     `json:"lastUsage,omitempty"`
	Persistence        *AgentPersistenceHandle `json:"persistence,omitempty"`
	ProviderHistory    *ProviderHistory        `json:"providerHistory,omitempty"`
	LastError          *string                 `json:"lastError,omitempty"`
	RequiresAttention  bool                    `json:"requiresAttention,omitempty"`
	AttentionReason    *string                 `json:"attentionReason,omitempty"`
	AttentionTimestamp *string                 `json:"attentionTimestamp,omitempty"`
	Internal           bool                    `json:"internal,omitempty"`
	ArchivedAt         *string                 `json:"archivedAt,omitempty"`
	Background         bool                    `json:"background,omitempty"`
}

// Store manages the file-backed JSON stores under $BYSPACE_HOME.
type Store struct {
	// serverID prefixes path-derived project keys so two hosts' local projects never collide.
	serverID      string
	mu            sync.RWMutex
	homeDir       string
	inboxRevision uint64
	// A delayed provider write can carry the parent it read before Detach.
	// Only snapshots held by this daemon can predate that durable update.
	detached             map[string]chiefAdoption
	writeLabelFile       func(string, []byte, os.FileMode) error
	pendingLabelRollback *labelRollback
}

type chiefAdoption struct {
	id         string
	adoptionID string
	reviewKey  *string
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

// New creates a Store rooted at homeDir.
func New(homeDir string) *Store {
	return &Store{homeDir: homeDir, writeLabelFile: home.WriteAtomic}
}

// EnsureHomeWorkspace ensures the daemon-owned Chief home workspace ($BYSPACE_HOME/chief)
// exists with the reserved "byspace.home-workspace" label and "BySpace-WorkSpace" project name.
func (s *Store) EnsureHomeWorkspace(serverID string) error {
	return s.EnsureHomeWorkspaceAt(serverID, filepath.Join(s.homeDir, HomeWorkspaceDirName))
}

// EnsureHomeWorkspaceAt applies the optional Chief workspace setting while preserving the
// reserved Home identity. Existing agent records keep their workspace ID when the path changes.
func (s *Store) EnsureHomeWorkspaceAt(serverID, homeCwd string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if strings.TrimSpace(homeCwd) == "" {
		homeCwd = filepath.Join(s.homeDir, HomeWorkspaceDirName)
	}
	homeCwd = filepath.Clean(homeCwd)
	if err := os.MkdirAll(homeCwd, 0o700); err != nil {
		return err
	}

	projects, _ := readJSONArray[ProjectRecord](s.projectsPath())
	workspaces, _ := readJSONArray[WorkspaceRecord](s.workspacesPath())
	now := time.Now().UTC().Format(time.RFC3339Nano)
	customName := HomeProjectName
	prjKey := "host:" + serverID + ":" + homeCwd
	homeIndex := -1

	// Presentation is re-asserted on every boot, not only at creation: the names and the label
	// are the daemon's, and a release may change them. A record whose label was lost (hand
	// edit, older build, a bad merge) otherwise stops being recognised as Home, so Chief is no
	// longer pinned and gains a `+` button like an ordinary project.
	for i := range workspaces {
		hasLabel := false
		for _, lbl := range workspaces[i].Labels {
			if lbl == HomeWorkspaceLabel {
				hasLabel = true
				break
			}
		}
		if !hasLabel {
			continue
		}
		changed := false
		if workspaces[i].Labels == nil || len(workspaces[i].Labels) == 0 {
			workspaces[i].Labels = []string{HomeWorkspaceLabel}
			changed = true
		}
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
			_ = writeJSONArray(s.workspacesPath(), workspaces)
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
				_ = writeJSONArray(s.projectsPath(), projects)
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
				_ = writeJSONArray(s.projectsPath(), projects)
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
		_ = writeJSONArray(s.projectsPath(), projects)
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

func (s *Store) moveHomeAgentsLocked(workspaceID, homeCwd, now string) error {
	agents, err := s.listAgentsLocked()
	if err != nil {
		return err
	}
	for _, record := range agents {
		if record.WorkspaceID != workspaceID || filepath.Clean(record.Cwd) == filepath.Clean(homeCwd) {
			continue
		}
		oldPath := filepath.Join(s.agentsBaseDir(), ProjectDirNameFromCwd(record.Cwd), record.ID+".json")
		record.Cwd = homeCwd
		record.UpdatedAt = now
		if err := s.upsertAgentLocked(record); err != nil {
			return err
		}
		newPath := filepath.Join(s.agentsBaseDir(), ProjectDirNameFromCwd(record.Cwd), record.ID+".json")
		if oldPath != newPath {
			if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

func (s *Store) projectsPath() string {
	return filepath.Join(s.homeDir, home.ProjectsFile)
}

func (s *Store) workspacesPath() string {
	return filepath.Join(s.homeDir, home.WorkspacesFile)
}

func (s *Store) agentsBaseDir() string {
	return filepath.Join(s.homeDir, "agents")
}

// NewProjectID generates an opaque "prj_<16 hex>" identifier.
func NewProjectID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "prj_" + hex.EncodeToString(b[:])
}

// NewWorkspaceID generates an opaque "wks_<16 hex>" identifier.
func NewWorkspaceID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "wks_" + hex.EncodeToString(b[:])
}

// ListProjects reads all persisted projects from $BYSPACE_HOME/projects/projects.json.
func (s *Store) ListProjects() ([]ProjectRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readJSONArray[ProjectRecord](s.projectsPath())
}

// UpsertProject inserts or replaces a project record and persists atomically.
func (s *Store) UpsertProject(record ProjectRecord) error {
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

// ListWorkspaces reads all persisted workspaces from $BYSPACE_HOME/projects/workspaces.json.
func (s *Store) ListWorkspaces() ([]WorkspaceRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return readJSONArray[WorkspaceRecord](s.workspacesPath())
}

// UpsertWorkspace inserts or replaces a workspace record and persists atomically.
func (s *Store) UpsertWorkspace(record WorkspaceRecord) error {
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
func (s *Store) UpdateWorkspace(workspaceID string, mutate func(*WorkspaceRecord) error) (*WorkspaceRecord, error) {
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
func (s *Store) EnsureWorkspaceForCwd(cwd string) (ProjectRecord, WorkspaceRecord, error) {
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
			if err := s.UpsertProject(unarchivedProject); err == nil {
				*owningProject = unarchivedProject
			}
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
func (s *Store) FindActiveWorkspaceConflict(cwd, projectID, projectKind, branch, repoRootFallback, excludeWorkspaceID string) (*WorkspaceConflictError, error) {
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
func (s *Store) ListOccupiedBranchesForRepo(cwd, mainRepoRoot string) []string {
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

// resolveProjectForDirectory resolves the project a caller named, or derives one for the directory,
// without touching persisted state. archived reports that the named project is currently archived, so
// the caller can reopen it only once it has decided to go ahead.
//
// A named archived project is not an error: project.list hides archived projects, but a projectId
// still reaches workspace.create from routes and workspace descriptors the client cached earlier, and
// a bare "archived project" refusal leaves the user with a directory they can see and no way to open
// a workspace in it. EnsureWorkspaceForCwd already reopens the owning project when an archived
// workspace is reopened, for the same reason.
func (s *Store) resolveProjectForDirectory(absCwd, projectID string) (ProjectRecord, bool, error) {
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
func (s *Store) reopenProject(project ProjectRecord) (ProjectRecord, error) {
	project.ArchivedAt = nil
	project.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.UpsertProject(project); err != nil {
		return ProjectRecord{}, err
	}
	return project, nil
}

func (s *Store) resolveActiveProjectForDirectory(absCwd, projectID string) (ProjectRecord, error) {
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
func (s *Store) EnsureProjectForWorktree(projectRoot, projectID string) (ProjectRecord, error) {
	absRoot, err := filepath.Abs(projectRoot)
	if err != nil {
		absRoot = projectRoot
	}
	return s.resolveActiveProjectForDirectory(absRoot, strings.TrimSpace(projectID))
}

// CreateWorkspaceForDirectory creates a new workspace for an existing directory, enforcing the
// one-active-workspace-per-branch-and-directory invariant (ADR-0001).
func (s *Store) CreateWorkspaceForDirectory(cwd, projectID string) (ProjectRecord, WorkspaceRecord, error) {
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

// FindOrCreateProjectForDirectory returns the project that owns cwd, creating only the project.
//
// This is the split Node makes: `findOrCreateProjectForDirectory` adds a project, and a
// workspace appears only when the user opens or creates one. Keeping the two together makes
// "add project" silently produce an empty workspace, which the sidebar then shows as a
// project with content the user never asked for.
func (s *Store) FindOrCreateProjectForDirectory(cwd string) (ProjectRecord, error) {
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

// ListAgents scans $BYSPACE_HOME/agents/**/*.json and returns all stored agent records.
func (s *Store) ListAgents() ([]AgentRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listAgentsLocked()
}

func (s *Store) listAgentsLocked() ([]AgentRecord, error) {
	return s.scanAgentsLocked(agentScan{})
}

// A listing can skip broken records. Targeted writes must surface a read failure
// at their own record. A cascade also needs to know it found every child.
type agentScan struct {
	targetFile string
	strict     bool
}

func (s *Store) scanAgentsLocked(scan agentScan) ([]AgentRecord, error) {
	base := s.agentsBaseDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return []AgentRecord{}, nil
		}
		return nil, err
	}

	var files []string
	for _, entry := range entries {
		full := filepath.Join(base, entry.Name())
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			files = append(files, full)
			continue
		}
		if entry.IsDir() {
			subEntries, err := os.ReadDir(full)
			if err != nil {
				if scan.strict {
					return nil, err
				}
				continue
			}
			for _, sub := range subEntries {
				if sub.Name() == scan.targetFile || (!sub.IsDir() && strings.HasSuffix(sub.Name(), ".json")) {
					files = append(files, filepath.Join(full, sub.Name()))
				}
			}
		}
	}

	out := make([]AgentRecord, 0, len(files))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			if scan.strict || filepath.Base(f) == scan.targetFile {
				return nil, err
			}
			continue
		}
		var rec AgentRecord
		if err := json.Unmarshal(raw, &rec); err != nil || rec.ID == "" {
			if scan.strict || filepath.Base(f) == scan.targetFile {
				if err == nil {
					return nil, fmt.Errorf("decode agent record %s: missing agent ID", f)
				}
				return nil, fmt.Errorf("decode agent record %s: %w", f, err)
			}
			continue
		}
		if rec.Labels == nil {
			rec.Labels = map[string]string{}
		}
		// Records written before explicit selection used Pi. Normalize only on disk read.
		if strings.TrimSpace(rec.Provider) == "" {
			rec.Provider = "pi"
		}
		if rec.LastStatus == "" {
			rec.LastStatus = "closed"
		}
		out = append(out, rec)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt > out[j].UpdatedAt
	})
	return out, nil
}

// GetAgent returns a single persisted agent record by ID, or nil if not found.
func (s *Store) GetAgent(agentID string) (*AgentRecord, error) {
	list, err := s.ListAgents()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == agentID {
			return &list[i], nil
		}
	}
	return nil, nil
}

// UpsertAgent writes an agent record to $BYSPACE_HOME/agents/{project-dir}/{agentId}.json atomically.
func (s *Store) UpsertAgent(record AgentRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if adoption, detached := s.detached[record.ID]; detached {
		record = record.Clone()
		record.Detach()
		if adoption.id != "" {
			record.ChiefReviewKey = adoption.reviewKey
			record.ChiefAdoptionID = adoption.adoptionID
			if record.Labels == nil {
				record.Labels = make(map[string]string)
			}
			record.Labels[agentlabels.ChiefFollowAgentIDLabel] = adoption.id
		}
	}
	return s.upsertAgentLocked(record)
}

func (s *Store) upsertAgentLocked(record AgentRecord) error {
	if record.Labels == nil {
		record.Labels = map[string]string{}
	}
	if record.LastStatus == "" {
		record.LastStatus = "closed"
	}
	dirName := ProjectDirNameFromCwd(record.Cwd)
	target := filepath.Join(s.agentsBaseDir(), dirName, record.ID+".json")
	b, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return home.WriteAtomic(target, append(b, '\n'), 0o600)
}

// UpdateAgent atomically reads, mutates, and persists one agent record under the store mutex.
// When mutate returns false, nothing is written and updated is false.
// Callers must not invoke other Store methods inside mutate because s.mu is held.
func (s *Store) UpdateAgent(agentID string, mutate func(rec *AgentRecord) bool) (*AgentRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.scanAgentsLocked(agentScan{targetFile: agentID + ".json"})
	if err != nil {
		return nil, false, err
	}
	for i := range list {
		if list[i].ID == agentID {
			rec := list[i]
			previousAdoption := rec.ChiefAdoptionID
			wasFollowed := rec.ParentAgentID != nil || rec.Labels[ParentAgentIDLabel] != "" || rec.Labels[agentlabels.ChiefFollowAgentIDLabel] != ""
			if !mutate(&rec) {
				return &rec, false, nil
			}
			if err := s.upsertAgentLocked(rec); err != nil {
				return nil, false, err
			}
			chiefID := rec.Labels[agentlabels.ChiefFollowAgentIDLabel]
			_, detached := s.detached[rec.ID]
			justDetached := wasFollowed && rec.ParentAgentID == nil && rec.Labels[ParentAgentIDLabel] == "" && chiefID == ""
			if detached || justDetached {
				if s.detached == nil {
					s.detached = make(map[string]chiefAdoption)
				}
				s.detached[rec.ID] = chiefAdoption{id: chiefID, reviewKey: cloneStringPtr(rec.ChiefReviewKey), adoptionID: rec.ChiefAdoptionID}
			}
			// A claim or result validated against the previous association must recheck before commit.
			if previousAdoption != rec.ChiefAdoptionID || justDetached {
				s.inboxRevision++
			}
			return &rec, true, nil
		}
	}
	return nil, false, nil
}

// ClearWorkspaceBranchAutoNameEligibility clears branch auto-naming eligibility atomically for one workspace.
func (s *Store) ClearWorkspaceBranchAutoNameEligibility(workspaceID string) error {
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
func (s *Store) ClearWorkspaceBranchAutoNameEligibilityAtCwd(cwd string) error {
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

// DeleteAgent removes an agent record from $BYSPACE_HOME/agents/**/*.json.
func (s *Store) DeleteAgent(agentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.inputsPath(agentID)); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(s.deliveryDir(agentID)); err != nil {
		return err
	}
	if err := os.Remove(s.deliveryPath(agentID)); err != nil && !os.IsNotExist(err) {
		return err
	}

	base := s.agentsBaseDir()
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			// Windows can report a regular file at agents/ as missing when it is read as a directory.
			if _, statErr := os.Stat(base); os.IsNotExist(statErr) {
				return nil
			}
		}
		return err
	}
	targetName := agentID + ".json"
	for _, entry := range entries {
		full := filepath.Join(base, entry.Name())
		if !entry.IsDir() && entry.Name() == targetName {
			_ = os.Remove(full)
			continue
		}
		if entry.IsDir() {
			_ = os.Remove(filepath.Join(full, targetName))
		}
	}
	return nil
}

// ArchiveWorkspace sets ArchivedAt on a workspace record and returns the updated record.
func (s *Store) ArchiveWorkspace(workspaceID, archivedAt string) (*WorkspaceRecord, error) {
	return s.ArchiveWorkspaceForRequest(workspaceID, archivedAt, "", "", "")
}

// ArchiveWorkspaceForRequest writes the Undo identity and archive stamp atomically.
func (s *Store) ArchiveWorkspaceForRequest(workspaceID, archivedAt, requestID, worktreeRoot, mainRepoRoot string) (*WorkspaceRecord, error) {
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

// ProjectDirNameFromCwd mirrors projectDirNameFromCwd in packages/server/src/server/agent/agent-storage.ts.
func ProjectDirNameFromCwd(cwd string) string {
	trimmed := strings.TrimRight(cwd, `/\`)
	if trimmed == "" {
		return "root"
	}
	var parts []string
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == '/' || r == '\\' || r == ':'
	}) {
		if seg != "" {
			parts = append(parts, seg)
		}
	}
	if len(parts) == 0 {
		return "root"
	}
	return strings.Join(parts, "-")
}

func readJSONArray[T any](filePath string) ([]T, error) {
	raw, err := os.ReadFile(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return []T{}, nil
		}
		return nil, err
	}
	var list []T
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	if list == nil {
		list = []T{}
	}
	return list, nil
}

func writeJSONArray[T any](filePath string, records []T) error {
	if records == nil {
		records = []T{}
	}
	b, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return home.WriteAtomic(filePath, append(b, '\n'), 0o600)
}

// LabelDefinition represents a persisted workspace label in $BYSPACE_HOME/projects/labels.json.
type LabelDefinition struct {
	Name  string `json:"name"`
	Color string `json:"color"`
}

// ListLabels returns all persisted workspace label definitions.
func (s *Store) ListLabels() ([]LabelDefinition, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	catalog, err := s.loadLabelCatalogLocked()
	return catalog.Labels, err
}

// LabelError is a label request the daemon refuses: Code is what the client shows a message for
// (`rpc_error.code`), the same codes as Node's WorkspaceLabelError.
type LabelError struct {
	Code    string
	Message string
}

func (e *LabelError) Error() string { return e.Message }

// NormalizeLabelName collapses whitespace runs and trims, as the protocol's
// normalizeWorkspaceLabelName.
func NormalizeLabelName(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

// LabelKey is a label's identity: names that differ only in case or spacing are the same label
// (the protocol's workspaceLabelKey). Matching by exact name let "Urgent" and "urgent" become two
// labels, and a rename or delete miss the assignments spelled the other way.
func LabelKey(name string) string {
	return strings.ToLower(NormalizeLabelName(name))
}

// Mirrors WORKSPACE_LABEL_COLORS in web/src/protocol/workspace-labels.ts.
func validLabelColor(color string) bool {
	switch color {
	case "violet", "sky", "emerald", "orange", "pink", "indigo", "teal", "red", "amber", "blue":
		return true
	}
	return false
}

func requireLabelName(raw string) (string, error) {
	name := NormalizeLabelName(raw)
	if name == "" {
		return "", &LabelError{Code: "label_name_empty", Message: "Label name cannot be empty"}
	}
	return name, nil
}

// LabelAssignmentResult is what one assignment changed. Workspace is the rewritten record, nil
// when the workspace already had that assignment.
type LabelAssignmentResult struct {
	Revision        LabelRevision
	Label           LabelDefinition
	WorkspaceLabels []string
	CatalogChanged  bool
	Workspace       *WorkspaceRecord
}

// SetWorkspaceLabelAssignment assigns or removes a label on one workspace. Assigning a label the
// catalog does not have creates it (the picker's "create" page commits this way); an existing
// label keeps its catalog name and colour. Ported from Node's WorkspaceLabelService.setAssignment.
func (s *Store) SetWorkspaceLabelAssignment(workspaceID string, lbl LabelDefinition, assigned bool) (LabelAssignmentResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name, err := requireLabelName(lbl.Name)
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	// A pending rollback must finish before we read any assignments.
	catalog, err := s.loadLabelCatalogLocked()
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	workspaces, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	index := -1
	for i := range workspaces {
		if workspaces[i].WorkspaceID == workspaceID {
			index = i
			break
		}
	}
	if index == -1 || (workspaces[index].ArchivedAt != nil && *workspaces[index].ArchivedAt != "") {
		return LabelAssignmentResult{}, &LabelError{Code: "workspace_not_found", Message: "Workspace not found"}
	}

	key := LabelKey(name)
	definition := LabelDefinition{Name: name, Color: lbl.Color}
	existing := false
	for _, label := range catalog.Labels {
		if LabelKey(label.Name) == key {
			definition = label
			existing = true
			break
		}
	}
	next, workspaceChanged := updateAssignmentLabels(workspaces[index].Labels, key, definition.Name, assigned)
	result := LabelAssignmentResult{Label: definition, WorkspaceLabels: next}
	if result.WorkspaceLabels == nil {
		result.WorkspaceLabels = []string{}
	}
	var changedCatalog *LabelCatalog
	if !existing && assigned {
		if !validLabelColor(definition.Color) {
			return LabelAssignmentResult{}, &LabelError{Code: "invalid_request", Message: "Invalid label color"}
		}
		catalog.Labels = append(catalog.Labels, definition)
		changedCatalog = &catalog
		result.CatalogChanged = true
	}
	if workspaceChanged {
		if len(next) == 0 {
			next = nil
		}
		workspaces[index].Labels = next
		workspaces[index].UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		result.Workspace = &workspaces[index]
	} else {
		workspaces = nil
	}
	result.Revision, err = s.commitLabelsLocked(changedCatalog, workspaces)
	if err != nil {
		return LabelAssignmentResult{}, err
	}
	return result, nil
}

// updateAssignmentLabels adds or removes the label with `key`; changed is false when the
// workspace already had (or already lacked) it.
func updateAssignmentLabels(current []string, key, displayName string, assigned bool) ([]string, bool) {
	assignedIndex := -1
	for i, label := range current {
		if LabelKey(label) == key {
			assignedIndex = i
			break
		}
	}
	if assigned {
		if assignedIndex != -1 {
			return current, false
		}
		return append(append([]string{}, current...), displayName), true
	}
	if assignedIndex == -1 {
		return current, false
	}
	next := make([]string, 0, len(current)-1)
	next = append(next, current[:assignedIndex]...)
	return append(next, current[assignedIndex+1:]...), true
}

// rewriteLabelAssignments renames (to != "") or removes (to == "") the label with fromKey on every
// workspace that carries it, and returns the rewritten records.
func rewriteLabelAssignments(workspaces []WorkspaceRecord, fromKey, to string) []WorkspaceRecord {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var changed []WorkspaceRecord
	for i := range workspaces {
		labels := workspaces[i].Labels
		has := false
		for _, label := range labels {
			if LabelKey(label) == fromKey {
				has = true
				break
			}
		}
		if !has {
			continue
		}
		next := make([]string, 0, len(labels))
		for _, label := range labels {
			if LabelKey(label) != fromKey {
				next = append(next, label)
			} else if to != "" {
				next = append(next, to)
			}
		}
		if len(next) == 0 {
			next = nil
		}
		workspaces[i].Labels = next
		workspaces[i].UpdatedAt = now
		changed = append(changed, workspaces[i])
	}
	return changed
}

// LabelUpdateResult is what an edit changed. PreviousName is set when the name changed; Workspaces
// are the records whose assignments the rename rewrote.
type LabelUpdateResult struct {
	Revision     LabelRevision
	Label        LabelDefinition
	PreviousName string
	Changed      bool
	Workspaces   []WorkspaceRecord
}

// UpdateLabel renames and/or recolours a label; a nil field is left alone. Renaming onto another
// label's name is refused rather than merged (a case-only edit of the same label passes), and a
// recolour does not touch any workspace. Ported from Node's WorkspaceLabelService.update.
func (s *Store) UpdateLabel(name string, newName, color *string) (LabelUpdateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	fromName, err := requireLabelName(name)
	if err != nil {
		return LabelUpdateResult{}, err
	}
	fromKey := LabelKey(fromName)
	var target *string
	if newName != nil {
		normalized, err := requireLabelName(*newName)
		if err != nil {
			return LabelUpdateResult{}, err
		}
		target = &normalized
	}

	catalog, err := s.loadLabelCatalogLocked()
	if err != nil {
		return LabelUpdateResult{}, err
	}
	index := -1
	for i := range catalog.Labels {
		if LabelKey(catalog.Labels[i].Name) == fromKey {
			index = i
			break
		}
	}
	if index == -1 {
		return LabelUpdateResult{}, &LabelError{Code: "label_not_found", Message: "Label not found"}
	}
	existing := catalog.Labels[index]
	if target != nil && LabelKey(*target) != fromKey {
		toKey := LabelKey(*target)
		for _, label := range catalog.Labels {
			if LabelKey(label.Name) == toKey {
				return LabelUpdateResult{}, &LabelError{Code: "label_name_taken", Message: "A label with that name already exists"}
			}
		}
	}
	nameChanged := target != nil && *target != existing.Name
	if color != nil && !validLabelColor(*color) {
		return LabelUpdateResult{}, &LabelError{Code: "invalid_request", Message: "Invalid label color"}
	}
	colorChanged := color != nil && *color != existing.Color
	if !nameChanged && !colorChanged {
		return LabelUpdateResult{Label: existing}, nil
	}
	label := existing
	if nameChanged {
		label.Name = *target
	}
	if color != nil {
		label.Color = *color
	}

	result := LabelUpdateResult{Label: label, Changed: true}
	// Workspaces store names, so only a rename rewrites assignments; a recolour is catalog-only.
	var workspaces []WorkspaceRecord
	if nameChanged {
		result.PreviousName = existing.Name
		workspaces, err = readJSONArray[WorkspaceRecord](s.workspacesPath())
		if err != nil {
			return LabelUpdateResult{}, err
		}
		result.Workspaces = rewriteLabelAssignments(workspaces, fromKey, label.Name)
		if len(result.Workspaces) == 0 {
			workspaces = nil
		}
	}
	catalog.Labels[index] = label
	result.Revision, err = s.commitLabelsLocked(&catalog, workspaces)
	if err != nil {
		return LabelUpdateResult{}, err
	}
	return result, nil
}

// InspectLabelUsage counts the workspaces that carry the label, for the delete confirmation.
func (s *Store) InspectLabelUsage(name string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normalized, err := requireLabelName(name)
	if err != nil {
		return 0, err
	}
	if _, err := s.loadLabelCatalogLocked(); err != nil {
		return 0, err
	}
	key := LabelKey(normalized)
	workspaces, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return 0, err
	}
	count := 0
	for _, w := range workspaces {
		for _, label := range w.Labels {
			if LabelKey(label) == key {
				count++
				break
			}
		}
	}
	return count, nil
}

// LabelDeleteResult is what a delete changed: DeletedName is the catalog's name for the label ("" when
// there was none to delete), Workspaces the records it was removed from.
type LabelDeleteResult struct {
	Revision    LabelRevision
	DeletedName string
	Workspaces  []WorkspaceRecord
}

// DeleteLabel removes a label from the catalog and from every workspace that carries it. A label the
// catalog does not have deletes nothing. Ported from Node's WorkspaceLabelService.delete.
func (s *Store) DeleteLabel(name string) (LabelDeleteResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	normalized, err := requireLabelName(name)
	if err != nil {
		return LabelDeleteResult{}, err
	}
	key := LabelKey(normalized)
	catalog, err := s.loadLabelCatalogLocked()
	if err != nil {
		return LabelDeleteResult{}, err
	}
	index := -1
	for i := range catalog.Labels {
		if LabelKey(catalog.Labels[i].Name) == key {
			index = i
			break
		}
	}
	if index == -1 {
		return LabelDeleteResult{}, nil
	}
	result := LabelDeleteResult{DeletedName: catalog.Labels[index].Name}
	workspaces, err := readJSONArray[WorkspaceRecord](s.workspacesPath())
	if err != nil {
		return LabelDeleteResult{}, err
	}
	result.Workspaces = rewriteLabelAssignments(workspaces, key, "")
	if len(result.Workspaces) == 0 {
		workspaces = nil
	}
	catalog.Labels = append(catalog.Labels[:index:index], catalog.Labels[index+1:]...)
	result.Revision, err = s.commitLabelsLocked(&catalog, workspaces)
	if err != nil {
		return LabelDeleteResult{}, err
	}
	return result, nil
}

// daemonPasswordHashKey is the config field that holds the bcrypt hash.
//
// The field is named `password` and not `passwordHash`: the node daemon has written it under
// that name since daemon auth existed, so a config carried across the upgrade has to keep
// working. Renaming it here would silently turn the password off on every existing home.
const daemonPasswordHashKey = "password"

// LoadDaemonConfig returns the flattened daemon config.
//
// On disk the file is `{"version": 1, "daemon": { ... }}` (PersistedConfigSchema in
// archive/packages/server/src/server/persisted-config.ts). Node always reads
// `persisted.daemon.<key>`; reading the root instead silently drops every user setting
// (appendSystemPrompt, cors, terminalAgentHooks, ...). This merges `daemon` over the
// defaults and keeps unknown keys so a round-trip through SaveDaemonConfig does not
// erase sections the Go side does not model yet.
func (s *Store) LoadDaemonConfig() map[string]any {
	cfg := s.loadDaemonConfigRaw()
	// `passwordSet` is derived, not stored: the hash is the truth, and a stored boolean could
	// drift from it (a hand-edited config, a failed write) leaving the settings page claiming a
	// password exists when it does not — or worse, the reverse.
	//
	// The hash itself never leaves this function: the wire carries a derived view ("authorised or
	// not"), and a bcrypt hash on the socket is as good as the password to anyone who can read
	// it. The node daemon makes the same split — auth.password on disk, auth.passwordSet on the wire.
	cfg["auth"] = daemonAuthView(cfg["auth"])
	return cfg
}

// PersistedListenAddr returns the saved `daemon.listen`, or "" when the home carries none.
//
// This is the only network setting that is stored. The wire's `network` block is derived from it:
// `allowLanAccess` says whether the address is reachable beyond loopback and `tcpPort` says which
// port it binds, so neither is written back.
func (s *Store) PersistedListenAddr() string {
	value, _ := s.loadDaemonConfigRaw()["listen"].(string)
	return strings.TrimSpace(value)
}

// stripBOM removes a UTF-8 byte-order mark.
//
// Windows editors (PowerShell's `Set-Content -Encoding UTF8`, Notepad, Visual Studio) write one by
// default, and `json.Unmarshal` refuses it. Every read of a JSON file in the home goes through this:
// without it the parse failed, the caller fell back to defaults, and the user's settings silently
// disappeared — worse on the write path, where an unparseable existing file was treated as empty and
// overwritten.
func stripBOM(b []byte) []byte {
	return bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
}

// loadDaemonConfigRaw returns the persisted config with the password hash still in place.
//
// Only the auth path may use it: everything that leaves the process goes through LoadDaemonConfig.
func (s *Store) loadDaemonConfigRaw() map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	disk, err := readDaemonConfigDisk(s.homeDir)
	if err != nil {
		return daemonConfigDefaults()
	}
	return daemonConfigFromDisk(disk)
}

// readDaemonConfigDisk distinguishes an absent config from a damaged one. Read-only callers can
// keep their historical defaults fallback, but a write must never replace malformed JSON with them.
func readDaemonConfigDisk(homeDir string) (map[string]any, error) {
	b, err := os.ReadFile(filepath.Join(homeDir, home.ConfigFilename))
	if os.IsNotExist(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var disk map[string]any
	if err := json.Unmarshal(stripBOM(b), &disk); err != nil {
		return nil, fmt.Errorf("parse config.json: %w", err)
	}
	if disk == nil {
		disk = map[string]any{}
	}
	return disk, nil
}

func daemonConfigFromDisk(disk map[string]any) map[string]any {
	cfg := daemonConfigDefaults()
	// `daemon` is where every real setting lives. A root-level key is honoured only when
	// `daemon` does not carry the same one, which keeps hand-written configs working.
	for k, v := range disk {
		if k == "version" || k == "daemon" {
			continue
		}
		cfg[k] = v
	}
	if daemon, ok := disk["daemon"].(map[string]any); ok {
		for k, v := range daemon {
			cfg[k] = v
		}
	}
	liftAgentSettings(cfg, disk["agents"])
	if daemon, ok := disk["daemon"].(map[string]any); ok {
		liftAgentSettings(cfg, daemon["agents"])
	}
	cfg["metadataGeneration"] = normalizeMetadataGenerationEntry(cfg["metadataGeneration"])
	return cfg
}

// normalizeMetadataGenerationEntry trims host metadata instructions and drops a blank one.
//
// The instruction is optional on disk and on the wire; storing an empty string would make the
// settings view distinguish "cleared" from "never set".
func normalizeMetadataGenerationEntry(raw any) any {
	meta, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	value, present := meta["instructions"]
	if !present {
		return raw
	}
	text, _ := value.(string)
	trimmed := strings.TrimSpace(text)
	next := make(map[string]any, len(meta))
	for k, v := range meta {
		next[k] = v
	}
	if trimmed == "" {
		delete(next, "instructions")
	} else {
		next["instructions"] = trimmed
	}
	return next
}

// daemonAuthView turns the persisted auth block into the only shape that may cross the wire.
func daemonAuthView(raw any) map[string]any {
	auth, _ := raw.(map[string]any)
	hash, _ := auth[daemonPasswordHashKey].(string)
	return map[string]any{"passwordSet": strings.TrimSpace(hash) != ""}
}

// nestedAgentSettingKey maps a flat setting onto its path inside the persisted `agents` block.
//
// These are the keys `PersistedConfigSchema` declares under `agents` (web/src/protocol and
// archive/packages/server/src/server/persisted-config.ts), and the keys the reload diff reports to
// the user. Writing them flat under `daemon` worked only for this daemon, which lifts them back on
// load; anything else reading the home — the node daemon, the app's own config schema — saw
// nothing.
func nestedAgentSettingKey(flat string) (string, bool) {
	switch flat {
	case "providers", "metadataGeneration", "idleRuntimeCleanup":
		return flat, true
	case "skillsSelection":
		return "selection", true
	}
	return "", false
}

// liftAgentSettings flattens the `agents` block onto the settings map.
//
// `agents` is where the persisted config schema and the node daemon put these, while this daemon
// works on a flat map. It is also authoritative: a home can carry a flat copy at the same time
// (written by a build that put them under `daemon`), and letting the flat one win meant the nested
// value the node daemon had just written stayed invisible.
//
// The two copies are the same setting rather than two settings, so objects merge with the nested
// entry winning per key; a provider switched on in `agents` is not re-disabled by a stale flat
// record of it being off.
//
// `agents.skills` is `{selection, targets}` rather than a flat value, so it maps onto the two flat
// keys this daemon reads.
func liftAgentSettings(cfg map[string]any, agentsRaw any) {
	agents, ok := agentsRaw.(map[string]any)
	if !ok {
		return
	}
	for _, key := range []string{"providers", "metadataGeneration"} {
		value, present := agents[key]
		if !present {
			continue
		}
		if nested, isObject := value.(map[string]any); isObject {
			if flat, isObject := cfg[key].(map[string]any); isObject {
				cfg[key] = mergeConfigPatch(flat, nested)
				continue
			}
		}
		cfg[key] = value
	}
	if value, present := agents["idleRuntimeCleanup"]; present {
		cfg["idleRuntimeCleanup"] = value
	}
	if skills, ok := agents["skills"].(map[string]any); ok {
		if selection, present := skills["selection"]; present {
			cfg["skillsSelection"] = selection
		}
		if targets, present := skills["targets"]; present {
			cfg["skillTargets"] = targets
		}
	}
}

func daemonConfigDefaults() map[string]any {
	return map[string]any{
		"relayEndpoints":        RelayEndpointsToAny(DefaultRelayEndpoints()),
		"providers":             map[string]any{},
		"metadataGeneration":    map[string]any{"providers": []any{}},
		"autoArchiveAfterMerge": false,
		"idleRuntimeCleanup":    true,
		"terminalAgentHooks":    map[string]bool{},
		"appendSystemPrompt":    "",
		"agentProfiles":         []any{},
		"cors":                  map[string]any{"allowedOrigins": []any{}},
		"auth": map[string]any{
			"passwordSet": false,
		},
	}
}

// SaveDaemonConfig applies a patch when the caller needs no merged view.
func (s *Store) SaveDaemonConfig(patch map[string]any) error {
	_, err := s.SaveDaemonConfigChecked(patch)
	return err
}

// SaveDaemonConfigChecked returns the flattened configuration only after persistence.
func (s *Store) SaveDaemonConfigChecked(patch map[string]any) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockDaemonConfig(s.homeDir)
	if err != nil {
		return nil, fmt.Errorf("lock daemon config: %w", err)
	}
	defer unlock()
	disk, err := readDaemonConfigDisk(s.homeDir)
	if err != nil {
		return nil, err
	}
	cur := daemonConfigFromDisk(disk)
	// The removed single-relay config and flat appBaseUrl are never read back; drop them here so
	// a save leaves no stale legacy shape behind on disk.
	delete(cur, "relay")
	delete(cur, "appBaseUrl")
	cur["auth"] = daemonAuthView(cur["auth"])
	// Deep, not shallow. Node's daemon-config-store deep-merges the patch, and the providers map
	// needs it: the settings switch sends `{providers: {codex: {enabled: false}}}`, and replacing
	// the whole map dropped every other provider entry — a custom provider vanished from the picker
	// after an unrelated toggle, and toggling one provider back on resurrected nothing.
	cur = mergeConfigPatch(cur, patch)
	cur = dropRemovedProviders(cur)
	normalizeProvidersShownModels(cur)
	cur["metadataGeneration"] = normalizeMetadataGenerationEntry(cur["metadataGeneration"])
	var normalizedRelayEndpoints []RelayEndpoint
	if raw, present := cur["relayEndpoints"]; present && raw != nil {
		endpoints, parseErr := ParseRelayEndpoints(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		normalizedRelayEndpoints = endpoints
		cur["relayEndpoints"] = RelayEndpointsToAny(endpoints)
	}
	appBaseURL, hasAppBaseURL, appBaseURLErr := patchAppBaseURL(patch)
	if appBaseURLErr != nil {
		return nil, appBaseURLErr
	}
	if hasAppBaseURL {
		cur["app"] = map[string]any{"baseUrl": appBaseURL}
	}

	cfgPath := filepath.Join(s.homeDir, home.ConfigFilename)
	if _, ok := disk["version"]; !ok {
		disk["version"] = 1
	}
	daemon, _ := disk["daemon"].(map[string]any)
	if daemon == nil {
		n := map[string]any{}
		daemon = n
	}
	agents, _ := disk["agents"].(map[string]any)
	if agents == nil {
		agents = map[string]any{}
	}
	// The nested `agents` block is where the persisted config schema puts these, and where the node
	// daemon writes them. Keeping them in `daemon` (the flat shape this daemon reads back through
	// liftAgentSettings) meant a provider toggle was invisible to a node daemon sharing the home:
	// both sides showed their own answer and neither saw the other's.
	agentsTouched := false
	for k, v := range patch {
		// The password has one writer. A patch carrying an auth block here would either store a
		// plaintext or replace the hash with the derived boolean, so it is ignored rather than
		// merged — SetDaemonPasswordHash owns that field.
		if k == "auth" {
			continue
		}
		if k == "relayEndpoints" {
			continue
		}
		if k == "app" && hasAppBaseURL {
			continue
		}
		if nestedKey, ok := nestedAgentSettingKey(k); ok {
			// The flat copy is what this daemon reads, so it is cleared rather than left behind to
			// shadow the nested value on the next load.
			delete(daemon, k)
			if k == "skillsSelection" {
				// `agents.skills` is `{selection, targets}`, not a selection on its own.
				skills, _ := agents["skills"].(map[string]any)
				if skills == nil {
					skills = map[string]any{}
				}
				skills[nestedKey] = mergeConfigValue(k, skills[nestedKey], v)
				agents["skills"] = skills
			} else {
				agents[nestedKey] = mergeConfigValue(k, agents[nestedKey], v)
			}
			agentsTouched = true
			continue
		}
		daemon[k] = mergeConfigValue(k, daemon[k], v)
	}
	// The removals produced this providers map; persisting the instruction too would replay it
	// against whatever the user adds back later. The disk map is a separate graph from `cur`, so
	// the edit has to happen here as well: on the nested `agents.providers`, where providers are
	// written, and on a flat copy an older build may have left. Dropping only the flat copy left
	// the provider on disk, so the next load (a catalog rebuild, a restart) brought it back.
	if removals, ok := patch["removeProviders"]; ok {
		if nested, _ := agents["providers"].(map[string]any); nested != nil {
			dropRemovedProviders(map[string]any{"providers": nested, "removeProviders": removals})
			agentsTouched = true
		}
	}
	dropRemovedProviders(daemon)
	if _, touched := patch["relayEndpoints"]; touched {
		daemon["relayEndpoints"] = RelayEndpointsToAny(normalizedRelayEndpoints)
	}
	if hasAppBaseURL {
		app, _ := disk["app"].(map[string]any)
		if app == nil {
			app = map[string]any{}
		}
		app["baseUrl"] = appBaseURL
		disk["app"] = app
	}
	// Removed or relocated keys must not survive a save: old builds stored the relay under
	// `daemon.relay` and the Web base URL as flat `appBaseUrl` (or under `daemon.app`).
	delete(disk, "appBaseUrl")
	delete(daemon, "relay")
	delete(daemon, "appBaseUrl")
	delete(daemon, "app")
	// `network` is a view of `daemon.listen`, not a setting. Older builds persisted it, and a
	// stale `allowLanAccess: true` there disagreed with the actual listener; drop it so the file
	// has one source of truth.
	delete(daemon, "network")
	disk["daemon"] = daemon
	normalizeProvidersShownModels(daemon)
	if agentsTouched {
		normalizeProvidersShownModels(agents)
		if _, present := agents["metadataGeneration"]; present {
			agents["metadataGeneration"] = normalizeMetadataGenerationEntry(agents["metadataGeneration"])
		}
		disk["agents"] = agents
	}

	if err := writeDaemonConfigDisk(cfgPath, disk); err != nil {
		return nil, err
	}
	return cur, nil
}

func writeDaemonConfigDisk(path string, disk map[string]any) error {
	b, err := json.MarshalIndent(disk, "", "  ")
	if err != nil {
		return fmt.Errorf("encode daemon config: %w", err)
	}
	return home.WriteAtomic(path, append(b, '\n'), 0o600)
}

// SaveChiefPreference returns a compensating write for a rejected live change.
// An absent key must remain absent, and a newer preference must win.
func (s *Store) SaveChiefPreference(key, value string) (undo func() error, err error) {
	var prior any
	var present bool
	err = s.editChiefConfig(func(cfg map[string]any) {
		prior, present = cfg[key]
		cfg[key] = value
	})
	if err != nil {
		return nil, err
	}
	return func() error {
		return s.editChiefConfig(func(cfg map[string]any) {
			if cfg[key] != value {
				return
			}
			if present {
				cfg[key] = prior
			} else {
				delete(cfg, key)
			}
		})
	}, nil
}

func (s *Store) editChiefConfig(edit func(map[string]any)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockDaemonConfig(s.homeDir)
	if err != nil {
		return err
	}
	defer unlock()
	disk, err := readDaemonConfigDisk(s.homeDir)
	if err != nil {
		return err
	}
	daemon, _ := disk["daemon"].(map[string]any)
	if daemon == nil {
		daemon = map[string]any{}
		disk["daemon"] = daemon
	}
	cfg, _ := daemon["chief"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
		daemon["chief"] = cfg
	}
	edit(cfg)
	if _, ok := disk["version"]; !ok {
		disk["version"] = 1
	}
	return writeDaemonConfigDisk(filepath.Join(s.homeDir, home.ConfigFilename), disk)
}

func normalizeAppBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

func patchAppBaseURL(patch map[string]any) (string, bool, error) {
	rawApp, present := patch["app"]
	if !present || rawApp == nil {
		return "", false, nil
	}
	app, ok := rawApp.(map[string]any)
	if !ok {
		return "", false, fmt.Errorf("app: must be an object")
	}
	raw, present := app["baseUrl"]
	if !present {
		return "", false, nil
	}
	text, ok := raw.(string)
	if !ok {
		return "", false, fmt.Errorf("app.baseUrl: must be a string")
	}
	return normalizeAppBaseURL(text), true, nil
}

// mergeConfigPatch deep-merges a patch into a config, matching the node daemon's deepMerge.
//
// Objects merge key by key; anything else (arrays, scalars, null) replaces. Nested objects are
// copied rather than mutated so the caller's map — `cur` is built fresh by LoadDaemonConfig, but
// the patch comes straight off the wire — never aliases into the stored config.
func mergeConfigPatch(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		out[k] = mergeConfigValue(k, out[k], v)
	}
	return out
}

// mergeConfigValue merges one key of a config patch into its current value.
//
// Two kinds of key need different treatment than a plain deep merge:
//
//   - unionPatchKeys. `skillsSelection` is `{mode:"all"}` or `{mode:"custom", skills:[...]}`, and
//     the wire schema closes the first against `skills`. Merging `{mode:"all"}` over a stored
//     custom selection left `{mode:"all", skills:[...]}`, which no client accepts and every later
//     save inherited. Node rewrites these wholesale after its deepMerge.
//   - everything else deep-merges, so a provider toggle keeps its siblings.
func mergeConfigValue(key string, current, incoming any) any {
	if unionPatchKeys[key] {
		return incoming
	}
	existing, currentIsObject := current.(map[string]any)
	next, incomingIsObject := incoming.(map[string]any)
	if currentIsObject && incomingIsObject {
		return mergeConfigPatch(existing, next)
	}
	return incoming
}

// unionPatchKeys are config keys whose value is replaced rather than merged.
var unionPatchKeys = map[string]bool{
	"skillsSelection": true,
	"skillTargets":    true,
	"plugins":         true,
}

// normalizeProvidersShownModels deduplicates each provider's shownModels in first-picked order
// and deletes an empty list so `shownModels: []` resets the provider to showing every model.
func normalizeProvidersShownModels(config map[string]any) {
	providers, ok := config["providers"].(map[string]any)
	if !ok || providers == nil {
		return
	}
	for _, rawEntry := range providers {
		entry, ok := rawEntry.(map[string]any)
		if !ok || entry == nil {
			continue
		}
		rawShown, hasShown := entry["shownModels"]
		if !hasShown {
			continue
		}
		seen := make(map[string]bool)
		unique := make([]string, 0)
		add := func(id string) {
			trimmed := strings.TrimSpace(id)
			if trimmed == "" || seen[trimmed] {
				return
			}
			seen[trimmed] = true
			unique = append(unique, trimmed)
		}
		switch list := rawShown.(type) {
		case []string:
			for _, id := range list {
				add(id)
			}
		case []any:
			for _, item := range list {
				if id, ok := item.(string); ok {
					add(id)
				}
			}
		}
		if len(unique) == 0 {
			delete(entry, "shownModels")
		} else {
			entry["shownModels"] = unique
		}
	}
}

// dropRemovedProviders applies the `removeProviders` instruction to a merged config. It is an
// instruction, not state: it applies to the merged providers map and is never stored, so a
// later `providers` patch does not resurrect an entry the user deleted.
func dropRemovedProviders(config map[string]any) map[string]any {
	raw, ok := config["removeProviders"]
	if !ok {
		return config
	}
	delete(config, "removeProviders")
	providers, _ := config["providers"].(map[string]any)
	if providers == nil {
		return config
	}
	switch ids := raw.(type) {
	case []any:
		for _, id := range ids {
			if name, ok := id.(string); ok {
				delete(providers, name)
			}
		}
	case []string:
		for _, name := range ids {
			delete(providers, name)
		}
	}
	return config
}

// CORSAllowedOrigins resolves the origins the daemon should answer cross-origin for:
// `config.daemon.cors.allowedOrigins` plus the comma-separated BYSPACE_CORS_ORIGINS.
func (s *Store) CORSAllowedOrigins() []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	add := func(origin string) {
		trimmed := strings.TrimSpace(origin)
		if trimmed == "" || seen[trimmed] {
			return
		}
		seen[trimmed] = true
		out = append(out, trimmed)
	}

	if cors, ok := s.LoadDaemonConfig()["cors"].(map[string]any); ok {
		if origins, ok := cors["allowedOrigins"].([]any); ok {
			for _, o := range origins {
				if str, ok := o.(string); ok {
					add(str)
				}
			}
		}
	}
	for _, origin := range strings.Split(os.Getenv("BYSPACE_CORS_ORIGINS"), ",") {
		add(origin)
	}
	return out
}

// LabelCatalog is the persisted label set plus the monotonic counters the client replica
// needs. The app's host-replica applies `workspace.label.update` frames only when
// `update.seq === cursor.afterSeq + 1` within the same generation, so both numbers have to
// advance for every catalog mutation.
type LabelCatalog struct {
	Generation string            `json:"generation"`
	HeadSeq    int               `json:"headSeq"`
	Labels     []LabelDefinition `json:"labels"`
}

func (s *Store) labelCatalogPath() string {
	return filepath.Join(s.homeDir, home.LabelCatalogFile)
}

// LoadLabelCatalog returns the catalog, bootstrapping a generation on first read.
func (s *Store) LoadLabelCatalog() (LabelCatalog, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLabelCatalogLocked()
}

// Keep only a failed synchronous rollback in memory. A later label operation
// can retry it, but must never overwrite intervening workspace edits.
type labelRollback struct{ before, after []byte }

func (s *Store) retryLabelRollbackLocked() error {
	pending := s.pendingLabelRollback
	if pending == nil {
		return nil
	}
	path := s.workspacesPath()
	current, err := os.ReadFile(path)
	if err != nil {
		return labelRollbackError()
	}
	if !bytes.Equal(current, pending.before) {
		if !bytes.Equal(current, pending.after) {
			return labelRollbackError()
		}
		if err := s.writeLabelFile(path, pending.before, 0600); err != nil {
			return labelRollbackError()
		}
	}
	s.pendingLabelRollback = nil
	return nil
}

func labelRollbackError() error {
	return &LabelError{Code: "workspace_label_storage_uncertain", Message: "Label rollback failed. Check the workspace and label files before retrying."}
}

func labelStorageError() error {
	return &LabelError{Code: "workspace_label_storage_uncertain", Message: "Cannot read or save workspace labels. Check the label catalog and retry."}
}

func (s *Store) loadLabelCatalogLocked() (LabelCatalog, error) {
	if err := s.retryLabelRollbackLocked(); err != nil {
		return LabelCatalog{}, err
	}
	b, err := os.ReadFile(s.labelCatalogPath())
	if os.IsNotExist(err) {
		return LabelCatalog{Generation: "gen_1", Labels: []LabelDefinition{}}, nil
	}
	if err != nil {
		return LabelCatalog{}, labelStorageError()
	}
	// A missing sequence must not decode to the legitimate initial zero.
	var disk struct {
		Generation string            `json:"generation"`
		HeadSeq    *int              `json:"headSeq"`
		Labels     []LabelDefinition `json:"labels"`
	}
	if err := json.Unmarshal(b, &disk); err != nil {
		return LabelCatalog{}, labelStorageError()
	}
	invalidRevision := strings.TrimSpace(disk.Generation) == "" || disk.HeadSeq == nil || *disk.HeadSeq < 0
	if invalidRevision || disk.Labels == nil {
		return LabelCatalog{}, labelStorageError()
	}
	seen := make(map[string]bool, len(disk.Labels))
	for _, label := range disk.Labels {
		key := LabelKey(label.Name)
		if key == "" || seen[key] || !validLabelColor(label.Color) {
			return LabelCatalog{}, labelStorageError()
		}
		seen[key] = true
	}
	return LabelCatalog{Generation: disk.Generation, HeadSeq: *disk.HeadSeq, Labels: disk.Labels}, nil
}

// LabelRevision identifies a committed update, not a second mutation at broadcast time.
type LabelRevision struct {
	Generation string
	Seq        int
}

// Nil inputs leave the corresponding file untouched. If the second atomic write
// fails, undo any assignment changes while still holding the store lock. This
// covers synchronous failures, not a process crash between the two files.
func (s *Store) commitLabelsLocked(catalog *LabelCatalog, workspaces []WorkspaceRecord) (LabelRevision, error) {
	var revision LabelRevision
	var data, previous, assignments []byte
	var err error
	if catalog != nil {
		catalog.HeadSeq++
		if catalog.HeadSeq <= 0 {
			return LabelRevision{}, labelStorageError()
		}
		data, err = json.MarshalIndent(catalog, "", "  ")
		if err != nil {
			return LabelRevision{}, err
		}
		revision = LabelRevision{Generation: catalog.Generation, Seq: catalog.HeadSeq}
	}
	if workspaces != nil {
		if catalog != nil {
			previous, err = os.ReadFile(s.workspacesPath())
			if err != nil {
				return LabelRevision{}, err
			}
		}
		assignments, err = json.MarshalIndent(workspaces, "", "  ")
		if err != nil {
			return LabelRevision{}, err
		}
		assignments = append(assignments, '\n')
		if err := home.WriteAtomic(s.workspacesPath(), assignments, 0600); err != nil {
			return LabelRevision{}, err
		}
	}
	if catalog != nil {
		if err := s.writeLabelFile(s.labelCatalogPath(), append(data, '\n'), 0o600); err != nil {
			if previous != nil {
				if restoreErr := s.writeLabelFile(s.workspacesPath(), previous, 0o600); restoreErr != nil {
					s.pendingLabelRollback = &labelRollback{before: previous, after: assignments}
					return LabelRevision{}, labelRollbackError()
				}
			}
			return LabelRevision{}, fmt.Errorf("save label catalog: %w", err)
		}
	}
	return revision, nil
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
func (s *Store) SetServerID(serverID string) {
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

// ResolveWorkspaceIDForPath maps a bare filesystem path to one workspace.
//
// Ported from resolve-workspace-id-for-path.ts. Callers pass a path with no id (archive-by-path,
// auto-archive-after-merge, the MCP archive tool), and the rule is: an exact directory match
// wins, otherwise the **deepest** enclosing workspace, and never the user's home directory
// (which would swallow every path).
func (s *Store) ResolveWorkspaceIDForPath(cwd string) string {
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
func (s *Store) RebuildWorkspaceRegistryFromAgents() (int, error) {
	workspaces, err := s.ListWorkspaces()
	if err != nil {
		return 0, err
	}
	if len(workspaces) > 0 {
		// Registry is intact; nothing to rebuild.
		return 0, nil
	}

	agents, err := s.ListAgents()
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
			continue
		}
		created++
	}
	return created, nil
}

// UntrustedSource records the change request a workspace was checked out from.
//
// It lives here rather than in the workspace package because the record is what persists it, and
// the workspace package already depends on the store.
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

// UnarchiveAgent clears an agent's archive marker.
//
// Returns the updated record, or nil when the agent is missing or was not archived. Ported from
// unarchiveSnapshot: sending a message to an archived agent brings it back, because the archive is a
// tidy-up rather than a tombstone.
//
// The status is reset to idle: an archived agent was normalized to idle on the way in (see
// BuildArchivedAgentRecord), and leaving a stale "closed" would make the sidebar show a dead agent
// until the first turn completed.
func (s *Store) UnarchiveAgent(agentID string) (*AgentRecord, error) {
	// The public accessors rather than lock-held variants: they take the lock themselves, and a
	// *Locked variant called from here would deadlock on a non-reentrant mutex.
	record, err := s.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if record == nil || record.ArchivedAt == nil {
		return nil, nil
	}
	updated := *record
	updated.ArchivedAt = nil
	updated.LastStatus = "idle"
	updated.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := s.UpsertAgent(updated); err != nil {
		return nil, err
	}
	return &updated, nil
}

// ListByProviderSession finds agents sharing a provider session handle.
//
// Ported from agent-storage's listByProviderSession. A provider session file can back more than one
// agent record — a fork, or a resume that created a second record — and importing a session has to know
// about all of them or it will offer a session that is already in use.
func (s *Store) ListByProviderSession(provider, sessionID string) ([]AgentRecord, error) {
	agents, err := s.ListAgents()
	if err != nil {
		return nil, err
	}
	trimmedProvider := strings.TrimSpace(provider)
	trimmedSession := strings.TrimSpace(sessionID)
	out := make([]AgentRecord, 0, 1)
	for _, agent := range agents {
		if agent.Persistence == nil {
			continue
		}
		if trimmedProvider != "" && agent.Persistence.Provider != trimmedProvider {
			continue
		}
		handle := strings.TrimSpace(agent.Persistence.SessionID)
		if handle == trimmedSession || fmt.Sprint(agent.Persistence.NativeHandle) == trimmedSession {
			out = append(out, agent)
		}
	}
	return out, nil
}

// ListByWorkspace finds the agents in a workspace.
func (s *Store) ListByWorkspace(workspaceID string) ([]AgentRecord, error) {
	agents, err := s.ListAgents()
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(workspaceID)
	out := make([]AgentRecord, 0, 4)
	for _, agent := range agents {
		if agent.WorkspaceID == trimmed {
			out = append(out, agent)
		}
	}
	return out, nil
}
