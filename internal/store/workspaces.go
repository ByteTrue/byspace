package store

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
)

// WorkspaceRecord is the persisted workspace shape documented in docs/data-model.md.
type WorkspaceRecord struct {
	WorkspaceID       string `json:"workspaceId"`
	ScheduledRunID    string `json:"scheduledRunId,omitempty"`
	SharedDirectoryID string `json:"sharedDirectoryId,omitempty"`
	ProjectID         string `json:"projectId"`
	Cwd               string `json:"cwd"`
	Kind              string `json:"kind"` // "local_checkout" | "worktree" | "directory"
	// UntrustedSource marks a workspace checked out from someone else's change request. Its
	// byspace.json belongs to that author, so setup and scripts stay blocked until the user
	// explicitly allows them (`workspace.setup` clears it).
	ApprovedSource               *UntrustedSource `json:"approvedSource,omitempty"`
	UntrustedSource              *UntrustedSource `json:"untrustedSource,omitempty"`
	DisplayName                  string           `json:"displayName"`
	Branch                       *string          `json:"branch"`
	WorktreeRoot                 *string          `json:"worktreeRoot"`
	WorktreePort                 *WorktreePort    `json:"worktreePort,omitempty"`
	BaseBranch                   *string          `json:"baseBranch"`
	IsBySpaceOwnedWorktree       bool             `json:"isBySpaceOwnedWorktree"`
	MainRepoRoot                 *string          `json:"mainRepoRoot"`
	CreatedAt                    string           `json:"createdAt"`
	UpdatedAt                    string           `json:"updatedAt"`
	ArchivedAt                   *string          `json:"archivedAt"`
	RunArchiveAgentIDs           []string         `json:"runArchiveAgentIds,omitempty"`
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

// WorktreePort is the base port given to setup and teardown for this checkout.
type WorktreePort struct {
	Cwd  string `json:"cwd"`
	Port int    `json:"port"`
}

// IsScheduledLocalRun identifies records that must be addressed by ID.
// A directory lookup cannot grant access to a run or ownership of its files.
func (ws WorkspaceRecord) IsScheduledLocalRun() bool { return ws.ScheduledRunID != "" }

func (ws WorkspaceRecord) IsProjectlessScheduledRun() bool {
	return ws.IsScheduledLocalRun() && ws.IsProjectlessDirectory()
}

func (ws WorkspaceRecord) ownsFiles() bool {
	return ws.IsBySpaceOwnedWorktree || ws.IsBySpaceOwnedDirectory
}

func (ws WorkspaceRecord) IsActiveOrdinary() bool {
	return !ws.IsScheduledLocalRun() && ws.ArchivedAt == nil
}

// IsManagedDirectory distinguishes a standalone workspace from an orphaned checkout.
func (ws WorkspaceRecord) IsManagedDirectory() bool {
	return ws.ProjectID == "" && ws.IsBySpaceOwnedDirectory
}

// IsProjectlessDirectory describes placement only. A scheduled sibling can
// share a managed directory or Home without acquiring any rights to its files.
func (ws WorkspaceRecord) IsProjectlessDirectory() bool {
	if ws.ProjectID != "" {
		return false
	}
	if ws.IsScheduledLocalRun() {
		return !ws.ownsFiles()
	}
	if ws.IsManagedDirectory() {
		return true
	}
	return hasWorkspaceLabel(ws, HomeWorkspaceLabel)
}

// A Home Project must contain only Home. Place its unlabelled runs alongside
// standalone directories, including when comparing an earlier kept run.
func (ws WorkspaceRecord) scheduledProjectID() string {
	ordinaryHome := ws.IsActiveOrdinary() && hasWorkspaceLabel(ws, HomeWorkspaceLabel)
	if ordinaryHome {
		return ""
	}
	return ws.ProjectID
}

// A managed directory can become a checkout, but must never inherit Git facts
// from an enclosing repository (the development daemon home is inside one).
func (ws WorkspaceRecord) IsUnversionedManagedDirectory() bool {
	if !ws.IsManagedDirectory() {
		return false
	}
	return ws.hasNoLocalGitEntry()
}

// IsUnversionedProjectlessDirectory protects display and placement even for
// runs that share a directory without owning it.
func (ws WorkspaceRecord) IsUnversionedProjectlessDirectory() bool {
	if !ws.IsProjectlessDirectory() {
		return false
	}
	return ws.hasNoLocalGitEntry()
}

func (ws WorkspaceRecord) hasNoLocalGitEntry() bool {
	_, err := os.Lstat(filepath.Join(ws.Cwd, ".git"))
	return os.IsNotExist(err)
}

func activeDirectoryConflict(ws WorkspaceRecord, absCwd, targetBranch string) *WorkspaceConflictError {
	if absCwd != "" && pathutil.AreEquivalent(ws.Cwd, absCwd) {
		return &WorkspaceConflictError{
			Code:                WorkspaceConflictAlreadyExists,
			ExistingWorkspaceID: ws.WorkspaceID,
			Cwd:                 ws.Cwd,
			Branch:              targetBranch,
			Message:             "An active workspace already exists for this directory.",
		}
	}
	return nil
}

// UntrustedSource records the change request a workspace was checked out from.
//
// It is defined here because the workspace record persists it and the workspace package depends on the store.
type UntrustedSource struct {
	CheckoutID     string `json:"checkoutId,omitempty"`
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

func (s *ProjectStore) listWorkspacesLocked() ([]WorkspaceRecord, error) {
	if s.labelRecoveryErr != nil {
		return nil, s.labelRecoveryErr
	}
	return readJSONArray[WorkspaceRecord](s.workspacesPath())
}

func findWorkspaceIndex(workspaces []WorkspaceRecord, workspaceID string) int {
	for i := range workspaces {
		if workspaces[i].WorkspaceID == workspaceID {
			return i
		}
	}
	return -1
}

// ListWorkspaces reads all persisted workspaces from $BYSPACE_HOME/projects/workspaces.json.
func (s *ProjectStore) ListWorkspaces() ([]WorkspaceRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listWorkspacesLocked()
}

// UpsertWorkspace inserts or replaces a workspace record and persists atomically.
func (s *ProjectStore) UpsertWorkspace(record WorkspaceRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	projects, err := s.listProjectsLocked()
	if err != nil {
		return err
	}
	list, err := s.listWorkspacesLocked()
	if err != nil {
		return err
	}
	index := findWorkspaceIndex(list, record.WorkspaceID)
	if index < 0 {
		if record.IsScheduledLocalRun() {
			return fmt.Errorf("scheduled workspace must be created by the scheduler")
		}
		if err := s.validateWorkspaceWritableLocked(projects, list, record); err != nil {
			return err
		}
		list = append(list, record)
	} else {
		if err := s.validateWorkspaceUpdateLocked(projects, list, list[index], record); err != nil {
			return err
		}
		list[index] = record
	}
	return s.writeJSONValue(s.workspacesPath(), list, 0o600)
}

// UpdateWorkspace mutates one workspace record atomically under the store lock.
// It returns nil when no record has that id.
func (s *ProjectStore) UpdateWorkspace(workspaceID string, mutate func(*WorkspaceRecord) error) (*WorkspaceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	projects, err := s.listProjectsLocked()
	if err != nil {
		return nil, err
	}
	list, err := s.listWorkspacesLocked()
	if err != nil {
		return nil, err
	}
	index := findWorkspaceIndex(list, workspaceID)
	if index < 0 {
		return nil, nil
	}
	before := list[index]
	if err := mutate(&list[index]); err != nil {
		return nil, err
	}
	if err := s.validateWorkspaceUpdateLocked(projects, list, before, list[index]); err != nil {
		return nil, err
	}
	if err := s.writeJSONValue(s.workspacesPath(), list, 0o600); err != nil {
		return nil, err
	}
	record := list[index]
	return &record, nil
}

func (s *ProjectStore) validateWorkspaceUpdateLocked(projects []ProjectRecord, records []WorkspaceRecord, before, next WorkspaceRecord) error {
	changedRunWorkspace := before.IsScheduledLocalRun() && before.WorkspaceID != next.WorkspaceID
	if before.ScheduledRunID != next.ScheduledRunID || changedRunWorkspace {
		return fmt.Errorf("cannot change workspace identity")
	}
	moved := before.Cwd != next.Cwd || before.ProjectID != next.ProjectID
	if before.IsScheduledLocalRun() {
		if moved || next.ownsFiles() || before.SharedDirectoryID != next.SharedDirectoryID {
			return fmt.Errorf("scheduled workspace cannot move or own its checkout")
		}
		// A placement refresh can still carry the active copy read before archive.
		if before.ArchivedAt != nil || next.ArchivedAt != nil {
			return errScheduledArchive
		}
	}
	if sameWorkspaceUniquenessFields(before, next) {
		return nil
	}
	// A branch refresh on an already shared checkout must reach every record.
	// Creation, moves and History restore still see every active conflict.
	staysActive := before.ArchivedAt == nil && next.ArchivedAt == nil
	if staysActive && !moved {
		records = slices.DeleteFunc(slices.Clone(records), func(other WorkspaceRecord) bool {
			shared := next.IsScheduledLocalRun() || other.IsScheduledLocalRun()
			return shared && pathutil.AreEquivalent(other.Cwd, next.Cwd)
		})
	}
	return s.validateWorkspaceWritableLocked(projects, records, next)
}

func sameWorkspaceUniquenessFields(left, right WorkspaceRecord) bool {
	if (left.ArchivedAt == nil) != (right.ArchivedAt == nil) {
		return false
	}
	if left.Cwd != right.Cwd || left.ProjectID != right.ProjectID {
		return false
	}
	leftBranch, rightBranch := "", ""
	if left.Branch != nil {
		leftBranch = *left.Branch
	}
	if right.Branch != nil {
		rightBranch = *right.Branch
	}
	return leftBranch == rightBranch
}

// validateWorkspaceWritableLocked enforces the one-active-workspace contract even for direct
// upserts, so concurrent callers that checked conflicts outside the store cannot both succeed.
func (s *ProjectStore) validateWorkspaceWritableLocked(projects []ProjectRecord, workspaces []WorkspaceRecord, record WorkspaceRecord) error {
	if record.ArchivedAt != nil {
		return nil
	}
	projectKind := ""
	projectRoot := ""
	if index := findProjectIndex(projects, record.ProjectID); index >= 0 {
		projectKind = projects[index].Kind
		projectRoot = projects[index].RootPath
	}
	branch := ""
	if record.Branch != nil {
		branch = strings.TrimSpace(*record.Branch)
	}
	if record.IsUnversionedManagedDirectory() {
		if conflict := managedDirectoryConflict(workspaces, record); conflict != nil {
			return conflict
		}
		return nil
	}
	conflict, err := s.findActiveWorkspaceConflictLocked(
		workspaces, record.Cwd, record.ProjectID, projectKind, branch, projectRoot, record.WorkspaceID,
	)
	if err != nil {
		return err
	}
	if conflict != nil {
		return conflict
	}
	return nil
}

// CreateScheduledLocalWorkspace binds a new record to an existing checkout.
// Only the scheduler may request this exception to ordinary creation. The
// binding and fresh identity are saved in one write before Agent launch.
func (s *ProjectStore) CreateScheduledLocalWorkspace(cwd, runID string) (WorkspaceRecord, error) {
	_, ws, err := s.CreateScheduledLocalWorkspaceWithProject(cwd, runID)
	return ws, err
}

// CreateScheduledLocalWorkspaceWithProject returns the placement used to
// announce the run without a second, fallible read after creation.
func (s *ProjectStore) CreateScheduledLocalWorkspaceWithProject(cwd, runID string) (ProjectRecord, WorkspaceRecord, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" || strings.TrimSpace(cwd) == "" {
		return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("scheduled workspace requires a directory and run ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, err := s.listWorkspacesLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	var source *WorkspaceRecord
	for i := range records {
		rec := &records[i]
		if rec.ScheduledRunID == runID {
			return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("workspace already recorded for run %s", runID)
		}
		if rec.ArchivedAt != nil || !pathutil.AreEquivalent(rec.Cwd, cwd) {
			continue
		}
		unknownDirectory := rec.ProjectID == "" && !rec.IsProjectlessDirectory()
		if unknownDirectory {
			return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("scheduled workspace requires a known directory")
		}
		// Prefer ordinary placement. A directory first opened by the
		// scheduler may have only kept runs, none of which own its files.
		if source != nil {
			duplicateOrdinary := rec.IsActiveOrdinary() && source.IsActiveOrdinary()
			differentPlacement := rec.scheduledProjectID() != source.scheduledProjectID()
			ambiguous := duplicateOrdinary || differentPlacement
			if ambiguous {
				return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("ambiguous scheduled checkout")
			}
		}
		if source == nil || rec.IsActiveOrdinary() {
			source = rec
		}
	}
	if source == nil {
		return s.createWorkspaceForDirectoryLocked(cwd, "", runID)
	}
	var project ProjectRecord
	if source.ProjectID != "" {
		projects, err := s.listProjectsLocked()
		if err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
		i := findProjectIndex(projects, source.ProjectID)
		if i < 0 || projects[i].ArchivedAt != nil {
			return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("scheduled workspace project is unavailable")
		}
		if source.scheduledProjectID() != "" {
			project = projects[i]
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	record := WorkspaceRecord{
		WorkspaceID: NewWorkspaceID(), ScheduledRunID: runID,
		ProjectID: project.ProjectID, Cwd: source.Cwd, Kind: source.Kind,
		DisplayName: source.DisplayName, Branch: source.Branch, BaseBranch: source.BaseBranch,
		WorktreeRoot: source.WorktreeRoot, MainRepoRoot: source.MainRepoRoot,
		UntrustedSource: source.UntrustedSource, CreatedAt: now, UpdatedAt: now,
	}
	if record.IsProjectlessScheduledRun() {
		record.SharedDirectoryID, err = source.sharedDirectoryID()
		if err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
	}
	if err := s.writeJSONValue(s.workspacesPath(), append(records, record), 0600); err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	return project, record, nil
}

// Opening a directory may repair ordinary history. A scheduled run retains
// its original placement even when it shared that directory without a Project.
func attachArchivedOrdinaryOrphans(records []WorkspaceRecord, projects []ProjectRecord, cwd, projectID string) {
	for i := range records {
		ws := &records[i]
		ordinaryArchive := ws.ArchivedAt != nil && !ws.IsScheduledLocalRun()
		if !ordinaryArchive {
			continue
		}
		if !pathutil.AreEquivalent(ws.Cwd, cwd) {
			continue
		}
		if findProjectIndex(projects, ws.ProjectID) < 0 {
			ws.ProjectID = projectID
		}
	}
}

// EnsureWorkspaceForCwd finds an active workspace matching cwd, or creates a project + workspace pair.
func (s *ProjectStore) EnsureWorkspaceForCwd(cwd string) (ProjectRecord, WorkspaceRecord, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = cwd
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC().Format(time.RFC3339Nano)
	baseName := filepath.Base(absCwd)
	if baseName == "" || baseName == "/" || baseName == "." {
		baseName = "workspace"
	}
	projects, err := s.listProjectsLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	workspaces, err := s.listWorkspacesLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}

	orphanActive := -1
	for i := range workspaces {
		ws := workspaces[i]
		if !ws.IsActiveOrdinary() || !pathutil.AreEquivalent(ws.Cwd, absCwd) {
			continue
		}
		if pIdx := findProjectIndex(projects, ws.ProjectID); pIdx >= 0 {
			return projects[pIdx], ws, nil
		}
		if ws.IsManagedDirectory() {
			return ProjectRecord{}, ws, nil
		}
		if orphanActive < 0 {
			orphanActive = i
		}
	}

	// An archived workspace at this path is the one the user means when they open it: bring it
	// back rather than creating a second workspace for a directory that already has one. Without
	// this, opening an archived workspace leaves the archive entry in place and adds a duplicate
	// — the sidebar grows a second row for the same directory every time.
	for i := range workspaces {
		ws := workspaces[i]
		if ws.IsScheduledLocalRun() || ws.ArchivedAt == nil || !pathutil.AreEquivalent(ws.Cwd, absCwd) {
			continue
		}
		pIdx := findProjectIndex(projects, ws.ProjectID)
		if pIdx < 0 {
			// An orphaned workspace record whose project is gone: creating a fresh one is the
			// only coherent answer.
			continue
		}
		owningProject := projects[pIdx]
		branch := ""
		if owningProject.Kind == "git" && ws.Kind != "directory" && !hasWorkspaceLabel(ws, HomeWorkspaceLabel) {
			if b, bErr := gitCurrentBranch(ws.Cwd); bErr == nil && b != "" && b != "HEAD" {
				branch = b
				ws.Branch = &branch
			}
		}
		if !hasWorkspaceLabel(ws, HomeWorkspaceLabel) {
			if conflict, cErr := s.findActiveWorkspaceConflictLocked(workspaces, ws.Cwd, ws.ProjectID, owningProject.Kind, branch, owningProject.RootPath, ws.WorkspaceID); cErr != nil {
				return ProjectRecord{}, WorkspaceRecord{}, cErr
			} else if conflict != nil {
				return ProjectRecord{}, WorkspaceRecord{}, conflict
			}
			ws.DisplayName = DeriveWorkspaceDisplayName(ws.Cwd)
		}
		txn := newFileTxn(s.storeCore)
		if owningProject.ArchivedAt != nil {
			// The project itself is archived. Reopening a single workspace would leave it in an
			// archived project that the sidebar does not render.
			owningProject.ArchivedAt = nil
			owningProject.UpdatedAt = now
			projects[pIdx] = owningProject
			if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
				return ProjectRecord{}, WorkspaceRecord{}, err
			}
		}
		ws.ArchivedAt = nil
		ws.ArchiveRequestID = ""
		ws.UpdatedAt = now
		workspaces[i] = ws
		if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, txn.rollback(err)
		}
		return owningProject, ws, nil
	}

	matchedProjectIndex := -1
	for i := range projects {
		if projects[i].ArchivedAt == nil && pathutil.AreEquivalent(projects[i].RootPath, absCwd) {
			matchedProjectIndex = i
			break
		}
	}
	var project ProjectRecord
	projectCreated := false
	if matchedProjectIndex >= 0 {
		project = projects[matchedProjectIndex]
	} else {
		project = s.makeProjectRecordLocked(absCwd, baseName, now)
		projectCreated = true
	}

	if orphanActive >= 0 {
		ws := workspaces[orphanActive]
		ws.ProjectID = project.ProjectID
		ws.UpdatedAt = now
		branch := ""
		if ws.Branch != nil {
			branch = *ws.Branch
		}
		if conflict, cErr := s.findActiveWorkspaceConflictLocked(workspaces, ws.Cwd, project.ProjectID, project.Kind, branch, project.RootPath, ws.WorkspaceID); cErr != nil {
			return ProjectRecord{}, WorkspaceRecord{}, cErr
		} else if conflict != nil {
			return ProjectRecord{}, WorkspaceRecord{}, conflict
		}
		txn := newFileTxn(s.storeCore)
		if projectCreated {
			projects = append(projects, project)
			if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
				return ProjectRecord{}, WorkspaceRecord{}, err
			}
		}
		attachArchivedOrdinaryOrphans(workspaces, projects, absCwd, project.ProjectID)
		workspaces[orphanActive] = ws
		if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, txn.rollback(err)
		}
		return project, ws, nil
	}

	wsKind := "directory"
	var branchPtr *string
	branchStr := ""
	if project.Kind == "git" {
		wsKind = "local_checkout"
		if b, bErr := gitCurrentBranch(absCwd); bErr == nil && b != "" && b != "HEAD" {
			branchStr = b
			branchPtr = &branchStr
		}
	}
	if conflict, cErr := s.findActiveWorkspaceConflictLocked(workspaces, absCwd, project.ProjectID, project.Kind, branchStr, project.RootPath, ""); cErr != nil {
		return ProjectRecord{}, WorkspaceRecord{}, cErr
	} else if conflict != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflict
	}
	attachArchivedOrdinaryOrphans(workspaces, projects, absCwd, project.ProjectID)
	rootCopy := absCwd
	newWS := WorkspaceRecord{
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
	txn := newFileTxn(s.storeCore)
	if projectCreated {
		projects = append(projects, project)
		if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
	}
	workspaces = append(workspaces, newWS)
	if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, txn.rollback(err)
	}
	return project, newWS, nil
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

