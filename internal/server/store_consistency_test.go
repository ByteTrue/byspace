package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestProjectRenamePropagatesStoreFailure(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := t.TempDir()
	project, err := srv.store.FindOrCreateProjectForDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	projectsPath := filepath.Join(srv.homeDir, "projects", "projects.json")
	if err := os.WriteFile(projectsPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleProjectRename(context.Background(), sink, []byte(`{"requestId":"rename","projectId":"`+project.ProjectID+`","customName":"New"}`))
	response := decodeLastSessionPayload(t, sink, "project.rename.response")
	if response["accepted"] != false || response["error"] == nil || response["error"] == "Project not found" {
		t.Fatalf("rename failure response = %+v", response)
	}
	if raw, err := os.ReadFile(projectsPath); err != nil || string(raw) != "{" {
		t.Fatalf("rename failure changed projects registry: %q, %v", raw, err)
	}
}

func TestWorkspacePinSetPropagatesStoreFailure(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	_, workspace, err := srv.store.CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	workspacesPath := filepath.Join(srv.homeDir, "projects", "workspaces.json")
	if err := os.WriteFile(workspacesPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleWorkspacePinSet(context.Background(), sink, []byte(`{"requestId":"pin","workspaceId":"`+workspace.WorkspaceID+`","pinned":true}`))
	response := decodeLastSessionPayload(t, sink, "workspace.pin.set.response")
	if response["accepted"] != false || response["error"] == nil || response["error"] == "Workspace not found" {
		t.Fatalf("pin failure response = %+v", response)
	}
	if raw, err := os.ReadFile(workspacesPath); err != nil || string(raw) != "{" {
		t.Fatalf("pin failure changed workspaces registry: %q, %v", raw, err)
	}
}

func TestRestoreWorkspaceReopensArchivedProject(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := t.TempDir()
	project, workspace, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	archived := "2026-01-01T00:00:00Z"
	workspace.ArchivedAt = &archived
	project.ArchivedAt = &archived
	if err := srv.store.UpsertWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	if err := srv.restoreWorkspace(context.Background(), workspace.WorkspaceID); err != nil {
		t.Fatalf("restoreWorkspace: %v", err)
	}
	projects, err := srv.store.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	var restoredProject *store.ProjectRecord
	for i := range projects {
		if projects[i].ProjectID == project.ProjectID {
			restoredProject = &projects[i]
		}
	}
	if restoredProject == nil || restoredProject.ArchivedAt != nil {
		t.Fatalf("project was not reopened: %+v", projects)
	}
	workspaces, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	var restoredWorkspace *store.WorkspaceRecord
	for i := range workspaces {
		if workspaces[i].WorkspaceID == workspace.WorkspaceID {
			restoredWorkspace = &workspaces[i]
		}
	}
	if restoredWorkspace == nil || restoredWorkspace.ArchivedAt != nil {
		t.Fatalf("workspace was not restored: %+v", workspaces)
	}
}

func TestWorkspaceSetupConsentFailureDoesNotRunSetup(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "byspace.json"), []byte(`{"setup":["echo hi"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, workspace, err := srv.store.CreateWorkspaceForDirectory(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	workspace.UntrustedSource = &store.UntrustedSource{Kind: "change_request", Forge: "github", Number: 1, HeadRepository: "fork/repo"}
	if err := srv.store.UpsertWorkspace(workspace); err != nil {
		t.Fatal(err)
	}
	workspacesPath := filepath.Join(srv.homeDir, "projects", "workspaces.json")
	if err := os.WriteFile(workspacesPath, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleWorkspaceSetupProject(context.Background(), sink, "workspace.setup.run.request", []byte(`{"requestId":"setup","workspaceId":"`+workspace.WorkspaceID+`"}`))
	response := decodeLastSessionPayload(t, sink, "workspace.setup.run.response")
	if response["started"] != false || response["error"] == nil || !strings.Contains(response["error"].(string), "parse") {
		t.Fatalf("setup failure response = %+v", response)
	}
}
