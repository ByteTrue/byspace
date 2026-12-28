package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mergeTestTopic(ctx context.Context, source string) error {
	return MergeLocal(ctx, source, "main", "merge", true, func(_ string, apply func() error) error {
		return apply()
	})
}

func TestLocalMergeLegacyGit(t *testing.T) {
	f := newMergeGateFixture(t)
	f.commit(t, f.target, "base.txt", "base\n", "base")
	source := f.commit(t, f.source, "topic.txt", "topic\n", "topic")
	before := mergeGateGit(t, f.target, "worktree", "list", "--porcelain")
	mergeGateForceLegacyGit(t)
	if err := mergeTestTopic(t.Context(), f.source); err != nil {
		t.Fatal(err)
	}
	mergeGateGit(t, f.target, "merge-base", "--is-ancestor", source, "HEAD")
	if mergeGateStatus(t, f.target) != "" {
		t.Fatal("dirty base after merge")
	}
	// Compare registrations independently of the new commit.
	after := mergeGateGit(t, f.target, "worktree", "list", "--porcelain")
	if strings.Count(after, "worktree ") != strings.Count(before, "worktree ") {
		t.Fatalf("worktree registrations changed: %s", after)
	}
}

func TestLocalMergeIgnoredPathCollisions(t *testing.T) {
	for _, tc := range []struct {
		local, incoming string
		allow           bool
	}{
		{"cache/private", "cache/private", false},
		{"cache/private", "cache", false},
		{"cache", "cache/file", false},
		{"cache/private", "cache/shared", true},
	} {
		t.Run(tc.local+" to "+tc.incoming, func(t *testing.T) {
			f := newMergeGateFixture(t)
			f.commit(t, f.target, "base.txt", "base\n", "base")
			f.commit(t, f.source, tc.incoming, "topic\n", "topic")
			mergeGateWrite(t, f.target, ".git/info/exclude", "/cache\n")
			mergeGateWrite(t, f.target, tc.local, "private")
			before := mergeGateHead(t, f.target)
			err := mergeTestTopic(t.Context(), f.source)
			if (err == nil) != tc.allow {
				t.Fatalf("merge: %v, want success=%v", err, tc.allow)
			}
			moved := mergeGateHead(t, f.target) != before
			if moved != tc.allow {
				t.Fatalf("target moved = %t, want %t", moved, tc.allow)
			}
			got, err := os.ReadFile(filepath.Join(f.target, tc.local))
			preserved := err == nil && string(got) == "private"
			if !preserved {
				t.Fatalf("ignored data: %q (%v)", got, err)
			}
		})
	}
}

func TestLocalMergeSquashStopsWhenGitHookChangesTarget(t *testing.T) {
	f := newMergeGateFixture(t)
	f.commit(t, f.source, "topic.txt", "topic\n", "topic")
	before := mergeGateHead(t, f.target)
	mergeGateGit(t, f.target, "branch", "other")
	hooks := t.TempDir()
	mergeGateGit(t, f.target, "config", "core.hooksPath", filepath.ToSlash(hooks))
	hook := "#!/bin/sh\ngit symbolic-ref HEAD refs/heads/other\n"
	if err := os.WriteFile(filepath.Join(hooks, "post-merge"), []byte(hook), 0755); err != nil {
		t.Fatal(err)
	}
	err := MergeLocal(t.Context(), f.source, "main", "squash", true, func(_ string, apply func() error) error { return apply() })
	if err == nil {
		t.Fatal("unexpected success on a different branch")
	}
	for _, branch := range []string{"other", "main"} {
		if got := mergeGateGit(t, f.target, "rev-parse", branch); got != before {
			t.Fatalf("squash committed to %s: %s", branch, got)
		}
	}
	if got := mergeGateGit(t, f.target, "diff", "--cached", "--name-only"); got != "topic.txt" {
		t.Fatalf("expected recoverable index, got %q", got)
	}
}