func managedDirectoryConflict(workspaces []WorkspaceRecord, record WorkspaceRecord) *WorkspaceConflictError {
	for _, ws := range workspaces {
		if record.IsProjectlessScheduledRun() && ws.Cwd == record.Cwd && ws.scheduledProjectID() == "" {
			continue
		}
		if ws.WorkspaceID != record.WorkspaceID && ws.ArchivedAt == nil {
			if conflict := activeDirectoryConflict(ws, record.Cwd, ""); conflict != nil {
				return conflict
			}
		}
	}
	return nil
}

// FindActiveWorkspaceConflict checks whether an unarchived workspace already occupies cwd,
// the non-Git project, or the target Git branch in the same repository.
func (s *ProjectStore) FindActiveWorkspaceConflict(cwd, projectID, projectKind, branch, repoRootFallback, excludeWorkspaceID string) (*WorkspaceConflictError, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	workspaces, err := s.listWorkspacesLocked()
	if err != nil {
		return nil, err
	}
	return s.findActiveWorkspaceConflictLocked(workspaces, cwd, projectID, projectKind, branch, repoRootFallback, excludeWorkspaceID)
}

func (s *ProjectStore) findActiveWorkspaceConflictLocked(workspaces []WorkspaceRecord, cwd, projectID, projectKind, branch, repoRootFallback, excludeWorkspaceID string) (*WorkspaceConflictError, error) {
	// A standalone directory under a development checkout must not inherit
	// its enclosing branch during either inspection or the restore transaction.
	if projectID == "" && excludeWorkspaceID != "" {
		if i := findWorkspaceIndex(workspaces, excludeWorkspaceID); i >= 0 {
			rec := workspaces[i]
			standalone := rec.IsManagedDirectory() || rec.IsProjectlessScheduledRun()
			if rec.ArchivedAt != nil && rec.Cwd == cwd && standalone && rec.IsUnversionedProjectlessDirectory() {
				return managedDirectoryConflict(workspaces, rec), nil
			}
		}
	}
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

	// The ordinary workspace can be archived independently. Only the existing
	// run being recovered may share its original project and directory.
	recoveringRun := slices.ContainsFunc(workspaces, func(ws WorkspaceRecord) bool {
		sameRecord := ws.WorkspaceID == excludeWorkspaceID && ws.ArchivedAt != nil
		sameCheckout := ws.ProjectID == projectID && ws.Cwd == cwd
		return sameRecord && sameCheckout && ws.IsScheduledLocalRun()
	})
	for _, ws := range workspaces {
		if recoveringRun && ws.Cwd == cwd && ws.scheduledProjectID() == projectID {
			continue
		}
		if ws.ArchivedAt != nil || ws.WorkspaceID == excludeWorkspaceID {
			continue
		}
		if conflict := activeDirectoryConflict(ws, absCwd, targetBranch); conflict != nil {
			return conflict, nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createWorkspaceForDirectoryLocked(cwd, projectID, "")
}

func (s *ProjectStore) createWorkspaceForDirectoryLocked(cwd, projectID, scheduledRunID string) (ProjectRecord, WorkspaceRecord, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = cwd
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	trimmedProjectID := strings.TrimSpace(projectID)

	wsKind := "directory"
	var branchPtr *string
	branchName := ""
	if gitRepoRoot(absCwd) != "" {
		wsKind = "local_checkout"
		if b, bErr := gitCurrentBranch(absCwd); bErr == nil && b != "" && b != "HEAD" {
			branchName = b
			branchPtr = &branchName
		}
	}

	projects, err := s.listProjectsLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	workspaces, err := s.listWorkspacesLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}

	// Check active workspace conflicts before resolving/creating a project so a rejected call on
	// an already-active worktree directory cannot leave an orphan standalone project behind.
	if trimmedProjectID == "" {
		if conflict, conflictErr := s.findActiveWorkspaceConflictLocked(workspaces, absCwd, "", "", branchName, absCwd, ""); conflictErr != nil {
			return ProjectRecord{}, WorkspaceRecord{}, conflictErr
		} else if conflict != nil {
			return ProjectRecord{}, WorkspaceRecord{}, conflict
		}
	}

	var project ProjectRecord
	projectIndex := -1
	projectCreated := false
	if trimmedProjectID != "" {
		projectIndex = findProjectIndex(projects, trimmedProjectID)
		if projectIndex < 0 {
			return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("unknown project: %s", trimmedProjectID)
		}
		project = projects[projectIndex]
	} else {
		for i := range projects {
			if projects[i].ArchivedAt == nil && pathutil.AreEquivalent(projects[i].RootPath, absCwd) {
				projectIndex = i
				project = projects[i]
				break
			}
		}
		if projectIndex < 0 {
			baseName := filepath.Base(absCwd)
			if baseName == "" || baseName == "/" || baseName == "." {
				baseName = "project"
			}
			project = s.makeProjectRecordLocked(absCwd, baseName, now)
			projectCreated = true
		}
	}

	if conflict, conflictErr := s.findActiveWorkspaceConflictLocked(workspaces, absCwd, project.ProjectID, project.Kind, branchName, project.RootPath, ""); conflictErr != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflictErr
	} else if conflict != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflict
	}

	archived := projectIndex >= 0 && project.ArchivedAt != nil

	rootCopy := absCwd
	record := WorkspaceRecord{
		ScheduledRunID: scheduledRunID,
		WorkspaceID:    NewWorkspaceID(),
		ProjectID:      project.ProjectID,
		Cwd:            absCwd,
		Kind:           wsKind,
		DisplayName:    DeriveWorkspaceDisplayName(absCwd),
		Branch:         branchPtr,
		WorktreeRoot:   &rootCopy,
		MainRepoRoot:   &rootCopy,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if !record.IsScheduledLocalRun() {
		attachArchivedOrdinaryOrphans(workspaces, projects, absCwd, project.ProjectID)
	}

	txn := newFileTxn(s.storeCore)
	if archived {
		// Reopen only now that the create is going ahead: a rejected call must not leave an
		// unarchived project behind.
		project.ArchivedAt = nil
		project.UpdatedAt = now
		projects[projectIndex] = project
		if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
	} else if projectCreated {
		projects = append(projects, project)
		if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
	}
	workspaces = append(workspaces, record)
	if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, txn.rollback(err)
	}
	return project, record, nil
}

