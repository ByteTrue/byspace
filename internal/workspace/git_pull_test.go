package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func divergentPull(t *testing.T) mergeGateFixture {
	t.Helper()
	testutil.IsolateFileGit(t)
	f := newMergeGateFixture(t)
	remote := filepath.Join(f.root, "remote.git")
	mergeGateGit(t, f.target, "init", "--bare", remote)
	mergeGateGit(t, f.target, "remote", "add", "upstream", remote)
	f.commit(t, f.target, "shared.txt", "remote\n", "remote")
	mergeGateGit(t, f.target, "push", "upstream", "main")
	mergeGateGit(t, f.source, "branch", "--set-upstream-to=upstream/main")
	f.commit(t, f.source, "shared.txt", "local\n", "local")
	return f
}

func TestPullProtectsPendingOperation(t *testing.T) {
	for _, operation := range []string{"merge", "rebase", "git am"} {
		t.Run(operation, func(t *testing.T) {
			f := divergentPull(t)
			var err error
			if operation == "git am" {
				patch := mergeGateGit(t, f.target, "format-patch", "-1", "--stdout")
				_, err = GitWithInput(t.Context(), f.source, patch+"\n", "am")
			} else {
				_, err = Git(t.Context(), f.source, operation, "main")
			}
			if err == nil {
				t.Fatal("expected conflict")
			}
			mergeGateWrite(t, f.source, "shared.txt", "partial resolution\n")
			mergeGateGit(t, f.source, "add", "shared.txt")
			mergeGateWrite(t, f.source, "shared.txt", "further edits\n")
			mergeGateWrite(t, f.target, "shared.txt", "sibling edits\n")
			dir, _, err := ResolveGitDirs(t.Context(), f.source)
			if err != nil {
				t.Fatal(err)
			}
			marker := map[string]string{"merge": "MERGE_HEAD", "rebase": "rebase-merge/orig-head", "git am": "rebase-apply/applying"}[operation]
			before := map[string]string{}
			for _, name := range []string{"HEAD", "index", marker} {
				path := filepath.Join(dir, name)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				before[path] = string(data)
			}
			err = Pull(t.Context(), f.source)
			if err == nil || !strings.Contains(err.Error(), "Finish or abort the current "+operation) {
				t.Fatalf("pull error = %v", err)
			}
			for path, want := range before {
				assertPullFile(t, path, want)
			}
			assertPullFile(t, filepath.Join(f.source, "shared.txt"), "further edits\n")
			assertPullFile(t, filepath.Join(f.target, "shared.txt"), "sibling edits\n")
		})
	}
}

func TestPullRecoversDivergentCheckout(t *testing.T) {
	for _, mode := range []string{"merge", "rebase", "apply"} {
		t.Run(mode, func(t *testing.T) {
			f := divergentPull(t)
			mergeGateGit(t, f.source, "config", "pull.rebase", strconv.FormatBool(mode != "merge"))
			if mode == "apply" {
				mergeGateGit(t, f.source, "config", "rebase.backend", "apply")
			}
			before := mergeGateHead(t, f.source)
			mergeGateWrite(t, f.target, "shared.txt", "sibling edits\n")
			err := Pull(t.Context(), f.source)
			if err == nil {
				t.Fatal("expected divergent pull to fail")
			}
			if !strings.Contains(err.Error(), "Aborted the") {
				t.Fatalf("pull failed without recovery: %v", err)
			}
			assertPullRecovered(t, f.source)
			if got := mergeGateHead(t, f.source); got != before {
				t.Fatalf("HEAD = %s, want %s", got, before)
			}
			if got := mergeGateGit(t, f.source, "branch", "--show-current"); got != "feature" {
				t.Fatalf("branch = %s", got)
			}
			assertPullFile(t, filepath.Join(f.target, "shared.txt"), "sibling edits\n")
			assertPullFile(t, filepath.Join(f.source, "shared.txt"), "local\n")
		})
	}
}

func assertPullFile(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != want {
		t.Fatalf("%s = %q, %v, want %q", path, b, err, want)
	}
}

