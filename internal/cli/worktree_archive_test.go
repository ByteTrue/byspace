package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestWorktreeArchiveFallsBackToStaleWorkspaceRecord(t *testing.T) {
	repo := t.TempDir()
	staleDir := repo + "/worktrees/reading-desk/feat-tags"
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		switch req["type"] {
		case "byspace_worktree_list_request":
			return mockChiefResponse{MessageType: "byspace_worktree_list_response", Payload: map[string]any{
				"requestId": req["requestId"], "worktrees": []any{},
			}}
		case "fetch_workspaces_request":
			return mockChiefResponse{MessageType: "fetch_workspaces_response", Payload: map[string]any{
				"requestId": req["requestId"],
				"entries": []any{map[string]any{
					"id": "wks_stale", "name": "feat-tags", "workspaceDirectory": staleDir,
					"projectRootPath": repo, "workspaceKind": "worktree", "worktreeSlug": "feat-tags",
					"gitRuntime": nil,
					"project": map[string]any{"checkout": map[string]any{
						"isBySpaceOwnedWorktree": true, "currentBranch": "feat/tags",
					}},
				}},
			}}
		case "archive_workspace_request":
			return mockChiefResponse{MessageType: "archive_workspace_response", Payload: map[string]any{
				"requestId": req["requestId"], "workspaceId": req["workspaceId"], "archivedAt": "2026-12-18T12:00:00Z",
				"directoryError": nil, "directoryCleanupPending": false, "directoryCleanupKey": "", "error": nil,
			}}
		default:
			t.Fatalf("unexpected request: %+v", req)
			return mockChiefResponse{}
		}
	})

	var stdout bytes.Buffer
	if err := runWorktreeArchive([]string{"--addr", mock.addr, "feat-tags", "--cwd", repo}, &stdout); err != nil {
		t.Fatalf("runWorktreeArchive: %v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "feat-tags\tarchived") {
		t.Fatalf("stdout = %q, want archived line", got)
	}
	archives := mock.requestsOfType("archive_workspace_request")
	if len(archives) != 1 || archives[0]["workspaceId"] != "wks_stale" {
		t.Fatalf("archive requests = %+v, want wks_stale", archives)
	}
}

func TestWorktreeArchiveFindsStaleWorkspaceByBranch(t *testing.T) {
	repo := t.TempDir()
	staleDir := repo + "/worktrees/reading-desk/happy-fox"
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		switch req["type"] {
		case "byspace_worktree_list_request":
			return mockChiefResponse{MessageType: "byspace_worktree_list_response", Payload: map[string]any{
				"requestId": req["requestId"], "worktrees": []any{},
			}}
		case "fetch_workspaces_request":
			return mockChiefResponse{MessageType: "fetch_workspaces_response", Payload: map[string]any{
				"requestId": req["requestId"],
				"entries": []any{map[string]any{
					"id": "wks_branch", "name": "happy-fox", "workspaceDirectory": staleDir,
					"projectRootPath": repo, "workspaceKind": "worktree", "worktreeSlug": "happy-fox",
					"gitRuntime": nil,
					"project": map[string]any{"checkout": map[string]any{
						"isBySpaceOwnedWorktree": true, "currentBranch": "feat/x",
					}},
				}},
			}}
		case "archive_workspace_request":
			return mockChiefResponse{MessageType: "archive_workspace_response", Payload: map[string]any{
				"requestId": req["requestId"], "workspaceId": req["workspaceId"], "archivedAt": "2026-12-18T12:00:00Z",
				"directoryError": nil, "directoryCleanupPending": false, "directoryCleanupKey": "", "error": nil,
			}}
		default:
			t.Fatalf("unexpected request: %+v", req)
			return mockChiefResponse{}
		}
	})

	var stdout bytes.Buffer
	if err := runWorktreeArchive([]string{"--addr", mock.addr, "feat/x", "--cwd", repo}, &stdout); err != nil {
		t.Fatalf("runWorktreeArchive: %v", err)
	}
	archives := mock.requestsOfType("archive_workspace_request")
	if len(archives) != 1 || archives[0]["workspaceId"] != "wks_branch" {
		t.Fatalf("archive requests = %+v, want wks_branch", archives)
	}
}

