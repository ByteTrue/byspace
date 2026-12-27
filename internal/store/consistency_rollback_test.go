package store

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/home"
)

func base64Data(t *testing.T, side uint32, size int) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(squarePNG(side, size))
}

func failWriteOnce(st *Store, match func(path string, data []byte) bool) {
	previous := st.core.writeFile
	remaining := 1
	st.core.writeFile = func(path string, data []byte, perm os.FileMode) error {
		if remaining > 0 && match(path, data) {
			remaining--
			return errors.New("injected write failure")
		}
		if previous != nil {
			return previous(path, data, perm)
		}
		return home.WriteAtomic(path, data, perm)
	}
}

func failFileOnce(st *Store, base string) {
	failWriteOnce(st, func(path string, _ []byte) bool {
		return filepath.Base(path) == base
	})
}

func TestEnsureWorkspaceForCwdRollsBackNewProjectWhenWorkspaceWriteFails(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	failFileOnce(st, "workspaces.json")
	if _, _, err := st.EnsureWorkspaceForCwd(dir); err == nil {
		t.Fatal("EnsureWorkspaceForCwd reported success after workspace write failed")
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 0 {
		t.Fatalf("failed create left an orphan project: %+v", projects)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 0 {
		t.Fatalf("failed create left a workspace: %+v", workspaces)
	}

	project, workspace, err := st.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	if project.ProjectID == "" || workspace.WorkspaceID == "" {
		t.Fatalf("retry returned empty ids: %+v %+v", project, workspace)
	}
}

func TestEnsureWorkspaceForCwdRestoreRollsBackProjectWhenWorkspaceWriteFails(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	project, workspace, err := st.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatal(err)
	}
	archived := "2026-01-01T00:00:00Z"
	project.ArchivedAt = &archived
	workspace.ArchivedAt = &archived
	if err := st.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertWorkspace(workspace); err != nil {
		t.Fatal(err)
	}

	failFileOnce(st, "workspaces.json")
	if _, _, err := st.EnsureWorkspaceForCwd(dir); err == nil {
		t.Fatal("EnsureWorkspaceForCwd reported success after restore write failed")
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].ArchivedAt == nil {
		t.Fatalf("failed restore unarchived the project: %+v", projects)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].ArchivedAt == nil {
		t.Fatalf("failed restore changed the workspace: %+v", workspaces)
	}

	restoredProject, restoredWorkspace, err := st.EnsureWorkspaceForCwd(dir)
	if err != nil {
		t.Fatalf("restore retry failed: %v", err)
	}
	if restoredProject.ArchivedAt != nil || restoredWorkspace.ArchivedAt != nil {
		t.Fatalf("retry did not restore: %+v %+v", restoredProject, restoredWorkspace)
	}
}

func TestCreateWorkspaceForDirectoryRollsBackNewProjectWhenWorkspaceWriteFails(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	failFileOnce(st, "workspaces.json")
	if _, _, err := st.CreateWorkspaceForDirectory(dir, ""); err == nil {
		t.Fatal("CreateWorkspaceForDirectory reported success after workspace write failed")
	}
	if projects, err := st.ListProjects(); err != nil || len(projects) != 0 {
		t.Fatalf("failed create left projects: %+v, %v", projects, err)
	}
	if workspaces, err := st.ListWorkspaces(); err != nil || len(workspaces) != 0 {
		t.Fatalf("failed create left workspaces: %+v, %v", workspaces, err)
	}
}

func TestCreateWorkspaceForDirectoryRollsBackReopenedProjectWhenWorkspaceWriteFails(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	project, workspace, err := st.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	archived := "2026-01-01T00:00:00Z"
	workspace.ArchivedAt = &archived
	project.ArchivedAt = &archived
	if err := st.UpsertWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProject(project); err != nil {
		t.Fatal(err)
	}

	failFileOnce(st, "workspaces.json")
	if _, _, err := st.CreateWorkspaceForDirectory(dir, project.ProjectID); err == nil {
		t.Fatal("CreateWorkspaceForDirectory reported success after workspace write failed")
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].ArchivedAt == nil {
		t.Fatalf("failed create unarchived the project: %+v", projects)
	}
	if workspaces, err := st.ListWorkspaces(); err != nil || len(workspaces) != 1 || workspaces[0].ArchivedAt == nil {
		t.Fatalf("failed create changed workspaces: %+v, %v", workspaces, err)
	}
}

func TestEnsureHomeWorkspaceRollsBackProjectWhenWorkspaceWriteFails(t *testing.T) {
	homeDir := t.TempDir()
	st := New(homeDir)
	failFileOnce(st, "workspaces.json")
	if err := st.EnsureHomeWorkspaceAt("srv_x", filepath.Join(homeDir, "chief")); err == nil {
		t.Fatal("EnsureHomeWorkspaceAt reported success after workspace write failed")
	}
	if projects, err := st.ListProjects(); err != nil || len(projects) != 0 {
		t.Fatalf("failed bootstrap left projects: %+v, %v", projects, err)
	}
	if workspaces, err := st.ListWorkspaces(); err != nil || len(workspaces) != 0 {
		t.Fatalf("failed bootstrap left workspaces: %+v, %v", workspaces, err)
	}
}

func TestEnsureHomeWorkspaceMoveRollsBackRegistriesWhenAgentWriteFails(t *testing.T) {
	homeDir := t.TempDir()
	st := New(homeDir)
	firstCwd := filepath.Join(homeDir, "chief-one")
	if err := st.EnsureHomeWorkspaceAt("srv_x", firstCwd); err != nil {
		t.Fatal(err)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil || len(workspaces) != 1 {
		t.Fatalf("workspaces = %+v, %v", workspaces, err)
	}
	homeWorkspace := workspaces[0]
	agent := AgentRecord{ID: "chief-agent", Provider: "mock", Cwd: firstCwd, WorkspaceID: homeWorkspace.WorkspaceID, LastStatus: "idle"}
	if err := st.UpsertAgent(agent); err != nil {
		t.Fatal(err)
	}

	secondCwd := filepath.Join(homeDir, "chief-two")
	failWriteOnce(st, func(path string, data []byte) bool {
		return strings.Contains(path, "agents") && strings.Contains(string(data), `"chief-agent"`)
	})
	if err := st.EnsureHomeWorkspaceAt("srv_x", secondCwd); err == nil {
		t.Fatal("EnsureHomeWorkspaceAt reported success after agent move failed")
	}
	workspaces, err = st.ListWorkspaces()
	if err != nil || len(workspaces) != 1 || !samePath(workspaces[0].Cwd, firstCwd) {
		t.Fatalf("failed move changed workspace: %+v, %v", workspaces, err)
	}
	saved, err := st.GetAgent("chief-agent")
	if err != nil || saved == nil || !samePath(saved.Cwd, firstCwd) {
		t.Fatalf("failed move changed agent: %+v, %v", saved, err)
	}
	agents, err := st.ListAgents()
	if err != nil || len(agents) != 1 {
		t.Fatalf("failed move duplicated agent: %+v, %v", agents, err)
	}

	if err := st.EnsureHomeWorkspaceAt("srv_x", secondCwd); err != nil {
		t.Fatalf("retry failed: %v", err)
	}
	workspaces, err = st.ListWorkspaces()
	if err != nil || len(workspaces) != 1 || !samePath(workspaces[0].Cwd, secondCwd) {
		t.Fatalf("retry workspace = %+v, %v", workspaces, err)
	}
	saved, err = st.GetAgent("chief-agent")
	if err != nil || saved == nil || !samePath(saved.Cwd, secondCwd) {
		t.Fatalf("retry agent = %+v, %v", saved, err)
	}
	agents, err = st.ListAgents()
	if err != nil || len(agents) != 1 {
		t.Fatalf("retry duplicated agent: %+v, %v", agents, err)
	}
}

func samePath(left, right string) bool {
	leftAbs, leftErr := filepath.Abs(left)
	rightAbs, rightErr := filepath.Abs(right)
	if leftErr != nil || rightErr != nil {
		return left == right
	}
	return strings.EqualFold(filepath.Clean(leftAbs), filepath.Clean(rightAbs))
}

func TestRestoreWorkspaceRollsBackProjectWhenWorkspaceWriteFails(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	project, workspace, err := st.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	archived := "2026-01-01T00:00:00Z"
	workspace.ArchivedAt = &archived
	project.ArchivedAt = &archived
	if err := st.UpsertWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	workspace.UpdatedAt = "2026-02-01T00:00:00Z"

	failFileOnce(st, "workspaces.json")
	if _, _, err := st.RestoreWorkspace(workspace); err == nil {
		t.Fatal("RestoreWorkspace reported success after workspace write failed")
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].ArchivedAt == nil {
		t.Fatalf("failed restore unarchived the project: %+v", projects)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].ArchivedAt == nil {
		t.Fatalf("failed restore changed the workspace: %+v", workspaces)
	}

	restoredProject, restoredWorkspace, err := st.RestoreWorkspace(workspace)
	if err != nil {
		t.Fatalf("restore retry failed: %v", err)
	}
	if restoredProject.ArchivedAt != nil || restoredWorkspace.ArchivedAt != nil {
		t.Fatalf("restore retry result = %+v %+v", restoredProject, restoredWorkspace)
	}
}

func TestRestoreWorkspaceRejectsConflictWithoutChangingFiles(t *testing.T) {
	st := New(t.TempDir())
	dir := t.TempDir()
	project, oldWorkspace, err := st.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	archived := "2026-01-01T00:00:00Z"
	oldWorkspace.ArchivedAt = &archived
	if err := st.UpsertWorkspace(oldWorkspace); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateWorkspaceForDirectory(dir, project.ProjectID); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(st.core.homeDir, "projects", "workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RestoreWorkspace(oldWorkspace); err == nil {
		t.Fatal("RestoreWorkspace accepted a conflicting active workspace")
	} else {
		var conflict *WorkspaceConflictError
		if !errors.As(err, &conflict) || conflict.Code != WorkspaceConflictAlreadyExists {
			t.Fatalf("restore conflict = %T %v", err, err)
		}
	}
	after, err := os.ReadFile(filepath.Join(st.core.homeDir, "projects", "workspaces.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("conflicting restore rewrote workspaces:\nbefore: %s\nafter: %s", before, after)
	}
}

func TestProjectIconUpdateRollsBackStoredBytesWhenProjectWriteFails(t *testing.T) {
	st, project := newIconStore(t)
	firstData := base64Data(t, 32, 64)
	first, err := st.SetProjectCustomIcon(project.ProjectID, false, firstData)
	if err != nil {
		t.Fatal(err)
	}
	beforeSnapshot := st.ProjectIconSnapshot(first)
	beforeBytes, err := os.ReadFile(st.customIconPath(project.ProjectID))
	if err != nil {
		t.Fatal(err)
	}

	secondData := base64Data(t, 64, 128)
	failFileOnce(st, "projects.json")
	if _, err := st.SetProjectCustomIcon(project.ProjectID, false, secondData); err == nil {
		t.Fatal("SetProjectCustomIcon reported success after project write failed")
	}
	afterBytes, err := os.ReadFile(st.customIconPath(project.ProjectID))
	if err != nil {
		t.Fatal(err)
	}
	if string(afterBytes) != string(beforeBytes) {
		t.Fatalf("failed icon update changed stored bytes: got %d bytes, want %d", len(afterBytes), len(beforeBytes))
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].CustomIconRevision == nil || *projects[0].CustomIconRevision != *first.CustomIconRevision {
		t.Fatalf("failed icon update changed project record: %+v", projects)
	}
	if afterSnapshot := st.ProjectIconSnapshot(projects[0]); afterSnapshot.Revision != beforeSnapshot.Revision {
		t.Fatalf("snapshot changed after failed update: %q vs %q", afterSnapshot.Revision, beforeSnapshot.Revision)
	}

	failFileOnce(st, "projects.json")
	if _, err := st.SetProjectCustomIcon(project.ProjectID, true, ""); err == nil {
		t.Fatal("SetProjectCustomIcon(automatic) reported success after project write failed")
	}
	restoredBytes, err := os.ReadFile(st.customIconPath(project.ProjectID))
	if err != nil {
		t.Fatalf("failed automatic update removed stored icon: %v", err)
	}
	if string(restoredBytes) != string(beforeBytes) {
		t.Fatalf("failed automatic update changed stored bytes")
	}
}

func TestRestoreWorkspacePreservesConcurrentLabelDelete(t *testing.T) {
	st := New(t.TempDir())
	_, ws, err := st.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	assign(t, st, ws.WorkspaceID, "Urgent", "red", true)
	ws.Labels = []string{"Urgent"}
	stamp := "2026-01-01T00:00:00Z"
	ws.ArchivedAt = &stamp
	if err := st.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteLabel("Urgent"); err != nil {
		t.Fatal(err)
	}
	_, restored, err := st.RestoreWorkspace(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Labels) != 0 || len(labelsOf(t, st, ws.WorkspaceID)) != 0 {
		t.Fatalf("restore revived deleted labels: %v", restored.Labels)
	}
}
