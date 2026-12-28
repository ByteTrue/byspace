//go:build audit_mutation

package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// W40: go test -tags audit_mutation ./internal/server -run ^TestMutationEscape
func TestMutationEscapeBackgroundFetch(t *testing.T) {
	srv, topic, root, remote := mutationRepo(t)
	// Move only the bare remote. A new local tracking ref proves a fetch ran.
	runGitOut(t, remote, "branch", "incoming", "main")
	if err := srv.store.UpsertProject(store.ProjectRecord{ProjectID: "repo", RootPath: root, Kind: "git"}); err != nil {
		t.Fatal(err)
	}
	tracking := func() string {
		return runGitOut(t, root, "for-each-ref", "--format=%(objectname)", "refs/remotes/origin/incoming")
	}
	if tracking() != "" {
		t.Fatal("incoming already fetched")
	}
	if err := workspace.WithCheckoutMutation(t.Context(), topic, func() error {
		srv.runBackgroundGitFetchOnce()
		if got := tracking(); got != "" {
			t.Errorf("origin/incoming created at %s during linked checkout mutation", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srv.runBackgroundGitFetchOnce()
	if got, want := tracking(), runGitOut(t, remote, "rev-parse", "refs/heads/incoming"); got != want {
		t.Fatalf("after release: got %q, want %s", got, want)
	}
}

// Only the fixture gh can accept these commands. None contacts a forge.
func TestMutationEscapePRWrites(t *testing.T) {
	testutil.IsolateFileGit(t)
	forgefixture.Install(t, "gh", []forgefixture.Rule{
		{Args: "pr view --json ", Prefix: true, Stdout: `{"mergeStateStatus":"CLEAN","squashMergeAllowed":true}`},
		{Args: "pr merge --squash"},
		{Args: "pr merge --auto --squash"},
		{Args: "pr merge --disable-auto"},
	})
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	base := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	runGitOut(t, base, "remote", "add", "origin", "https://github.com/byspace-test/fixture.git")
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	if err := workspace.WithCheckoutMutation(ctx, base, func() error {
		for _, op := range []struct {
			id, method string
			enabled    bool
		}{
			{"merge", "checkout.pr.merge", false},
			{"schedule", "checkout.forge.set_auto_merge", true},
			{"cancel", "checkout.forge.set_auto_merge", false},
		} {
			sendSessionFrame(t, ctx, ws, map[string]any{"type": op.method + ".request", "requestId": op.id, "cwd": topic, "mergeMethod": "squash", "enabled": op.enabled})
			got := readUntilSessionType(t, ctx, ws, op.method+".response", "")
			if got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "another Git operation") {
				t.Errorf("%s during linked mutation: %+v", op.id, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