func TestWorktreeArchiveIgnoresNonStaleWorkspaceRecords(t *testing.T) {
	repo := t.TempDir()
	staleDir := repo + "/worktrees/reading-desk/feat-tags"
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		switch req["type"] {
		case "byspace_worktree_list_request":
			return mockChiefResponse{MessageType: "byspace_worktree_list_response", Payload: map[string]any{
				"requestId": req["requestId"], "worktrees": []any{},
			}}
		case "fetch_workspaces_request":
			return mockChiefResponse{MessageType: "fetch_workspaces_response", Payload: map[string]any{
				"requestId": req["requestId"],
				"entries": []any{
					map[string]any{
						"id": "wks_dir", "name": "feat-tags", "workspaceDirectory": staleDir,
						"projectRootPath": repo, "workspaceKind": "directory", "worktreeSlug": "feat-tags",
					},
					map[string]any{
						"id": "wks_valid", "name": "feat-tags", "workspaceDirectory": staleDir,
						"projectRootPath": repo, "workspaceKind": "worktree", "worktreeSlug": "feat-tags",
						"gitRuntime": map[string]any{"currentBranch": "feat/tags"},
					},
				},
			}}
		default:
			t.Fatalf("unexpected request: %+v", req)
			return mockChiefResponse{}
		}
	})

	var stdout bytes.Buffer
	if err := runWorktreeArchive([]string{"--addr", mock.addr, "feat-tags", "--cwd", repo}, &stdout); err == nil || !strings.Contains(err.Error(), "no worktree named") {
		t.Fatalf("error = %v, want no worktree named", err)
	}
	if archives := mock.requestsOfType("archive_workspace_request"); len(archives) != 0 {
		t.Fatalf("non-stale workspace was archived: %+v", archives)
	}
}

func TestWorktreeArchiveUsesLiveGitWorktree(t *testing.T) {
	repo := t.TempDir()
	wtPath := repo + "/worktrees/reading-desk/feat-tags"
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		switch req["type"] {
		case "byspace_worktree_list_request":
			return mockChiefResponse{MessageType: "byspace_worktree_list_response", Payload: map[string]any{
				"requestId": req["requestId"],
				"worktrees": []any{map[string]any{"branch": "feat/tags", "worktreePath": wtPath}},
			}}
		case "byspace_worktree_archive_request":
			if req["worktreePath"] != wtPath || req["branchName"] != "feat/tags" || req["scope"] != "worktree" {
				t.Fatalf("unexpected worktree archive request: %+v", req)
			}
			return mockChiefResponse{MessageType: "byspace_worktree_archive_response", Payload: map[string]any{
				"requestId": req["requestId"], "success": true, "removedAgents": []any{}, "error": nil,
			}}
		default:
			t.Fatalf("unexpected request: %+v", req)
			return mockChiefResponse{}
		}
	})

	var stdout bytes.Buffer
	if err := runWorktreeArchive([]string{"feat/tags", "--cwd", repo, "--addr", mock.addr}, &stdout); err != nil {
		t.Fatalf("runWorktreeArchive: %v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "feat-tags\tarchived") {
		t.Fatalf("stdout = %q, want archived line", got)
	}
}

func TestWorkspaceArchiveReportsDaemonError(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "archive_workspace_request" {
			t.Fatalf("unexpected request: %+v", req)
		}
		return mockChiefResponse{MessageType: "archive_workspace_response", Payload: map[string]any{
			"requestId": req["requestId"], "workspaceId": "wks_x", "archivedAt": nil,
			"directoryError": nil, "directoryCleanupPending": false, "directoryCleanupKey": "",
			"error": "workspace archive failed",
		}}
	})
	var stdout bytes.Buffer
	err := runWorkspaceGroupCmd([]string{"archive", "--addr", mock.addr, "wks_x"}, &stdout)
	if err == nil || !strings.Contains(err.Error(), "workspace archive failed") {
		t.Fatalf("workspace archive error = %v, want daemon error", err)
	}
}

func TestWorkspaceArchivePrintsCleanupState(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "archive_workspace_request" {
			t.Fatalf("unexpected request: %+v", req)
		}
		return mockChiefResponse{MessageType: "archive_workspace_response", Payload: map[string]any{
			"requestId": req["requestId"], "workspaceId": "wks_x", "archivedAt": "2026-12-18T12:00:00Z",
			"directoryError": "worktree is still locked", "directoryCleanupPending": true, "directoryCleanupKey": "key",
			"error": nil,
		}}
	})
	var stdout bytes.Buffer
	if err := runWorkspaceGroupCmd([]string{"archive", "--addr", mock.addr, "wks_x"}, &stdout); err != nil {
		t.Fatalf("workspace archive: %v", err)
	}
	got := stdout.String()
	if !strings.Contains(got, "wks_x\tarchived") || !strings.Contains(got, "worktree is still locked") || !strings.Contains(got, "pending") {
		t.Fatalf("stdout = %q, want archived and directory cleanup state", got)
	}
}
