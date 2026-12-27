package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func decodeLastWorkspaceCreatePayload(t *testing.T, sink *recordingSink) map[string]any {
	t.Helper()
	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	for i := len(texts) - 1; i >= 0; i-- {
		var env struct {
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(texts[i]), &env); err == nil && env.Message.Type == "workspace.create.response" {
			return env.Message.Payload
		}
	}
	t.Fatalf("no workspace.create.response recorded in %d messages", len(texts))
	return nil
}

func TestProjectAddLeavesZeroWorkspacesAndWorktreeDoesNotMintLocalWorkspace(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)

	sink := &recordingSink{}
	addRaw, _ := json.Marshal(map[string]any{"requestId": "add_1", "cwd": repo})
	srv.handleProjectAdd(context.Background(), sink, addRaw)

	workspaces, err := srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 0 {
		t.Fatalf("expected 0 workspaces after project.add, got %d", len(workspaces))
	}

	projects, err := srv.store.ListProjects()
	if err != nil || len(projects) != 1 {
		t.Fatalf("projects = %+v, err = %v", projects, err)
	}

	wtSink := &recordingSink{}
	createRaw, _ := json.Marshal(map[string]any{
		"requestId": "wt_1",
		"source": map[string]any{
			"kind":         "worktree",
			"cwd":          repo,
			"projectId":    projects[0].ProjectID,
			"worktreeSlug": "feat-alpha",
			"action":       "branch-off",
		},
	})
	srv.handleWorkspaceCreate(context.Background(), wtSink, createRaw)
	resp := decodeLastWorkspaceCreatePayload(t, wtSink)
	if resp["error"] != nil {
		t.Fatalf("unexpected error: %+v", resp)
	}
	workspaces, err = srv.store.ListWorkspaces()
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaces) != 1 || workspaces[0].Kind != "worktree" {
		t.Fatalf("expected strictly 1 worktree workspace (no hidden local workspace), got %+v", workspaces)
	}
}

func TestWorkspaceCreateRejectsDuplicateDirectoryAndBranch(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)

	// 1. Create the single local checkout workspace.
	sink1 := &recordingSink{}
	raw1, _ := json.Marshal(map[string]any{
		"requestId": "local_1",
		"source":    map[string]any{"kind": "directory", "path": repo},
	})
	srv.handleWorkspaceCreate(context.Background(), sink1, raw1)
	resp1 := decodeLastWorkspaceCreatePayload(t, sink1)
	wsObj1, _ := resp1["workspace"].(map[string]any)
	if wsObj1 == nil {
		t.Fatalf("first local create failed: %+v", resp1)
	}
	localID, _ := wsObj1["id"].(string)
	projectID, _ := wsObj1["projectId"].(string)

	// 2. Second local create on the same checkout must be rejected with workspace_already_exists.
	sink2 := &recordingSink{}
	raw2, _ := json.Marshal(map[string]any{
		"requestId": "local_2",
		"source":    map[string]any{"kind": "directory", "path": repo, "projectId": projectID},
	})
	srv.handleWorkspaceCreate(context.Background(), sink2, raw2)
	resp2 := decodeLastWorkspaceCreatePayload(t, sink2)
	if resp2["workspace"] != nil || resp2["errorCode"] != store.WorkspaceConflictAlreadyExists || resp2["existingWorkspaceId"] != localID {
		t.Fatalf("duplicate local create response = %+v, want errorCode=%s existingWorkspaceId=%s", resp2, store.WorkspaceConflictAlreadyExists, localID)
	}

	// 3. Creating a worktree for an already-occupied branch must be rejected with branch_already_occupied.
	wtSink1 := &recordingSink{}
	wtRaw1, _ := json.Marshal(map[string]any{
		"requestId": "wt_1",
		"source": map[string]any{
			"kind":         "worktree",
			"cwd":          repo,
			"projectId":    projectID,
			"worktreeSlug": "feat-occupied",
			"action":       "branch-off",
		},
	})
	srv.handleWorkspaceCreate(context.Background(), wtSink1, wtRaw1)
	wtResp1 := decodeLastWorkspaceCreatePayload(t, wtSink1)
	wtObj1, _ := wtResp1["workspace"].(map[string]any)
	if wtObj1 == nil {
		t.Fatalf("first worktree create failed: %+v", wtResp1)
	}
	wtID, _ := wtObj1["id"].(string)

	wtSink2 := &recordingSink{}
	wtRaw2, _ := json.Marshal(map[string]any{
		"requestId": "wt_2",
		"source": map[string]any{
			"kind":      "worktree",
			"cwd":       repo,
			"projectId": projectID,
			"action":    "checkout",
			"refName":   "feat-occupied",
		},
	})
	srv.handleWorkspaceCreate(context.Background(), wtSink2, wtRaw2)
	wtResp2 := decodeLastWorkspaceCreatePayload(t, wtSink2)
	if wtResp2["workspace"] != nil || wtResp2["errorCode"] != store.WorkspaceConflictBranchOccupied || wtResp2["existingWorkspaceId"] != wtID {
		t.Fatalf("duplicate branch worktree response = %+v, want errorCode=%s existingWorkspaceId=%s", wtResp2, store.WorkspaceConflictBranchOccupied, wtID)
	}
}

