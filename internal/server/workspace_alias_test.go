package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func testExternalCheckoutAlias(t *testing.T, link func(*testing.T, string, string)) {
	repo := t.TempDir()
	gitInit(t, repo)
	ctx := t.Context()
	if _, err := workspace.Git(ctx, repo, "init", "--separate-git-dir", filepath.Join(t.TempDir(), "metadata")); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(t.TempDir(), "linked")
	if _, err := workspace.Git(ctx, repo, "worktree", "add", "-b", "topic", sibling); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ real, kind string }{{repo, "local_checkout"}, {sibling, "worktree"}} {
		t.Run(tc.kind, func(t *testing.T) {
			home := t.TempDir()
			srv := newIsolatedTestServer(t, home)
			parent := filepath.Join(srv.worktreesBaseDir(), tc.kind)
			if err := os.MkdirAll(parent, 0o755); err != nil {
				t.Fatal(err)
			}
			alias := filepath.Join(parent, "alias")
			link(t, alias, tc.real)
			dirty := filepath.Join(tc.real, "dirty")
			if err := os.WriteFile(dirty, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
			created, err := (&commandPort{s: srv}).createWorkspace(ctx, workspaceCreateInput{Path: alias})
			if err != nil {
				t.Fatal(err)
			}
			rec := created.Workspace
			if rec.Kind != tc.kind || rec.IsBySpaceOwnedWorktree {
				t.Fatalf("opened alias as %s owned=%v", rec.Kind, rec.IsBySpaceOwnedWorktree)
			}
			if err := srv.Close(); err != nil {
				t.Fatal(err)
			}
			srv = newIsolatedTestServer(t, home)
			srv.reconcileAllWorkspacePlacements(ctx)
			_, err = (&commandPort{s: srv}).createWorkspace(ctx, workspaceCreateInput{Path: tc.real})
			var conflict *store.WorkspaceConflictError
			if !errors.As(err, &conflict) || conflict.ExistingWorkspaceID != rec.WorkspaceID {
				t.Fatalf("duplicate after restart: %v", err)
			}
			if left, err := srv.archiveWorkspaces(ctx, []string{rec.WorkspaceID}, "2026-12-01T00:00:00Z"); err != nil || left != nil {
				t.Fatalf("archive: %v %v", left, err)
			}
			saved, ok := srv.workspaceRecord(rec.WorkspaceID)
			if !ok || saved.ArchivedAt == nil {
				t.Fatal("archive did not persist")
			}
			if saved.Kind != tc.kind || saved.IsBySpaceOwnedWorktree {
				t.Fatalf("archived record: %+v", saved)
			}
			if data, err := os.ReadFile(dirty); err != nil || string(data) != "keep" {
				t.Fatalf("dirty file: %q %v", data, err)
			}
			if _, err := workspace.Git(ctx, alias, "status", "--porcelain"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCatalogPauseCoversRelativeWorkspace(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home)
	srv := newIsolatedTestServer(t, home)
	root := filepath.Join(srv.worktreesBaseDir(), "repo", "slug")
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	resume, err := srv.pauseCheckoutProbes(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer resume()
	relative := filepath.Join("worktrees", "repo", "slug", "nested")
	if _, finish := srv.beginCheckoutProbe(t.Context(), relative); finish != nil {
		finish()
		t.Fatal("relative path started a probe during checkout removal")
	}
}
