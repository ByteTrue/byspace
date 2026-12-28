package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func registerFetchProject(t *testing.T, srv *Server, id, root string) {
	t.Helper()
	if err := srv.store.UpsertProject(store.ProjectRecord{ProjectID: id, RootPath: root, Kind: "git"}); err != nil {
		t.Fatal(err)
	}
}

// A foreground mutation holds the gate through a complete poll.
// The independent clone shares the remote but has its own repository gate.
func TestBackgroundGitFetchSkipsBusyLinkedRepository(t *testing.T) {
	srv, topic, root, remote := mutationRepo(t)
	other := t.TempDir()
	runGitOut(t, other, "clone", remote, ".")
	for _, dir := range []string{root, topic} {
		runGitOut(t, dir, "branch", "--set-upstream-to=origin/main")
	}
	runGitOut(t, other, "-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "advance")
	runGitOut(t, other, "push", "origin", "HEAD:main")
	runGitOut(t, remote, "branch", "incoming", "main")
	want := runGitOut(t, remote, "rev-parse", "main")
	registerFetchProject(t, srv, "busy", root)
	registerFetchProject(t, srv, "other", other)
	tracking := func(dir string) string {
		return runGitOut(t, dir, "for-each-ref", "--format=%(objectname)", "refs/remotes/origin/incoming")
	}
	if tracking(root) != "" || tracking(other) != "" {
		t.Fatal("incoming already fetched")
	}
	fetchHead := filepath.Join(root, ".git", "FETCH_HEAD")
	if err := os.WriteFile(fetchHead, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := workspace.WithCheckoutMutation(t.Context(), topic, func() error {
		srv.runBackgroundGitFetchOnce()
		if data, err := os.ReadFile(fetchHead); err != nil || string(data) != "untouched" {
			t.Errorf("busy fetch wrote FETCH_HEAD: %q %v", data, err)
		}
		if got := tracking(root); got != "" {
			t.Errorf("busy repository fetched %s", got)
		}
		if got := tracking(other); got != want {
			t.Errorf("independent fetch got %q, want %s", got, want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	srv.runBackgroundGitFetchOnce()
	if got := tracking(root); got != want {
		t.Fatalf("next pass got %q, want %s", got, want)
	}
	for _, dir := range []string{root, topic} {
		status := workspace.GetCheckoutStatus(t.Context(), dir, "after")
		if status.BehindOfOrigin == nil || *status.BehindOfOrigin != 1 {
			t.Errorf("stale status for %s: %+v", dir, status)
		}
	}
}

// Cancel at the network boundary while the common-directory gate is held.
func TestBackgroundGitFetchCancellationReleasesRepository(t *testing.T) {
	srv, topic, root, _ := mutationRepo(t)
	registerFetchProject(t, srv, "repo", root)
	calls := 0
	srv.forEachIdleGitRepository(func(ctx context.Context, _ string) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing fetch deadline")
		}
		if err := workspace.WithCheckoutMutation(t.Context(), topic, func() error { return nil }); err == nil {
			t.Error("expected busy repository")
		}
		srv.bgCancel()
		if ctx.Err() != context.Canceled {
			t.Errorf("shutdown left fetch live: %v", ctx.Err())
		}
	})
	if calls != 1 {
		t.Fatalf("got %d attempts", calls)
	}
	if err := workspace.WithCheckoutMutation(t.Context(), topic, func() error { return nil }); err != nil {
		t.Fatalf("gate after cancellation: %v", err)
	}
}

// A missing file remote fails without credentials or a network connection.
func TestBackgroundGitFetchOfflineOriginPreservesRefs(t *testing.T) {
	srv, topic, root, remote := mutationRepo(t)
	registerFetchProject(t, srv, "repo", root)
	runGitOut(t, root, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "offline"))
	before := runGitOut(t, root, "show-ref")
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("BYSPACE_GIT_TRACE_FILE", trace)
	srv.runBackgroundGitFetchOnce()
	if got := runGitOut(t, root, "show-ref"); got != before {
		t.Fatalf("offline fetch changed refs: %s", got)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	for line := range strings.Lines(string(data)) {
		var event struct {
			Args []string
			OK   bool
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal(err)
		}
		if len(event.Args) > 0 && event.Args[0] == "fetch" {
			attempts++
			if event.OK {
				t.Error("offline fetch unexpectedly succeeded")
			}
		}
	}
	if attempts != 1 {
		t.Fatalf("offline attempts in one pass: %d", attempts)
	}
	if err := workspace.WithCheckoutMutation(t.Context(), topic, func() error { return nil }); err != nil {
		t.Fatalf("gate after failure: %v", err)
	}
	runGitOut(t, root, "remote", "set-url", "origin", remote)
	runGitOut(t, remote, "branch", "recovered", "main")
	srv.runBackgroundGitFetchOnce()
	if got, want := runGitOut(t, root, "rev-parse", "refs/remotes/origin/recovered"), runGitOut(t, remote, "rev-parse", "main"); got != want {
		t.Fatalf("after recovery: got %s, want %s", got, want)
	}
}
