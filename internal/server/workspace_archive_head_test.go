package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestArchiveUsesCurrentBranchAfterExternalSwitch(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := createTestWorktree(t, srv)
	_, ws, err := srv.ensureWorkspaceForCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	ws.BranchAutoNameEligible = true
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const branch = "new/topic"
	runServerGit(t, cwd, "checkout", "-b", branch)
	if r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID)); r["error"] != nil || r["archivedAt"] == nil {
		t.Fatalf("archive: %v", r)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("expected checkout removal: %v", err)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); r["accepted"] != true {
		t.Fatalf("restore: %v", r)
	}
	if restored, ok := srv.workspaceRecord(ws.WorkspaceID); !ok || restored.BranchAutoNameEligible {
		t.Fatalf("manually switched branch must stay user-owned: %+v", restored)
	}
	if got, err := workspace.BranchName(t.Context(), cwd); err != nil || got != branch {
		t.Fatalf("restored branch: %q, %v", got, err)
	}
}

func TestArchiveRetainsWorktreeWithoutVerifiedHead(t *testing.T) {
	for _, scenario := range []string{"unborn branch", "missing git file", "detached during shutdown"} {
		t.Run(scenario, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			cwd := createTestWorktree(t, srv)
			_, ws, err := srv.ensureWorkspaceForCwd(cwd)
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "unborn branch":
				runServerGit(t, cwd, "symbolic-ref", "HEAD", "refs/heads/unborn")
			case "missing git file":
				if err := os.Remove(filepath.Join(cwd, ".git")); err != nil {
					t.Fatal(err)
				}
			case "detached during shutdown":
				onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() { runServerGit(t, cwd, "checkout", "--detach") })
			}
			sink := &recordingSink{}
			raw := request(t, map[string]any{"requestId": "discard", "workspaceId": ws.WorkspaceID, "force": true})
			srv.handleWorkspaceMutation(t.Context(), sink, archiveOperation, raw)()
			result := decodeLastSessionPayload(t, sink, "workspace.archive.response")
			if scenario == "detached during shutdown" {
				left, _ := result["directoryLeftBehind"].(map[string]any)
				if result["archivedAt"] == nil || result["error"] != nil || left["path"] != cwd || left["reason"] == nil {
					t.Fatalf("expected committed archive and retention warning: %v", result)
				}
			} else if result["error"] == nil || result["archivedAt"] != nil {
				t.Fatalf("expected refusal before archive: %v", result)
			}
			if _, err := os.Stat(filepath.Join(cwd, "f.txt")); err != nil {
				t.Fatalf("lost checkout: %v", err)
			}
		})
	}
}
