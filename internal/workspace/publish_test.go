package workspace

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/proc"
)

func TestPushDestination(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "gitconfig"))
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	for _, tc := range []struct {
		name          string
		config        [][]string
		destination   string
		refusal       string
		withoutOrigin bool
	}{
		{name: "explicit HEAD mapping", config: [][]string{{"branch.feature/x.pushRemote", "other"}, {"remote.other.push", "+HEAD:refs/heads/published/x"}}, destination: "published/x"},
		{name: "existing upstream", config: [][]string{{"branch.feature/x.remote", "other"}, {"branch.feature/x.merge", "refs/heads/tracked/x"}, {"push.default", "upstream"}}, destination: "tracked/x"},
		{name: "no origin with a confirmed upstream", config: [][]string{{"branch.feature/x.remote", "other"}, {"branch.feature/x.merge", "refs/heads/feature/x"}, {"push.default", "simple"}}, destination: "feature/x", withoutOrigin: true},
		{name: "no origin with differently named upstream", config: [][]string{{"branch.feature/x.remote", "other"}, {"branch.feature/x.merge", "refs/heads/shared"}}, refusal: "do not confirm", withoutOrigin: true},
		{name: "conflicting push default with upstream", config: [][]string{{"remote.pushDefault", "other"}, {"branch.feature/x.remote", "origin"}, {"branch.feature/x.merge", "refs/heads/feature/x"}}, refusal: "differs from upstream"},
		{name: "multiple upstreams", config: [][]string{{"branch.feature/x.remote", "origin"}, {"branch.feature/x.merge", "refs/heads/release/next"}, {"branch.feature/x.merge", "refs/heads/other"}}, refusal: "multiple configured upstream branches"},
		{name: "implicit differently named upstream", config: [][]string{{"branch.feature/x.remote", "origin"}, {"branch.feature/x.merge", "refs/heads/release/next"}}, refusal: "do not confirm"},
		{name: "ambiguous remote", config: [][]string{{"remote.pushDefault", "other"}}, refusal: "Git is set to push to"},
		{name: "multiple push rules", config: [][]string{{"branch.feature/x.pushRemote", "other"}, {"remote.other.push", "HEAD:refs/heads/only/x"}, {"remote.other.push", "HEAD:refs/heads/extra"}}, refusal: "does not name one HEAD destination"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(dir string, args ...string) string {
				t.Helper()
				cmd := proc.Command("git", args...)
				cmd.Dir = dir
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %s: %v", args, out, err)
				}
				return strings.TrimSpace(string(out))
			}
			repo, origin, other := t.TempDir(), t.TempDir(), t.TempDir()
			run(repo, "init", "-b", "feature/x")
			run(repo, "-c", "user.email=test@example.test", "-c", "user.name=Fixture", "commit", "--allow-empty", "-m", "topic")
			for name, dir := range map[string]string{"origin": origin, "other": other} {
				run(dir, "init", "--bare", "-b", "main")
				if name != "origin" || !tc.withoutOrigin {
					run(repo, "remote", "add", name, dir)
				}
			}
			for _, cfg := range tc.config {
				run(repo, "config", "--add", cfg[0], cfg[1])
			}
			before := run(repo, "rev-parse", "HEAD")
			err := Push(t.Context(), repo)
			if tc.refusal != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refusal) {
					t.Fatalf("push error %v, want %q", err, tc.refusal)
				}
				if got := run(other, "for-each-ref"); got != "" {
					t.Fatalf("unexpected refs: %s", got)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if got := run(other, "for-each-ref", "--format=%(objectname) %(refname)"); got != before+" refs/heads/"+tc.destination {
					t.Fatalf("unexpected refs: %s", got)
				}
				if got := run(repo, "rev-parse", "--symbolic-full-name", "@{upstream}"); got != "refs/remotes/other/"+tc.destination {
					t.Fatalf("unexpected upstream: %s", got)
				}
			}
			if got := run(origin, "for-each-ref"); got != "" {
				t.Fatalf("origin unexpectedly updated: %s", got)
			}
			if got := run(repo, "rev-parse", "HEAD"); got != before {
				t.Fatalf("local branch changed: %s", got)
			}
		})
	}
}
