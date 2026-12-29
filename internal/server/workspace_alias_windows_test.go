package server

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestExternalCheckoutSymlink(t *testing.T) {
	testExternalCheckoutAlias(t, func(t *testing.T, alias, real string) {
		if err := os.Symlink(real, alias); errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skipf("directory symlink unavailable: %v", err)
		} else if err != nil {
			t.Fatal(err)
		}
	})
}

func TestManagedDirectoryRejectsLinkedParent(t *testing.T) {
	testManagedDirectoryRejectsLinkedParent(t, checkoutJunction)
}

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
	testArchiveWithJunctionReference(t, func(_, path string) string { return path })
}

func TestArchiveKeepsUnresolvedJunctionReference(t *testing.T) {
	testArchiveWithJunctionReference(t, func(alias, _ string) string { return alias })
}

func testArchiveWithJunctionReference(t *testing.T, target func(alias, path string) string) {
	srv := newIsolatedTestServer(t, t.TempDir())
	path := filepath.Join(srv.worktreesBaseDir(), "repo", "stale")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	checkoutJunction(t, alias, target(alias, path))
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
	if result.archivedAt == nil || result.err != nil {
		t.Fatalf("archive: %+v", result)
	}
	if result.left != nil || result.shutdownErr != nil {
		t.Fatalf("checkout cleanup: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(path, "nested")); err != nil {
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
	if result.archivedAt == nil || result.err != nil {
		t.Fatalf("archive: %+v", result)
	}
	if result.shutdownErr != nil {
		t.Fatal(result.shutdownErr)
	}
	if result.left == nil || result.left.Path != path {
		t.Fatalf("expected archive with cleanup refused: %+v", result)
	}
	if _, err := os.Lstat(alias); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogPauseCoversNestedJunction(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	root := filepath.Join(srv.worktreesBaseDir(), "repo", "slug")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	checkoutJunction(t, alias, root)
	resume, err := srv.pauseCheckoutProbes(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	if _, finish := srv.beginCheckoutProbe(t.Context(), filepath.Join(alias, "nested")); finish != nil {
		finish()
		t.Fatal("started probe during checkout removal")
	}
}

func TestNewAgentWorktreeWithUnresolvedSibling(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	alias := filepath.Join(t.TempDir(), "loop")
	checkoutJunction(t, alias, alias)
	rec := store.WorkspaceRecord{WorkspaceID: "unrelated", Cwd: alias, Kind: "directory"}
	if err := srv.store.UpsertWorkspace(rec); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	gitInit(t, repo)
	launch, err := srv.createAgentWorktree(t.Context(), repo, nil, "fresh")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(launch.path, ".git")); err != nil {
		t.Fatal(err)
	}
}

func TestScheduledWorkspaceJunction(t *testing.T) { testScheduledWorkspaceAlias(t, checkoutJunction) }
func TestCheckoutAutomationAlias(t *testing.T)    { testCheckoutAutomationAlias(t, checkoutJunction) }

func TestScheduledDirectoryRecoveryRefusesJunction(t *testing.T) {
	testSharedRunReplacement(t, func(t *testing.T, path string) string {
		target := t.TempDir()
		checkoutJunction(t, path, target)
		return target
	})
}
