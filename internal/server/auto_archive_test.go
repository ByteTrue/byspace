package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// Auto-archiving deletes a worktree, so every guard is load-bearing: the PR must be merged, the
// tree clean, and nothing unpushed. Each of these is work that is not in the PR.
func TestShouldAutoArchive(t *testing.T) {
	cases := []struct {
		name  string
		state autoArchiveState
		want  bool
	}{
		{
			name:  "merged, clean, pushed",
			state: autoArchiveState{PullRequestMerged: true, PullRequestURL: "https://x/pr/1"},
			want:  true,
		},
		{
			name:  "PR not merged",
			state: autoArchiveState{PullRequestMerged: false, PullRequestURL: "https://x/pr/1"},
			want:  false,
		},
		{
			name:  "uncommitted work",
			state: autoArchiveState{PullRequestMerged: true, PullRequestURL: "https://x/pr/1", IsDirty: true},
			want:  false,
		},
		{
			name:  "commits after the PR was opened",
			state: autoArchiveState{PullRequestMerged: true, PullRequestURL: "https://x/pr/1", AheadOfOrigin: 3},
			want:  false,
		},
		{
			name:  "unpushed count unknown",
			state: autoArchiveState{PullRequestMerged: true, PullRequestURL: "https://x/pr/1", AheadOfOrigin: -1},
			want:  false, // -1 means "could not tell", which must not delete
		},
	}
	for _, tc := range cases {
		if got := shouldAutoArchive(tc.state); got != tc.want {
			t.Fatalf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}

func TestAutoArchiveYieldsToPendingManualArchive(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	srv.store.SaveDaemonConfig(map[string]any{"autoArchiveAfterMerge": true})
	path := createTestWorktree(t, srv)
	rec := store.WorkspaceRecord{WorkspaceID: "pending", ProjectID: "project", Kind: "worktree", Cwd: path, WorktreeRoot: &path, IsBySpaceOwnedWorktree: true}
	if err := srv.store.UpsertWorkspace(rec); err != nil {
		t.Fatal(err)
	}
	run := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{rec.WorkspaceID}, false, "", "manual")
	undo := srv.reserveWorkspaceOperation(t.Context(), undoOperation, []string{rec.WorkspaceID}, false, "", "manual")
	archived := srv.autoArchiveAfterMergeWithState(t.Context(), rec, func(context.Context, store.WorkspaceRecord) autoArchiveState {
		return autoArchiveState{PullRequestMerged: true, PullRequestURL: "https://x/pr/1"}
	})
	if archived {
		t.Error("merge poll raced manual archive and Undo")
	}
	if result := run(); !result.canceled {
		t.Fatal("immediate Undo failed to cancel manual archive")
	}
	if result := undo(); result.err != nil {
		t.Fatal(result.err)
	}
}

func TestAutoArchiveSkipsStaleOwnedWorktree(t *testing.T) {
	srv := newWorktreeArchiveTestServer(t)
	srv.store.SaveDaemonConfig(map[string]any{"autoArchiveAfterMerge": true})
	stale := filepath.Join(srv.worktreesBaseDir(), "reading-desk", "feat-tags")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := store.WorkspaceRecord{
		WorkspaceID: "ws_stale", ProjectID: "p", Cwd: stale, Kind: "worktree",
		DisplayName: "main", CreatedAt: "2026-01-01T00:00:00Z",
		WorktreeRoot: &stale, IsBySpaceOwnedWorktree: true,
	}
	if err := srv.store.UpsertWorkspace(rec); err != nil {
		t.Fatal(err)
	}
	stateRead := false
	if srv.autoArchiveAfterMergeWithState(context.Background(), rec, func(context.Context, store.WorkspaceRecord) autoArchiveState {
		stateRead = true
		return autoArchiveState{PullRequestMerged: true, PullRequestURL: "https://x/pr/1"}
	}) {
		t.Fatal("stale owned worktree was auto-archived from enclosing repo facts")
	}
	if stateRead {
		t.Fatal("stale owned worktree read git/PR state instead of skipping")
	}
	if rec, ok := srv.workspaceRecord("ws_stale"); !ok || rec.ArchivedAt != nil {
		t.Fatalf("stale workspace record was modified: %+v", rec)
	}
}

func TestAutoArchiveDisabledByDefault(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: tmp, Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if srv.autoArchiveEnabled() {
		t.Fatal("auto-archive must be opt-in")
	}
}