func TestWorkspaceCreateRejectsSecondWorkspaceInNonGitProject(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv := newTestServer(t, t.TempDir())
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	sink1 := &recordingSink{}
	raw1, _ := json.Marshal(map[string]any{
		"requestId": "ng_1",
		"source":    map[string]any{"kind": "directory", "path": root},
	})
	srv.handleWorkspaceCreate(context.Background(), sink1, raw1)
	resp1 := decodeLastWorkspaceCreatePayload(t, sink1)
	wsObj1, _ := resp1["workspace"].(map[string]any)
	firstID, _ := wsObj1["id"].(string)
	projectID, _ := wsObj1["projectId"].(string)

	sink2 := &recordingSink{}
	raw2, _ := json.Marshal(map[string]any{
		"requestId": "ng_2",
		"source":    map[string]any{"kind": "directory", "path": sub, "projectId": projectID},
	})
	srv.handleWorkspaceCreate(context.Background(), sink2, raw2)
	resp2 := decodeLastWorkspaceCreatePayload(t, sink2)
	if resp2["workspace"] != nil || resp2["errorCode"] != store.WorkspaceConflictAlreadyExists || resp2["existingWorkspaceId"] != firstID {
		t.Fatalf("second non-git workspace response = %+v, want existingWorkspaceId=%s", resp2, firstID)
	}
}

func TestCreateBySpaceWorktreeRejectsNonGitConflict(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	root := t.TempDir()

	_, _, err := srv.store.EnsureWorkspaceForCwd(root)
	if err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	raw, _ := json.Marshal(map[string]any{
		"requestId":    "bs_wt_ng",
		"cwd":          root,
		"worktreeSlug": "wt-ng",
		"action":       "branch-off",
	})
	srv.handleCreateBySpaceWorktree(context.Background(), sink, raw)

	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	if len(texts) == 0 {
		t.Fatal("expected workspace.worktree.create.response")
	}
	var env struct {
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(texts[len(texts)-1]), &env); err != nil {
		t.Fatal(err)
	}
	if env.Message.Payload["workspace"] != nil || env.Message.Payload["errorCode"] != store.WorkspaceConflictAlreadyExists {
		t.Fatalf("unexpected workspace.worktree.create.response: %+v", env.Message.Payload)
	}
}

func TestCreateAgentFailsOnOccupiedCheckoutBranchWithoutFallback(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	repo := t.TempDir()
	gitInit(t, repo)

	if _, _, err := srv.store.EnsureWorkspaceForCwd(repo); err != nil {
		t.Fatal(err)
	}

	sink := &recordingSink{}
	raw, _ := json.Marshal(map[string]any{
		"requestId": "ca_occupied",
		"worktree": map[string]any{
			"mode":   "checkout-branch",
			"branch": "main",
		},
		"config": map[string]any{
			"provider": "mock",
			"cwd":      repo,
		},
	})
	srv.handleCreateAgent(context.Background(), sink, raw)

	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 0 {
		t.Fatalf("expected 0 agents when worktree branch checkout fails, got %+v", agents)
	}
	sink.mu.Lock()
	texts := append([]string(nil), sink.texts...)
	sink.mu.Unlock()
	if len(texts) == 0 {
		t.Fatal("expected agent_create_failed response")
	}
	var env struct {
		Message struct {
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(texts[len(texts)-1]), &env); err != nil {
		t.Fatal(err)
	}
	if env.Message.Payload["status"] != "agent_create_failed" {
		t.Fatalf("status = %v, want agent_create_failed", env.Message.Payload["status"])
	}
}
