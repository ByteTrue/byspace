package server

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func TestCheckoutGiteaMutation(t *testing.T) {
	testutil.IsolateFileGit(t)
	t.Setenv("BYSPACE_FIXTURE_CALL_LOG", "1")
	forgefixture.Install(t, "gh", nil)
	srv := newWorktreeArchiveTestServer(t)
	topic := createTestWorktree(t, srv)
	root := workspace.WorktreeMainRepoRoot(t.Context(), topic)
	const host = "https://gitea.example.test"
	const repo = host + "/org/app"
	const link = repo + "/pulls/42"
	runGitOut(t, root, "remote", "add", "origin", repo+".git")
	runGitOut(t, root, "remote", "add", "fork", "git@gitea.example.test:alice/app.git")
	runGitOut(t, topic, "config", "branch.feature/x.remote", "fork")
	runGitOut(t, topic, "config", "branch.feature/x.merge", "refs/heads/feature/x")
	bare := t.TempDir()
	runGitOut(t, bare, "init", "--bare", "-b", "main")
	gitLabTestTransport(t, bare)
	sha := runGitOut(t, topic, "rev-parse", "HEAD")
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	ws := dialDiffSession(t, ctx, srv)
	request := func(t *testing.T, op, method string) map[string]any {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.pr." + op + ".request", "cwd": topic, "requestId": t.Name(), "mergeMethod": method, "title": "Fix", "body": "Details", "baseRef": "main"})
		return readUntilSessionType(t, ctx, ws, "checkout.pr."+op+".response", "")
	}
	const api = "api --login work repos/"
	const pulls = api + "org/app/pulls"
	const list = pulls + "?state=open&limit=50&page=1"
	const create = "pr create --login work --repo org/app --title Fix --description Details --head alice:feature/x --base main"
	const base = `{"id":1,"full_name":"org/app","html_url":"` + repo + `","permissions":{"push":true},"allow_squash_merge":true,"allow_merge_commits":true,"allow_rebase":true}`
	const fork = `{"id":2,"full_name":"alice/app","html_url":"` + host + `/alice/app","fork":true,"parent":{"id":1},"permissions":{"push":true}}`
	pr := `{"number":42,"html_url":"` + link + `","state":"open","title":"Fix","merged":false,"mergeable":true,"head":{"ref":"feature/x","sha":"` + sha + `","repo":` + fork + `},"base":{"ref":"main","repo":` + base + `}}`
	rules := []forgefixture.Rule{
		{Args: "login list -o json", Stdout: `[{"name":"work","url":"` + host + `"}]`},
		{Args: api + "org/app", Stdout: base},
		{Args: api + "alice/app", Stdout: fork},
		{Args: api + "org/app/branches/main", Stdout: `{"name":"main","commit":{"id":"base"}}`},
		{Args: api + "alice/app/branches/feature%2Fx", Stdout: `{"name":"feature/x","commit":{"id":"` + sha + `"}}`},
	}
	for _, tc := range []struct {
		name   string
		index  int
		output string
	}{
		{"signed out", 0, "[]"},
		{"other login", 0, `[{"name":"work","url":"https://other.test"}]`},
		{"foreign repository", 1, strings.ReplaceAll(base, repo, host+"/another/app")},
		{"unrelated fork", 2, strings.ReplaceAll(fork, `"parent":{"id":1}`, `"parent":{"id":3}`)},
		{"no push permission", 2, strings.ReplaceAll(fork, `"push":true`, `"push":false`)},
		{"base missing", 3, "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtures := append([]forgefixture.Rule{}, rules...)
			fixtures[tc.index].Stdout = tc.output
			log := forgefixture.Install(t, "tea", append(fixtures, forgefixture.Rule{Args: list, Stdout: "[]"}))
			got := request(t, "create", "")
			calls, err := os.ReadFile(log)
			if err != nil || got["error"] == nil || got["url"] != nil || strings.Contains(string(calls), "pr create") || runGitOut(t, bare, "for-each-ref") != "" {
				t.Fatalf("unsafe publication: %+v calls=%s", got, calls)
			}
		})
	}
	t.Run("fork publication", func(t *testing.T) {
		log := forgefixture.Install(t, "tea", append(rules, forgefixture.Rule{Args: list, Stdout: "[]", NextStdout: "[" + pr + "]"}, forgefixture.Rule{Args: create, Stdout: link}, forgefixture.Rule{Args: pulls + "/42", Stdout: pr}))
		got := request(t, "create", "")
		calls, _ := os.ReadFile(log)
		if got["url"] != link || got["number"] != float64(42) || got["error"] != nil || strings.Count(string(calls), create) != 1 {
			t.Fatalf("create: %+v calls=%s", got, calls)
		}
		if runGitOut(t, bare, "rev-parse", "refs/heads/feature/x") != sha {
			t.Fatal("wrong published commit")
		}
	})
	t.Run("lost create reply and explicit retry", func(t *testing.T) {
		log := forgefixture.Install(t, "tea", append(rules,
			forgefixture.Rule{Args: list, Stdout: "[]", NextStdout: "[" + pr + "]"},
			forgefixture.Rule{Args: create, Exit: 1, Stderr: "lost reply"},
			forgefixture.Rule{Args: pulls + "/42", Stdout: pr}))
		for attempt := range 2 {
			if attempt == 1 {
				t.Setenv("GIT_ALLOW_PROTOCOL", "file")
			} // A second push must not be required.
			got := request(t, "create", "")
			if got["url"] != link || got["error"] != nil {
				t.Fatalf("recovery: %+v", got)
			}
		}
		calls, err := os.ReadFile(log)
		if err != nil || strings.Count(string(calls), create) != 1 {
			t.Fatalf("duplicate create: %s %v", calls, err)
		}
	})
	const probe = "api --login work --include version"
	const ok = "HTTP/2.0 200 OK\nContent-Type: application/json\n\n"
	const server = `{"version":"1.24.7"}`
	merge := func(method string) string {
		return "api --login work --include --method POST -f do=" + method + " -f head_commit_id=" + sha +
			" -F force_merge=false -F merge_when_checks_succeed=false -F delete_branch_after_merge=false repos/org/app/pulls/42/merge"
	}
	for _, tc := range []struct{ name, header, body string }{
		{"unsupported CLI", "", ""},
		{"unknown server", ok, `{"version":"1.28.0"}`},
		{"development server", ok, `{"version":"1.27.0+dev"}`},
		{"missing version status", "", server},
		{"rejected probe", "HTTP/1.1 403 Forbidden", server},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := forgefixture.Install(t, "tea", append(rules,
				forgefixture.Rule{Args: probe, Stdout: tc.body, Stderr: tc.header},
				forgefixture.Rule{Args: list, Stdout: "[" + pr + "]"},
				forgefixture.Rule{Args: pulls + "/42", Stdout: pr}))
			got := request(t, "merge", "merge")
			calls, err := os.ReadFile(log)
			if err != nil || got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "direct merge unavailable") || strings.Contains(string(calls), "POST") || strings.Contains(string(calls), "pr merge") {
				t.Fatalf("unsupported merge: %+v calls=%s", got, calls)
			}
		})
	}
	rules = append(rules, forgefixture.Rule{Args: probe, Stdout: server, Stderr: ok})
	for _, tc := range []struct{ name, header string }{
		{"conflict despite CLI success", "HTTP/1.1 409 Conflict"},
		{"forbidden despite CLI success", "HTTP/2.0 403 Forbidden"},
		{"scheduled response", "HTTP/1.1 201 Created"},
		{"missing HTTP status", ""},
		{"conflicting HTTP status", ok + "HTTP/1.1 409 Conflict"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := forgefixture.Install(t, "tea", append(rules,
				forgefixture.Rule{Args: list, Stdout: "[" + pr + "]"},
				forgefixture.Rule{Args: pulls + "/42", Stdout: pr},
				forgefixture.Rule{Args: merge("merge"), Stderr: tc.header}))
			got := request(t, "merge", "merge")
			calls, err := os.ReadFile(log)
			if err != nil || got["success"] != false || got["error"] == nil || strings.Count(string(calls), "POST") != 1 || strings.Contains(string(calls), "pr merge") {
				t.Fatalf("unexpected merge: %+v calls=%s", got, calls)
			}
		})
	}
	for _, method := range []string{"merge", "squash", "rebase"} {
		t.Run(method, func(t *testing.T) {
			log := forgefixture.Install(t, "tea", append(rules,
				forgefixture.Rule{Args: list, Stdout: "[" + pr + "]"},
				forgefixture.Rule{Args: pulls + "/42", Stdout: pr},
				forgefixture.Rule{Args: merge(method), Stderr: ok}))
			got := request(t, "merge", method)
			calls, err := os.ReadFile(log)
			if got["success"] != true || err != nil || strings.Count(string(calls), merge(method)) != 1 {
				t.Fatalf("merge: %+v calls=%s", got, calls)
			}
		})
	}
	for _, tc := range []struct{ name, from, to string }{
		{"head changed", sha, "other"},
		{"base changed", `"ref":"main"`, `"ref":"release"`},
		{"missing readiness", `"mergeable":true`, `"mergeable":null`},
		{"draft", `"title":"Fix"`, `"title":"WIP: Fix"`},
		{"already merged", `"merged":false`, `"merged":true`},
		{"unknown merged", `"merged":false`, `"merged":null`},
		{"wrong URL", link, host + "/elsewhere/app/pulls/42"},
		{"wrong fork", `"id":2`, `"id":9`},
		{"missing permission", `"push":true`, `"push":false`},
		{"unavailable style", `"allow_squash_merge":true`, `"allow_squash_merge":false`},
		{"unrelated source", `"parent":{"id":1}`, `"parent":{"id":9}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixtures := append([]forgefixture.Rule{}, rules...)
			fixtures = append(fixtures, forgefixture.Rule{Args: list, Stdout: "[" + pr + "]"}, forgefixture.Rule{Args: pulls + "/42", Stdout: pr})
			for i := range fixtures {
				fixtures[i].NextStdout = strings.ReplaceAll(fixtures[i].Stdout, tc.from, tc.to)
			}
			log := forgefixture.Install(t, "tea", fixtures)
			got := request(t, "merge", "squash")
			calls, err := os.ReadFile(log)
			if err != nil || got["error"] == nil || got["success"] != false || strings.Contains(string(calls), "pr merge") || strings.Contains(string(calls), "POST") {
				t.Fatalf("unsafe merge: %+v calls=%s", got, calls)
			}
		})
	}
	t.Run("lost merge reply", func(t *testing.T) {
		merged := strings.NewReplacer(`"merged":false`, `"merged":true`, `"state":"open"`, `"state":"closed"`).Replace(pr)
		log := forgefixture.Install(t, "tea", append(rules, forgefixture.Rule{Args: list, Stdout: "[" + pr + "]"}, forgefixture.Rule{Args: pulls + "/42", Stdout: pr, ThirdStdout: merged}, forgefixture.Rule{Args: merge("rebase"), Exit: 1}))
		got := request(t, "merge", "rebase")
		calls, err := os.ReadFile(log)
		if err != nil || got["success"] != true || strings.Count(string(calls), "POST") != 1 || strings.Contains(string(calls), "pr merge") {
			t.Fatalf("reconciliation: %+v calls=%s", got, calls)
		}
	})
	t.Run("no scheduling", func(t *testing.T) {
		log := forgefixture.Install(t, "tea", nil)
		for _, enabled := range []bool{true, false} {
			sendSessionFrame(t, ctx, ws, map[string]any{"type": "checkout.forge.set_auto_merge.request", "cwd": topic, "requestId": t.Name(), "enabled": enabled, "mergeMethod": "merge"})
			got := readUntilSessionType(t, ctx, ws, "checkout.forge.set_auto_merge.response", "")
			if got["success"] != false || !strings.Contains(fmt.Sprint(got["error"]), "unavailable on Gitea") {
				t.Fatalf("schedule: %+v", got)
			}
		}
		if _, err := os.Stat(log); !os.IsNotExist(err) {
			t.Fatal("auto-merge reached tea")
		}
	})
	t.Run("gate shared with main checkout", func(t *testing.T) {
		err := workspace.WithCheckoutMutation(ctx, root, func() error {
			for _, op := range []string{"create", "merge"} {
				if got := request(t, op, "merge"); !strings.Contains(fmt.Sprint(got["error"]), "another Git operation") {
					t.Fatalf("busy: %+v", got)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("stale source after publication", func(t *testing.T) {
		fixtures := append([]forgefixture.Rule{}, rules...)
		fixtures[4].Stdout = strings.ReplaceAll(fixtures[4].Stdout, sha, "stale")
		log := forgefixture.Install(t, "tea", append(fixtures, forgefixture.Rule{Args: list, Stdout: "[]"}))
		got := request(t, "create", "")
		calls, err := os.ReadFile(log)
		if err != nil || !strings.Contains(fmt.Sprint(got["error"]), "published commit") || strings.Contains(string(calls), "pr create") {
			t.Fatalf("stale source: %+v calls=%s", got, calls)
		}
	})
	t.Run("bad create URL", func(t *testing.T) {
		forgefixture.Install(t, "tea", append(rules, forgefixture.Rule{Args: list, Stdout: "[]"}, forgefixture.Rule{Args: create, Stdout: host + "/other/app/pulls/42"}))
		if got := request(t, "create", ""); got["url"] != nil || !strings.Contains(fmt.Sprint(got["error"]), "URL") {
			t.Fatalf("foreign URL: %+v", got)
		}
	})
}
