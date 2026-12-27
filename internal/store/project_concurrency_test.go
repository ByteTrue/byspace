package store

import (
	"errors"
	"sync"
	"testing"
)

func TestConcurrentEnsureWorkspaceForCwdCreatesOneProjectAndWorkspace(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	const workers = 16

	type result struct {
		project   ProjectRecord
		workspace WorkspaceRecord
		err       error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			project, workspace, err := st.EnsureWorkspaceForCwd(dir)
			results <- result{project: project, workspace: workspace, err: err}
		}()
	}
	wg.Wait()
	close(results)

	var projectID, workspaceID string
	for res := range results {
		if res.err != nil {
			t.Fatalf("EnsureWorkspaceForCwd: %v", res.err)
		}
		if projectID == "" {
			projectID = res.project.ProjectID
			workspaceID = res.workspace.WorkspaceID
		}
		if res.project.ProjectID != projectID || res.workspace.WorkspaceID != workspaceID {
			t.Fatalf("concurrent call returned a different project/workspace: %q/%q vs %q/%q",
				res.project.ProjectID, res.workspace.WorkspaceID, projectID, workspaceID)
		}
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 {
		t.Fatalf("projects = %d, want 1: %+v", len(projects), projects)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 {
		t.Fatalf("workspaces = %d, want 1: %+v", len(workspaces), workspaces)
	}
}

func TestConcurrentCreateWorkspaceForDirectoryAllowsOnlyOneActive(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	const workers = 16

	type result struct {
		workspace WorkspaceRecord
		err       error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, workspace, err := st.CreateWorkspaceForDirectory(dir, "")
			results <- result{workspace: workspace, err: err}
		}()
	}
	wg.Wait()
	close(results)

	var winner WorkspaceRecord
	successes := 0
	conflicts := 0
	for res := range results {
		if res.err == nil {
			successes++
			winner = res.workspace
			continue
		}
		var conflict *WorkspaceConflictError
		if !errors.As(res.err, &conflict) {
			t.Fatalf("expected WorkspaceConflictError, got %T: %v", res.err, res.err)
		}
		conflicts++
		if conflict.ExistingWorkspaceID == "" {
			t.Fatalf("conflict did not name the active workspace: %+v", conflict)
		}
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, workers-1)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].WorkspaceID != winner.WorkspaceID {
		t.Fatalf("workspaces = %+v, want only winner %q", workspaces, winner.WorkspaceID)
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 {
		t.Fatalf("projects = %d, want 1: %+v", len(projects), projects)
	}
}

func TestConcurrentUpsertWorkspaceKeepsOneActiveWorkspacePerDirectory(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	const workers = 12
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			errs <- st.UpsertWorkspace(WorkspaceRecord{
				WorkspaceID: "wks_" + string(rune('a'+index)),
				ProjectID:   "",
				Cwd:         dir,
				Kind:        "directory",
				DisplayName: "dir",
				CreatedAt:   "2026-01-01T00:00:00Z",
				UpdatedAt:   "2026-01-01T00:00:00Z",
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	successes := 0
	conflicts := 0
	for err := range errs {
		if err == nil {
			successes++
			continue
		}
		var conflict *WorkspaceConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("unexpected error: %T %v", err, err)
		}
		conflicts++
	}
	if successes != 1 || conflicts != workers-1 {
		t.Fatalf("successes=%d conflicts=%d, want 1/%d", successes, conflicts, workers-1)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 {
		t.Fatalf("workspaces = %+v, want 1", workspaces)
	}
}

func TestConcurrentFindOrCreateProjectForDirectorySharesOneProject(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	const workers = 16

	ids := make(chan string, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			project, err := st.FindOrCreateProjectForDirectory(dir)
			if err != nil {
				errs <- err
				return
			}
			ids <- project.ProjectID
		}()
	}
	wg.Wait()
	close(ids)
	close(errs)
	for err := range errs {
		t.Fatalf("FindOrCreateProjectForDirectory: %v", err)
	}
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		}
		if id != first {
			t.Fatalf("project ids diverged: %q vs %q", id, first)
		}
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 {
		t.Fatalf("projects = %d, want 1: %+v", len(projects), projects)
	}
}
