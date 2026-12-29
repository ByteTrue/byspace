package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// ADR-0001: one active Workspace per Branch / directory per Host.
// Creating a second active workspace for a directory that already has one must be rejected with a
// structured WorkspaceConflictError pointing to the existing active workspace. Archiving the first
// workspace frees the directory for a new one.
func TestCreateWorkspaceForDirectoryRejectsDuplicateActiveWorkspace(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()

	firstProject, first, err := s.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateWorkspaceForDirectory(dir, ""); err == nil {
		t.Fatal("expected duplicate active workspace creation to be rejected")
	} else {
		var conflict *WorkspaceConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("expected *WorkspaceConflictError, got %T: %v", err, err)
		}
		if conflict.Code != WorkspaceConflictAlreadyExists {
			t.Fatalf("conflict code = %q, want %q", conflict.Code, WorkspaceConflictAlreadyExists)
		}
		if conflict.ExistingWorkspaceID != first.WorkspaceID {
			t.Fatalf("existingWorkspaceId = %q, want %q", conflict.ExistingWorkspaceID, first.WorkspaceID)
		}
	}

	// Archiving the existing workspace clears the slot so a fresh workspace can be created.
	archivedAt := "2026-02-01T00:00:00Z"
	first.ArchivedAt = &archivedAt
	if err := s.UpsertWorkspace(first); err != nil {
		t.Fatal(err)
	}
	secondProject, second, err := s.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatalf("create after archive failed: %v", err)
	}
	if second.WorkspaceID == first.WorkspaceID {
		t.Fatalf("expected new workspace id after archive, got %q", second.WorkspaceID)
	}
	if secondProject.ProjectID != firstProject.ProjectID {
		t.Fatalf("project forked: %q vs %q", firstProject.ProjectID, secondProject.ProjectID)
	}
}

// A non-Git project may have at most one active workspace even when another subdirectory path is
// passed alongside its projectID.
func TestCreateWorkspaceForDirectoryRejectsSecondActiveWorkspaceInNonGitProject(t *testing.T) {
	s := New(t.TempDir())
	root := t.TempDir()
	other := t.TempDir()

	project, first, err := s.CreateWorkspaceForDirectory(root, "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.CreateWorkspaceForDirectory(other, project.ProjectID)
	var conflict *WorkspaceConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("expected *WorkspaceConflictError, got %T: %v", err, err)
	}
	if conflict.Code != WorkspaceConflictAlreadyExists || conflict.ExistingWorkspaceID != first.WorkspaceID {
		t.Fatalf("unexpected conflict: %+v", conflict)
	}
}

// DeriveWorkspaceDisplayName names the new workspace directly from runtime state without any
// standalone title field.
func TestCreateWorkspaceForDirectoryDerivesDisplayName(t *testing.T) {
	s := New(t.TempDir())
	dirA := filepath.Join(t.TempDir(), "alpha-folder")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}

	_, ws, err := s.CreateWorkspaceForDirectory(dirA, "")
	if err != nil {
		t.Fatal(err)
	}
	if ws.DisplayName != "alpha-folder" {
		t.Fatalf("displayName = %q, want %q", ws.DisplayName, "alpha-folder")
	}
}

