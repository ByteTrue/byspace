package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestExternalCheckoutJunction(t *testing.T) {
	testExternalCheckoutAlias(t, checkoutJunction)
}

func checkoutJunction(t *testing.T, alias, real string) {
	t.Helper()
	if out, err := proc.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "mklink", "/J", alias, real).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
}

func TestArchiveKeepsNestedJunctionReference(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	path := filepath.Join(srv.worktreesBaseDir(), "repo", "stale")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	checkoutJunction(t, alias, path)
	if err := os.Mkdir(filepath.Join(path, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []store.WorkspaceRecord{
		{WorkspaceID: "managed", Cwd: path, IsBySpaceOwnedWorktree: true, Kind: "worktree"},
		{WorkspaceID: "nested", Cwd: filepath.Join(alias, "nested"), Kind: "directory"},
	} {
		if err := srv.store.UpsertWorkspace(rec); err != nil {
			t.Fatal(err)
		}
	}
	result := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{"managed"}, true, "2026-12-01T00:00:00Z", "")()
	if result.archivedAt == nil || result.err != nil || result.left != nil || result.shutdownErr != nil {
		t.Fatalf("archive: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(alias, "nested")); err != nil {
		t.Fatalf("lost active nested workspace: %v", err)
	}
}

func TestArchiveRefusesDanglingRepositoryJunction(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	base := srv.worktreesBaseDir()
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "repo")
	checkoutJunction(t, alias, filepath.Join(t.TempDir(), "unavailable"))
	path := filepath.Join(alias, "slug")
	rec := store.WorkspaceRecord{WorkspaceID: "stale", Cwd: path, Kind: "worktree", IsBySpaceOwnedWorktree: true}
	if err := srv.store.UpsertWorkspace(rec); err != nil {
		t.Fatal(err)
	}
	result := srv.reserveWorkspaceOperation(t.Context(), archiveOperation, []string{"stale"}, true, "2026-12-01T00:00:00Z", "")()
	if result.err != nil || result.shutdownErr != nil || result.archivedAt == nil || result.left == nil || result.left.Path != path {
		t.Fatalf("expected archive with cleanup refused: %+v", result)
	}
	if _, err := os.Lstat(alias); err != nil {
		t.Fatal(err)
	}
}
