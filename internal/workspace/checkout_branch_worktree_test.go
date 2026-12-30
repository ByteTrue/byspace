package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
)

func TestCheckoutBranchWorktreeDestinations(t *testing.T) {
	testutil.IsolateFileGit(t)
	const branch = "release/next"
	const ref = "refs/heads/" + branch
	for _, tc := range []struct {
		name                                       string
		remotes                                    []string
		existing, occupied, brokenOrigin, uncached bool
		refusal, upstream, alias                   string
	}{
		{name: "unique non-origin", remotes: []string{"fork"}, upstream: "refs/remotes/fork/" + branch},
		{name: "uncached origin", remotes: []string{"origin"}, uncached: true, upstream: "refs/remotes/origin/" + branch},
		{name: "dangling origin alias", remotes: []string{"origin"}, uncached: true, alias: "refs/heads/missing"},
		{name: "unique origin", remotes: []string{"origin"}, upstream: "refs/remotes/origin/" + branch},
		{name: "origin wins over another remote", remotes: []string{"origin", "fork"}},
		{name: "existing local wins over origin", remotes: []string{"origin"}, existing: true},
		{name: "externally occupied branch", existing: true, occupied: true, refusal: "already"},
		{name: "different remotes are ambiguous", remotes: []string{"alpha", "beta"}, refusal: "multiple remote-tracking"},
		{name: "missing ref", refusal: "invalid reference"},
		{name: "failed origin fetch", brokenOrigin: true, refusal: "fetch from origin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			gitOutput(t, root, "init", "-q", "-b", "main")
			gitOutput(t, root, "config", "user.name", "Fixture")
			gitOutput(t, root, "config", "user.email", "fixture@example.test")
			gitOutput(t, root, "commit", "--allow-empty", "-m", "root")
			var start string
			if tc.existing {
				gitOutput(t, root, "branch", branch)
				gitOutput(t, root, "tag", branch)
				start = strings.TrimSpace(gitOutput(t, root, "rev-parse", ref))
			}
			if tc.occupied {
				gitOutput(t, root, "worktree", "add", filepath.Join(t.TempDir(), "external"), branch)
			}
			for _, name := range tc.remotes {
				bare := t.TempDir()
				gitOutput(t, bare, "init", "--bare", "-b", "main")
				gitOutput(t, root, "commit", "--allow-empty", "-m", "commit for "+name)
				if tc.uncached {
					gitOutput(t, root, "push", bare, "HEAD:"+ref)
					gitOutput(t, root, "commit", "--allow-empty", "-m", "unrelated")
				}
				gitOutput(t, root, "remote", "add", name, bare)
				if !tc.uncached {
					gitOutput(t, root, "push", name, "HEAD:"+ref)
				}
				if start == "" || name == "origin" && !tc.existing {
					start = strings.TrimSpace(gitOutput(t, bare, "rev-parse", ref))
				}
			}
			if tc.alias != "" {
				gitOutput(t, root, "symbolic-ref", "refs/remotes/origin/"+branch, tc.alias)
			}
			if tc.brokenOrigin {
				gitOutput(t, root, "remote", "add", "origin", filepath.Join(t.TempDir(), "missing"))
			}
			wtBase := t.TempDir()
			before := gitOutput(t, root, "worktree", "list", "--porcelain")
			path, gotBranch, err := CreateWorktreeFromIntent(t.Context(), root, wtBase, WorktreeIntent{Kind: IntentCheckoutBranch, BranchName: branch}, "checkout")
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) || path != "" || gotBranch != "" {
					t.Fatalf("checkout %q %q: %v", path, gotBranch, err)
				}
				if got := gitOutput(t, root, "worktree", "list", "--porcelain"); got != before {
					t.Fatalf("failed checkout changed worktree registrations: %s", got)
				}
				entry := filepath.Join(wtBase, filepath.Base(root), "checkout")
				if _, err := os.Lstat(entry); !os.IsNotExist(err) {
					t.Fatalf("failed checkout left %s: %v", entry, err)
				}
				if exists, err := LocalBranchExists(t.Context(), root, branch); err != nil || exists != tc.existing {
					t.Fatalf("branch existence changed: %v, %v", exists, err)
				}
				return
			}
			if err != nil || gotBranch != branch {
				t.Fatalf("checkout %q %q: %v", path, gotBranch, err)
			}
			if got := strings.TrimSpace(gitOutput(t, path, "symbolic-ref", "HEAD")); got != ref {
				t.Fatalf("HEAD %s, want %s", got, ref)
			}
			if got := strings.TrimSpace(gitOutput(t, root, "rev-parse", ref)); got != start {
				t.Fatalf("branch at %s, want %s", got, start)
			}
			if tc.alias != "" && strings.TrimSpace(gitOutput(t, root, "symbolic-ref", "refs/remotes/origin/"+branch)) != tc.alias {
				t.Fatal("checkout replaced a tracking alias")
			}
			if got := strings.TrimSpace(gitOutput(t, path, "for-each-ref", "--format=%(upstream)", ref)); got != tc.upstream {
				t.Fatalf("upstream %q, want %q", got, tc.upstream)
			}
		})
	}
}
