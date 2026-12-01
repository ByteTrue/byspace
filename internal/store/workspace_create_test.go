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

	firstProject, first, err := s.CreateWorkspaceForDirectory(dir, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.CreateWorkspaceForDirectory(dir, "", ""); err == nil {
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
	secondProject, second, err := s.CreateWorkspaceForDirectory(dir, "", "")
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

	project, first, err := s.CreateWorkspaceForDirectory(root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = s.CreateWorkspaceForDirectory(other, "", project.ProjectID)
	var conflict *WorkspaceConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("expected *WorkspaceConflictError, got %T: %v", err, err)
	}
	if conflict.Code != WorkspaceConflictAlreadyExists || conflict.ExistingWorkspaceID != first.WorkspaceID {
		t.Fatalf("unexpected conflict: %+v", conflict)
	}
}

// An explicit title is stored on the new record; a blank one leaves the derived name in place.
func TestCreateWorkspaceForDirectoryAppliesTitle(t *testing.T) {
	s := New(t.TempDir())
	dirA := t.TempDir()
	dirB := t.TempDir()

	_, titled, err := s.CreateWorkspaceForDirectory(dirA, "  named by prompt  ", "")
	if err != nil {
		t.Fatal(err)
	}
	if titled.Title == nil || *titled.Title != "named by prompt" {
		t.Fatalf("title = %v", titled.Title)
	}

	_, untitled, err := s.CreateWorkspaceForDirectory(dirB, "   ", "")
	if err != nil {
		t.Fatal(err)
	}
	if untitled.Title != nil {
		t.Fatalf("blank title stored as %q", *untitled.Title)
	}
	if untitled.DisplayName == "" {
		t.Fatal("derived display name is empty")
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

	got, ws, err := s.CreateWorkspaceForDirectory(dir, "", project.ProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProjectID != project.ProjectID || ws.ProjectID != project.ProjectID {
		t.Fatalf("project = %q / %q, want %q", got.ProjectID, ws.ProjectID, project.ProjectID)
	}

	if _, _, err := s.CreateWorkspaceForDirectory(dir, "", "prj_missing"); err == nil {
		t.Fatal("an unknown project id must be rejected")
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

	if _, _, err := s.CreateWorkspaceForDirectory(worktreeDir, "", ""); err == nil {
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
