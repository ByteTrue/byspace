package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeBOMJSON(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	raw = append([]byte{0xEF, 0xBB, 0xBF}, raw...)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Editors on Windows save JSON with a UTF-8 BOM. Every persisted domain must read those records
// instead of reporting the file as damaged or silently skipping it.
func TestStoreReadsUTF8BOMPrefixedRecords(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	cwd := t.TempDir()
	project := ProjectRecord{
		ProjectID: "prj_bom", RootPath: cwd, Kind: "non_git", DisplayName: "bom",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	workspace := WorkspaceRecord{
		WorkspaceID: "wks_bom", ProjectID: project.ProjectID, Cwd: cwd, Kind: "directory", DisplayName: "bom",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}
	catalog := LabelCatalog{
		Generation: "gen_1", HeadSeq: 4,
		Labels: []LabelDefinition{{Name: "Urgent", Color: "red"}},
	}
	agent := AgentRecord{
		ID: "agent_bom", Provider: "mock", Cwd: cwd, WorkspaceID: workspace.WorkspaceID,
		Labels: map[string]string{"team": "core"}, LastStatus: "idle",
		CreatedAt: "2026-01-01T00:00:00Z", UpdatedAt: "2026-01-01T00:00:00Z",
	}

	writeBOMJSON(t, filepath.Join(home, "projects", "projects.json"), []ProjectRecord{project})
	writeBOMJSON(t, filepath.Join(home, "projects", "workspaces.json"), []WorkspaceRecord{workspace})
	writeBOMJSON(t, filepath.Join(home, "projects", "labels.json"), catalog)
	writeBOMJSON(t, filepath.Join(home, "agents", ProjectDirNameFromCwd(cwd), agent.ID+".json"), agent)

	projects, err := st.ListProjects()
	if err != nil || len(projects) != 1 || projects[0].ProjectID != project.ProjectID {
		t.Fatalf("projects = %+v, %v", projects, err)
	}
	workspaces, err := st.ListWorkspaces()
	if err != nil || len(workspaces) != 1 || workspaces[0].WorkspaceID != workspace.WorkspaceID {
		t.Fatalf("workspaces = %+v, %v", workspaces, err)
	}
	labels, err := st.LoadLabelCatalog()
	if err != nil || labels.Generation != catalog.Generation || labels.HeadSeq != catalog.HeadSeq || len(labels.Labels) != 1 {
		t.Fatalf("labels = %+v, %v", labels, err)
	}
	gotAgent, err := st.GetAgent(agent.ID)
	if err != nil || gotAgent == nil || gotAgent.ID != agent.ID || gotAgent.WorkspaceID != workspace.WorkspaceID {
		t.Fatalf("agent = %+v, %v", gotAgent, err)
	}
	if _, err := st.UpdateWorkspace(workspace.WorkspaceID, func(ws *WorkspaceRecord) error {
		ws.Title = new(string)
		*ws.Title = "edited"
		return nil
	}); err != nil {
		t.Fatalf("update BOM-prefixed workspace: %v", err)
	}
}

// A failed project write during Home bootstrapping used to be ignored, returning success and
// leaving a workspace that referenced a project that was never persisted.
func TestEnsureHomeWorkspaceSurfacesProjectStorageFailure(t *testing.T) {
	home := t.TempDir()
	blocked := filepath.Join(home, "projects", "projects.json")
	if err := os.MkdirAll(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	err := New(home).EnsureHomeWorkspaceAt("srv_x", filepath.Join(home, "chief"))
	if err == nil {
		t.Fatal("EnsureHomeWorkspaceAt ignored an unreadable projects registry")
	}
	if _, statErr := os.Stat(filepath.Join(home, "projects", "workspaces.json")); !os.IsNotExist(statErr) {
		t.Fatalf("workspace registry was written after project persistence failed: %v", statErr)
	}
}

// Deleting an agent must report a record that cannot be removed instead of claiming the delete
// succeeded.
func TestDeleteAgentSurfacesUnremovableRecord(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	cwd := t.TempDir()
	rec := AgentRecord{ID: "stuck", Provider: "mock", Cwd: cwd, LastStatus: "idle"}
	if err := st.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "agents", ProjectDirNameFromCwd(cwd), rec.ID+".json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "child", "marker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteAgent(rec.ID); err == nil {
		t.Fatal("DeleteAgent ignored a record that could not be removed")
	}
}

// Rebuilding the registry from surviving agents must not silently skip a workspace that failed to
// persist.
func TestRebuildWorkspaceRegistrySurfacesWorkspaceCreateFailure(t *testing.T) {
	home := t.TempDir()
	st := New(home)
	dir := filepath.Join(home, "work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertAgent(AgentRecord{ID: "a1", Provider: "mock", Cwd: dir, LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "projects", "projects.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RebuildWorkspaceRegistryFromAgents(); err == nil {
		t.Fatal("RebuildWorkspaceRegistryFromAgents hid the failed workspace create")
	}
}

// The compatibility entry point must also propagate a failed daemon config save.
func TestSaveDaemonConfigPropagatesStorageErrors(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "config.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := New(home).SaveDaemonConfig(map[string]any{"appendSystemPrompt": "not durable"}); err == nil {
		t.Fatal("SaveDaemonConfig returned nil after a failed write")
	}
}