// A remote can fail after another Git client started a merge of the very
// commit we were fetching. Neither matching refs nor remote stderr proves ownership.
func TestPullLeavesConcurrentMergeAlone(t *testing.T) {
	f := divergentPull(t)
	mergeGateGit(t, f.source, "fetch", "upstream", "main")
	t.Setenv("PULL_TEST_WORKTREE", f.source)
	mergeGateGit(t, f.source, "config", "remote.upstream.uploadpack",
		`sh -c 'unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
        cd "$PULL_TEST_WORKTREE" || exit 1
        git merge main >&2
        printf "%s\t\tmain\n" "$(git rev-parse main)" >"$(git rev-parse --absolute-git-dir)/FETCH_HEAD"
        exit 1'`)
	if err := Pull(t.Context(), f.source); err == nil {
		t.Fatal("expected fetch failure")
	}
	if got := mergeGateGit(t, f.source, "status", "--porcelain"); got != "UU shared.txt" {
		t.Fatalf("concurrent merge lost: %q", got)
	}
	if got := mergeGateGit(t, f.source, "rev-parse", "MERGE_HEAD"); got != mergeGateHead(t, f.target) {
		t.Fatalf("unexpected merge head %q", got)
	}
}

func TestPullCancellationLeavesBranchAndIndex(t *testing.T) {
	f := divergentPull(t)
	dir, _, err := ResolveGitDirs(t.Context(), f.source)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(dir, "index")
	data, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	before := mergeGateHead(t, f.source)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	marker := filepath.Join(f.root, "fetch-started")
	t.Setenv("PULL_FETCH_STARTED", marker)
	mergeGateGit(t, f.source, "config", "remote.upstream.uploadpack", `sh -c 'touch "$PULL_FETCH_STARTED"; sleep 15; exit 1'`)
	done := make(chan error, 1)
	go func() { done <- Pull(ctx, f.source) }()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("pull ended before fetching: %v", err)
		case <-deadline.C:
			cancel()
			t.Fatalf("fetch did not start: %v", <-done)
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("pull = %v", err)
	}
	assertPullFile(t, index, string(data))
	if got := mergeGateHead(t, f.source); got != before {
		t.Fatalf("HEAD changed to %s", got)
	}
}

func TestPullRecoversRejectedMergeCommit(t *testing.T) {
	f := divergentPull(t)
	f.commit(t, f.source, "shared.txt", "base\n", "revert conflict")
	f.commit(t, f.source, "other", "local work\n", "independent change")
	mergeGateGit(t, f.source, "config", "pull.rebase", "false")
	hook := filepath.Join(f.target, ".git", "hooks", "pre-merge-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho rejected-by-hook >&2\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	before := mergeGateHead(t, f.source)
	err := Pull(t.Context(), f.source)
	if err == nil || !strings.Contains(err.Error(), "rejected-by-hook") {
		t.Fatalf("hook did not reject merge: %v", err)
	}
	assertPullRecovered(t, f.source)
	if got := mergeGateHead(t, f.source); got != before {
		t.Fatalf("HEAD changed to %s", got)
	}
	assertPullFile(t, filepath.Join(f.source, "other"), "local work\n")
}

func assertPullRecovered(t *testing.T, cwd string) {
	t.Helper()
	dir, _, err := ResolveGitDirs(t.Context(), cwd)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"MERGE_HEAD", "rebase-merge", "rebase-apply"} {
		if _, err := os.Lstat(filepath.Join(dir, marker)); !os.IsNotExist(err) {
			t.Fatalf("expected %s absent, got %v", marker, err)
		}
	}
	if got := mergeGateGit(t, cwd, "status", "--porcelain"); got != "" {
		t.Fatalf("failed pull left %q", got)
	}
}

func TestPullFirstCommitOnNamedBranch(t *testing.T) {
	f := divergentPull(t)
	empty := t.TempDir()
	mergeGateGit(t, empty, "init", "-b", "main")
	mergeGateGit(t, empty, "remote", "add", "upstream", filepath.Join(f.root, "remote.git"))
	mergeGateGit(t, empty, "config", "branch.main.remote", "upstream")
	mergeGateGit(t, empty, "config", "branch.main.merge", "refs/heads/main")
	if err := Pull(t.Context(), empty); err != nil {
		t.Fatal(err)
	}
	if got := mergeGateHead(t, empty); got != mergeGateHead(t, f.target) {
		t.Fatalf("first pull got %s", got)
	}
}