// RestoreWorkspace reactivates an archived workspace and reopens its owning project in one
// serialized commit. Active conflicts are rechecked at write time, and a failed workspace write
// restores the archived project state.
func (s *ProjectStore) RestoreWorkspace(record WorkspaceRecord) (ProjectRecord, WorkspaceRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	txn := newFileTxn(s.storeCore)
	project, restored, err := s.restoreWorkspaceLocked(txn, record)
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, txn.rollback(err)
	}
	return project, restored, nil
}

func (s *ProjectStore) restoreWorkspaceLocked(txn *fileTxn, record WorkspaceRecord) (ProjectRecord, WorkspaceRecord, error) {
	projects, err := s.listProjectsLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	workspaces, err := s.listWorkspacesLocked()
	if err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	workspaceIndex := findWorkspaceIndex(workspaces, record.WorkspaceID)
	if workspaceIndex < 0 {
		return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("unknown workspace: %s", record.WorkspaceID)
	}
	current := workspaces[workspaceIndex]
	projectIndex := findProjectIndex(projects, record.ProjectID)
	var project ProjectRecord
	if projectIndex >= 0 {
		project = projects[projectIndex]
	} else if current.IsProjectlessScheduledRun() {
		if !slices.Equal(current.RunArchiveAgentIDs, record.RunArchiveAgentIDs) || current.SharedDirectoryID != record.SharedDirectoryID {
			return ProjectRecord{}, WorkspaceRecord{}, ErrArchiveChanged
		}
		if !s.sharedDirectoryMatches(workspaces, current) {
			return ProjectRecord{}, WorkspaceRecord{}, errSharedDirectoryChanged
		}
	} else if !current.IsManagedDirectory() || !record.IsManagedDirectory() {
		return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("unknown project: %s", record.ProjectID)
	}
	identityChanged := current.ScheduledRunID != record.ScheduledRunID
	claimsCheckout := current.IsScheduledLocalRun() && record.ownsFiles()
	if identityChanged || claimsCheckout {
		return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("cannot change scheduled workspace identity or ownership")
	}
	if current.ProjectID != record.ProjectID || current.Cwd != record.Cwd || current.ArchivedAt == nil || record.ArchivedAt == nil || *current.ArchivedAt != *record.ArchivedAt || current.ArchiveRequestID != record.ArchiveRequestID {
		return ProjectRecord{}, WorkspaceRecord{}, fmt.Errorf("workspace changed during recovery: %s", record.WorkspaceID)
	}
	// Placement was re-probed outside the transaction. Keep metadata committed while Git ran.
	// Recovery may add checkout evidence, but absence never grants consent.
	if current.UntrustedSource == nil && record.UntrustedSource.IsBlocked() {
		current.UntrustedSource = record.UntrustedSource
	}
	current.Kind, current.DisplayName, current.Branch = record.Kind, record.DisplayName, record.Branch
	current.BranchAutoNameEligible = record.BranchAutoNameEligible
	current.WorktreeRoot, current.MainRepoRoot = record.WorktreeRoot, record.MainRepoRoot
	current.IsBySpaceOwnedWorktree = record.IsBySpaceOwnedWorktree
	current.UpdatedAt = record.UpdatedAt
	current.AutoArchivedChangeRequestURL = nil
	record = current
	record.ArchivedAt = nil
	record.ArchiveRequestID = ""
	record.RunArchiveAgentIDs = nil
	branch := ""
	if record.Branch != nil {
		branch = *record.Branch
	}
	repoRootFallback := project.RootPath
	if record.MainRepoRoot != nil && strings.TrimSpace(*record.MainRepoRoot) != "" {
		repoRootFallback = *record.MainRepoRoot
	}
	if conflict, cErr := s.findActiveWorkspaceConflictLocked(workspaces, record.Cwd, record.ProjectID, project.Kind, branch, repoRootFallback, record.WorkspaceID); cErr != nil {
		return ProjectRecord{}, WorkspaceRecord{}, cErr
	} else if conflict != nil {
		return ProjectRecord{}, WorkspaceRecord{}, conflict
	}

	if project.ArchivedAt != nil {
		project.ArchivedAt = nil
		if record.UpdatedAt != "" {
			project.UpdatedAt = record.UpdatedAt
		} else {
			project.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		projects[projectIndex] = project
		if err := txn.writeJSONArray(s.projectsPath(), projects); err != nil {
			return ProjectRecord{}, WorkspaceRecord{}, err
		}
	}
	workspaces[workspaceIndex] = record
	if err := txn.writeJSONArray(s.workspacesPath(), workspaces); err != nil {
		return ProjectRecord{}, WorkspaceRecord{}, err
	}
	if current.IsProjectlessScheduledRun() && !s.sharedDirectoryMatches(workspaces, current) {
		return ProjectRecord{}, WorkspaceRecord{}, errSharedDirectoryChanged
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
	list, err := s.listWorkspacesLocked()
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
	list, err := s.listWorkspacesLocked()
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
	list, err := s.listWorkspacesLocked()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].WorkspaceID == workspaceID {
			if list[i].IsScheduledLocalRun() {
				return nil, errScheduledArchive
			}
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
		if !ws.IsScheduledLocalRun() && pathutil.AreEquivalent(ws.Cwd, resolved) {
			return ws.WorkspaceID
		}
	}

	homeDir, _ := os.UserHomeDir()
	bestLen := 0
	bestID := ""
	for _, ws := range list {
		if !ws.IsActiveOrdinary() {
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
