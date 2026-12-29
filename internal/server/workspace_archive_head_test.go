package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func newArchiveHeadFixture(t *testing.T) (*Server, store.WorkspaceRecord) {
	t.Helper()
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := createTestWorktree(t, srv)
	_, ws, err := srv.ensureWorkspaceForCwd(cwd)
	if err != nil {
		t.Fatal(err)
	}
	return srv, ws
}

func TestArchiveUsesCurrentBranchAfterExternalSwitch(t *testing.T) {
	srv, ws := newArchiveHeadFixture(t)
	cwd := ws.Cwd
	ws.BranchAutoNameEligible = true
	if err := srv.store.UpsertWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	const branch = "new/topic"
	runServerGit(t, cwd, "checkout", "-b", branch)
	r := archiveResponse(t, sendArchiveOperation(t, srv, archiveOperation, ws.WorkspaceID))
	archived := r["error"] == nil && r["archivedAt"] != nil
	if !archived {
		t.Fatalf("archive: %v", r)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("expected checkout removal: %v", err)
	}
	if r := archiveResponse(t, sendArchiveOperation(t, srv, restoreOperation, ws.WorkspaceID)); r["accepted"] != true {
		t.Fatalf("restore: %v", r)
	}
	restored, ok := srv.workspaceRecord(ws.WorkspaceID)
	userOwned := ok && !restored.BranchAutoNameEligible
	if !userOwned {
		t.Fatalf("manually switched branch must stay user-owned: %+v", restored)
	}
	got, err := workspace.BranchName(t.Context(), cwd)
	switched := err == nil && got == branch
	if !switched {
		t.Fatalf("restored branch: %q, %v", got, err)
	}
}

func forceArchiveRetainingFiles(t *testing.T, srv *Server, ws store.WorkspaceRecord) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	raw := request(t, map[string]any{"requestId": "discard", "workspaceId": ws.WorkspaceID, "force": true})
	srv.handleWorkspaceMutation(t.Context(), sink, archiveOperation, raw)()
	if _, err := os.Stat(filepath.Join(ws.Cwd, "f.txt")); err != nil {
		t.Fatalf("lost checkout: %v", err)
	}
	return decodeLastSessionPayload(t, sink, "workspace.archive.response")
}

func TestArchiveRetainsWorktreeWithoutVerifiedHead(t *testing.T) {
	for _, scenario := range []string{"unborn branch", "missing git file"} {
		t.Run(scenario, func(t *testing.T) {
			srv, ws := newArchiveHeadFixture(t)
			if scenario == "unborn branch" {
				runServerGit(t, ws.Cwd, "symbolic-ref", "HEAD", "refs/heads/unborn")
			} else if err := os.Remove(filepath.Join(ws.Cwd, ".git")); err != nil {
				t.Fatal(err)
			}
			result := forceArchiveRetainingFiles(t, srv, ws)
			refused := result["error"] != nil && result["archivedAt"] == nil
			if !refused {
				t.Fatalf("expected refusal before archive: %v", result)
			}
		})
	}
}

func TestArchiveRetainsWorktreeAfterLateDetach(t *testing.T) {
	srv, ws := newArchiveHeadFixture(t)
	onWorkspaceRemoval(t, srv, ws.WorkspaceID, func() { runServerGit(t, ws.Cwd, "checkout", "--detach") })
	result := forceArchiveRetainingFiles(t, srv, ws)
	left, _ := result["directoryLeftBehind"].(map[string]any)
	archived := result["archivedAt"] != nil && result["error"] == nil
	warned := left["path"] == ws.Cwd && left["reason"] != nil
	if !archived || !warned {
		t.Fatalf("expected committed archive and retention warning: %v", result)
	}
}

func TestArchiveRecordsDetachedHeadAfterExternalSwitch(t *testing.T) {
	srv, ws := newArchiveHeadFixture(t)
	cwd := ws.Cwd
	runServerGit(t, cwd, "checkout", "--detach")
	short := runGitOut(t, cwd, "rev-parse", "--short", "HEAD")
	preview := reviewWorkspace(t, srv, ws.WorkspaceID, "preview", false)
	revision := preview["impact"].(map[string]any)["revision"]
	result := reviewWorkspace(t, srv, ws.WorkspaceID, revision, false)
	archived := result["error"] == nil && result["archivedAt"] != nil
	if !archived || result["directoryLeftBehind"] != nil {
		t.Fatalf("archive: %v", result)
	}
	saved, ok := srv.workspaceRecord(ws.WorkspaceID)
	detached := ok && saved.Branch == nil && saved.DisplayName == short
	if !detached {
		t.Fatalf("expected detached label %q and no branch, got %+v", short, saved)
	}
	inspect := archiveResponse(t, sendArchiveOperation(t, srv, "workspace.recovery.inspect.request", ws.WorkspaceID))
	state, _ := inspect["state"].(map[string]any)
	if state["reason"] != "worktree_branch_missing" {
		t.Fatalf("expected explicit unavailability: %v", state)
	}
}

func TestArchiveRetainsWorktreeWhenBranchCannotRoundTrip(t *testing.T) {
	srv, ws := newArchiveHeadFixture(t)
	// Git permits a nonbreaking space, but recovery trims the branch name.
	// Trimming would silently select the other branch at a different commit.
	const branch = "topic\u00a0"
	runServerGit(t, ws.Cwd, "branch", "topic")
	runServerGit(t, ws.Cwd, "checkout", "-b", branch)
	runServerGit(t, ws.Cwd, "commit", "--allow-empty", "-m", "distinct checkout")
	if runGitOut(t, ws.Cwd, "rev-parse", "HEAD") == runGitOut(t, ws.Cwd, "rev-parse", "topic") {
		t.Fatal("expected different commits on the two branches")
	}
	result := forceArchiveRetainingFiles(t, srv, ws)
	refused := result["error"] != nil && result["archivedAt"] == nil
	if !refused {
		t.Fatalf("expected refusal before losing the exact branch name: %v", result)
	}
}

func TestArchiveRetainsWorktreeWithShadowedUnbornHead(t *testing.T) {
	srv, ws := newArchiveHeadFixture(t)
	runServerGit(t, ws.Cwd, "symbolic-ref", "HEAD", "refs/heads/unborn")
	runServerGit(t, ws.Cwd, "symbolic-ref", "refs/HEAD", "refs/heads/feature/x")
	if got := runGitOut(t, ws.Cwd, "symbolic-ref", "HEAD"); got != "refs/heads/unborn" {
		t.Fatalf("unexpected symbolic HEAD: %s", got)
	}
	result := forceArchiveRetainingFiles(t, srv, ws)
	refused := result["error"] != nil && result["archivedAt"] == nil
	if !refused {
		t.Fatalf("expected refusal despite the shadowing ref: %v", result)
	}
}