func TestEnsureProjectForWorktreeLeavesZeroWorkspaces(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()

	prj, err := s.EnsureProjectForWorktree(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if prj.ProjectID == "" {
		t.Fatal("expected project id")
	}
	workspaces, err := s.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 0 {
		t.Fatalf("workspaces = %d, want 0", len(workspaces))
	}
}

func TestFindActiveWorkspaceConflictDetectsBranchWhenWorktreeDirMissing(t *testing.T) {
	s := New(t.TempDir())
	repoRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repoRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	branch := "feature/conflict"

	prj, err := s.FindOrCreateProjectForDirectory(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	if prj.Kind != "git" {
		t.Fatalf("project kind = %q, want git", prj.Kind)
	}
	if err := s.UpsertWorkspace(WorkspaceRecord{
		WorkspaceID: "ws_active",
		ProjectID:   prj.ProjectID,
		Cwd:         filepath.Join(t.TempDir(), "active-wt"),
		Kind:        "worktree",
		DisplayName: branch,
		Branch:      &branch,
		CreatedAt:   "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	deletedDir := filepath.Join(t.TempDir(), "deleted-wt")
	conflict, err := s.FindActiveWorkspaceConflict(deletedDir, prj.ProjectID, prj.Kind, branch, repoRoot, "ws_archived")
	if err != nil {
		t.Fatal(err)
	}
	if conflict == nil || conflict.Code != WorkspaceConflictBranchOccupied || conflict.ExistingWorkspaceID != "ws_active" {
		t.Fatalf("conflict = %+v, want branch_already_occupied for ws_active", conflict)
	}
}

// A named project is reused rather than re-derived from the directory.
func TestCreateWorkspaceForDirectoryHonoursProjectID(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()

	project, err := s.FindOrCreateProjectForDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}

	got, ws, err := s.CreateWorkspaceForDirectory(dir, project.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProjectID != project.ProjectID || ws.ProjectID != project.ProjectID {
		t.Fatalf("project = %q / %q, want %q", got.ProjectID, ws.ProjectID, project.ProjectID)
	}

	if _, _, err := s.CreateWorkspaceForDirectory(dir, "prj_missing"); err == nil {
		t.Fatal("an unknown project id must be rejected")
	}
}

// An archived project the client names explicitly is reopened, not rejected.
//
// project.list hides archived projects, but a projectId still reaches workspace.create from routes
// and workspace descriptors the client cached earlier, so refusing with a bare "archived project"
// error leaves the user with a directory they can see and no way to open a workspace in it.
// EnsureWorkspaceForCwd already unarchives the owning project when an archived workspace is
// reopened, for the same reason: the sidebar does not render an archived project.
func TestCreateWorkspaceForDirectoryReopensArchivedProject(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()

	project, first, err := s.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}

	archivedAt := "2026-02-01T00:00:00Z"
	first.ArchivedAt = &archivedAt
	if err := s.UpsertWorkspace(first); err != nil {
		t.Fatal(err)
	}
	project.ArchivedAt = &archivedAt
	if err := s.UpsertProject(project); err != nil {
		t.Fatal(err)
	}

	got, ws, err := s.CreateWorkspaceForDirectory(dir, project.ProjectID)
	if err != nil {
		t.Fatalf("creating a workspace in an explicitly named archived project failed: %v", err)
	}
	if got.ProjectID != project.ProjectID || ws.ProjectID != project.ProjectID {
		t.Fatalf("project = %q / %q, want %q", got.ProjectID, ws.ProjectID, project.ProjectID)
	}
	if got.ArchivedAt != nil {
		t.Fatalf("returned project is still archived: %v", *got.ArchivedAt)
	}

	projects, err := s.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	var stored *ProjectRecord
	for i := range projects {
		if projects[i].ProjectID == project.ProjectID {
			stored = &projects[i]
		}
	}
	if stored == nil {
		t.Fatalf("project %q disappeared", project.ProjectID)
	}
	if stored.ArchivedAt != nil {
		t.Fatalf("persisted project is still archived: %v", *stored.ArchivedAt)
	}
}

// The worktree flow resolves its project through EnsureProjectForWorktree, so naming an archived
// project there reopens it the same way.
func TestEnsureProjectForWorktreeReopensArchivedProject(t *testing.T) {
	s := New(t.TempDir())
	root := t.TempDir()

	project, err := s.FindOrCreateProjectForDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt := "2026-02-01T00:00:00Z"
	project.ArchivedAt = &archivedAt
	if err := s.UpsertProject(project); err != nil {
		t.Fatal(err)
	}

	got, err := s.EnsureProjectForWorktree(root, project.ProjectID)
	if err != nil {
		t.Fatalf("resolving an archived project for a worktree failed: %v", err)
	}
	if got.ArchivedAt != nil {
		t.Fatalf("returned project is still archived: %v", *got.ArchivedAt)
	}
	projects, err := s.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	for _, prj := range projects {
		if prj.ProjectID == project.ProjectID && prj.ArchivedAt != nil {
			t.Fatalf("persisted project is still archived: %v", *prj.ArchivedAt)
		}
	}
}

// A rejected create leaves the named project archived: reopening it is a side effect of going ahead,
// not of asking.
func TestCreateWorkspaceForDirectoryKeepsProjectArchivedWhenConflictRejectsTheCreate(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()

	project, err := s.FindOrCreateProjectForDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertWorkspace(WorkspaceRecord{
		WorkspaceID: "ws_active",
		ProjectID:   project.ProjectID,
		Cwd:         dir,
		Kind:        "directory",
		DisplayName: "active",
		CreatedAt:   "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	archivedAt := "2026-02-01T00:00:00Z"
	project.ArchivedAt = &archivedAt
	if err := s.UpsertProject(project); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.CreateWorkspaceForDirectory(dir, project.ProjectID); err == nil {
		t.Fatal("expected the active workspace in this directory to reject the create")
	}
	projects, err := s.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	for _, prj := range projects {
		if prj.ProjectID == project.ProjectID && prj.ArchivedAt == nil {
			t.Fatal("a rejected create unarchived the project")
		}
	}
}

func TestCreateWorkspaceForDirectoryDoesNotCreateOrphanProjectOnConflict(t *testing.T) {
	s := New(t.TempDir())
	repoRoot := t.TempDir()
	worktreeDir := t.TempDir()

	prj, err := s.FindOrCreateProjectForDirectory(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertWorkspace(WorkspaceRecord{
		WorkspaceID:  "ws_wt",
		ProjectID:    prj.ProjectID,
		Cwd:          worktreeDir,
		Kind:         "worktree",
		DisplayName:  "wt-branch",
		WorktreeRoot: &worktreeDir,
		MainRepoRoot: &repoRoot,
		CreatedAt:    "2026-01-01T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	if _, _, err := s.CreateWorkspaceForDirectory(worktreeDir, ""); err == nil {
		t.Fatal("expected duplicate worktree directory creation to fail")
	}
	projects, err := s.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].ProjectID != prj.ProjectID {
		t.Fatalf("projects = %+v, want only original %q", projects, prj.ProjectID)
	}
}

func TestScheduledDirectoryPlacementSurvivesOrdinaryOpen(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()
	source := WorkspaceRecord{WorkspaceID: NewWorkspaceID(), Cwd: dir, Kind: "directory", IsBySpaceOwnedDirectory: true}
	if err := s.UpsertWorkspace(source); err != nil {
		t.Fatal(err)
	}
	project, run, err := s.CreateScheduledLocalWorkspaceWithProject(dir, "kept")
	if err != nil {
		t.Fatal(err)
	}
	if project.ProjectID != "" {
		t.Fatalf("unexpected project %+v", project)
	}
	if !run.IsProjectlessDirectory() {
		t.Fatalf("missing standalone placement %+v", run)
	}
	claimsFiles := run.IsManagedDirectory() || run.ownsFiles()
	if claimsFiles {
		t.Fatal("scheduled sibling acquired file ownership")
	}
	if _, _, err := s.CreateWorkspaceForDirectory(dir, ""); err == nil {
		t.Fatal("duplicate ordinary directory allowed")
	}
	plan, err := s.PlanWorkspaceArchive([]WorkspaceRecord{run}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const stamp = "2026-01-01T00:00:00Z"
	archived, err := s.CommitArchive(plan, stamp)
	if err != nil {
		t.Fatal(err)
	}
	// A managed flag at an arbitrary external path does not prove an allocation.
	if _, _, err := s.RestoreWorkspace(archived.Workspaces[0]); !errors.Is(err, errSharedDirectoryChanged) {
		t.Fatalf("unverified shared directory: %v", err)
	}
	if _, err := s.ArchiveWorkspace(source.WorkspaceID, stamp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateWorkspaceForDirectory(dir, ""); err != nil {
		t.Fatal(err)
	}
	records, err := s.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, ws := range records {
		if ws.WorkspaceID != run.WorkspaceID {
			continue
		}
		if ws.ProjectID != "" {
			t.Errorf("ordinary open moved archived run into %s", ws.ProjectID)
		}
		if ws.ArchivedAt == nil {
			t.Error("ordinary open revived archived run")
		}
		return
	}
	t.Fatal("archived run missing")
}

func TestScheduledDirectoryRejectsUnknownSource(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()
	orphan := WorkspaceRecord{WorkspaceID: NewWorkspaceID(), Cwd: dir, Kind: "directory"}
	if err := s.UpsertWorkspace(orphan); err != nil {
		t.Fatal(err)
	}
	if orphan.IsProjectlessDirectory() {
		t.Fatal("orphan classified as standalone")
	}
	if _, err := s.CreateScheduledLocalWorkspace(dir, "orphan"); err == nil {
		t.Fatal("accepted orphan")
	}
	orphan.ProjectID = NewProjectID()
	orphan.Labels = []string{HomeWorkspaceLabel}
	if err := s.UpsertWorkspace(orphan); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateScheduledLocalWorkspace(dir, "home"); err == nil {
		t.Fatal("accepted unavailable Home project")
	}
}

func TestScheduledDirectoryFreshPathCreatesProject(t *testing.T) {
	s := New(t.TempDir())
	project, ws, err := s.CreateScheduledLocalWorkspaceWithProject(t.TempDir(), "fresh")
	if err != nil {
		t.Fatal(err)
	}
	mismatch := project.ProjectID == "" || ws.ProjectID != project.ProjectID
	if mismatch {
		t.Fatalf("unexpected fresh placement %+v %+v", project, ws)
	}
	if ws.IsProjectlessDirectory() {
		t.Fatal("fresh project classified as standalone")
	}
}

func TestScheduledDirectoryRejectsLabelOnlyHome(t *testing.T) {
	s := New(t.TempDir())
	dir := t.TempDir()
	_, owner, err := s.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	owner.Labels = []string{HomeWorkspaceLabel}
	if err := s.UpsertWorkspace(owner); err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateScheduledLocalWorkspace(dir, "label-only")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.PlanWorkspaceArchive([]WorkspaceRecord{run}, nil)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := s.CommitArchive(plan, "2026-01-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RestoreWorkspace(archived.Workspaces[0]); !errors.Is(err, errSharedDirectoryChanged) {
		t.Fatalf("label-only owner recovery: %v", err)
	}
}
