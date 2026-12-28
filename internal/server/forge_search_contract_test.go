package server

import (
	"encoding/json"
	"testing"

	"github.com/ByteTrue/byspace/internal/testutil"
	"github.com/ByteTrue/byspace/internal/testutil/forgefixture"
	"github.com/ByteTrue/byspace/internal/workspace"
)

// W48. Issues and change requests can share a repository-local number.
func TestForgeSearchNativeNumberContract(t *testing.T) {
	for _, fixture := range []struct {
		forge, binary, host         string
		issueArgs, prArgs, authArgs string
		issue, pr                   string
	}{
		{"github", "gh", "github.com", "issue list", "pr list", "auth status",
			`{"number":1000007,"title":"Issue","url":"https://github.com/acme/app/issues/1000007"}`,
			`{"number":1000007,"title":"Change","url":"https://github.com/acme/app/pull/1000007"}`},
		{"gitlab", "glab", "gitlab.com", "api projects/:id/issues?", "api projects/:id/merge_requests?", "auth status",
			`{"id":201,"iid":1000007,"title":"Issue","web_url":"https://gitlab.com/acme/app/-/issues/1000007"}`,
			`{"id":301,"iid":1000007,"title":"Change","web_url":"https://gitlab.com/acme/app/-/merge_requests/1000007"}`},
		{"gitea", "tea", "codeberg.org", "issues list", "pulls list", "login list",
			`{"index":1000007,"title":"Issue","url":"https://codeberg.org/acme/app/issues/1000007"}`,
			`{"index":"1000007","title":"Change","url":"https://codeberg.org/acme/app/pulls/1000007"}`},
	} {
		t.Run(fixture.forge, func(t *testing.T) {
			testutil.IsolateFileGit(t)
			srv := newIsolatedTestServer(t, t.TempDir())
			repo := forgefixture.Repo(t, "https://"+fixture.host+"/acme/app.git", "feature")
			installForgeSearchCLI(t, fixture.binary, []forgefixture.Rule{
				{Args: fixture.issueArgs, Prefix: true, Stdout: "[" + fixture.issue + "]"},
				{Args: fixture.prArgs, Prefix: true, Stdout: "[" + fixture.pr + "]"},
				{Args: fixture.authArgs},
			})
			request := func(kinds []string) []workspace.ForgeSearchItem {
				t.Helper()
				raw, err := json.Marshal(map[string]any{"type": "forge.search.request", "requestId": "search", "cwd": repo, "kinds": kinds})
				if err != nil {
					t.Fatal(err)
				}
				sink := &recordingSink{}
				srv.handleForgeParityOps(t.Context(), sink, "forge.search.request", raw)
				response := lastSessionPayload[struct {
					Items     []workspace.ForgeSearchItem
					Error     *string
					AuthState string
				}](t, sink, "forge.search.response")
				if response.Error != nil {
					t.Fatalf("search: %s", *response.Error)
				}
				if response.AuthState != "authenticated" {
					t.Errorf("auth: %s", response.AuthState)
				}
				return response.Items
			}
			check := func(items []workspace.ForgeSearchItem, kind, title string) {
				t.Helper()
				if len(items) != 1 {
					t.Fatalf("%s rows: %+v", kind, items)
				}
				item := items[0]
				path := map[string]string{"github": "pull", "gitlab": "-/merge_requests", "gitea": "pulls"}[fixture.forge]
				if kind == "issue" {
					path = "issues"
					if fixture.forge == "gitlab" {
						path = "-/issues"
					}
				}
				wantURL := "https://" + fixture.host + "/acme/app/" + path + "/1000007"
				wrongIdentity := item.Kind != kind || item.Number != 1000007 || item.Forge != fixture.forge
				wrongDisplay := item.Title != title || item.URL != wantURL
				if wrongIdentity || wrongDisplay {
					t.Errorf("expected %s %s #1000007 for %s, got %+v", kind, title, fixture.forge, item)
				}
			}
			both := request(nil)
			if len(both) != 2 {
				t.Fatalf("combined rows: %+v", both)
			}
			byKind := make(map[string][]workspace.ForgeSearchItem)
			for _, item := range both {
				byKind[item.Kind] = append(byKind[item.Kind], item)
			}
			check(byKind["issue"], "issue", "Issue")
			check(byKind["change_request"], "change_request", "Change")
			check(request([]string{"issue"}), "issue", "Issue")
			check(request([]string{"change_request"}), "change_request", "Change")
		})
	}
}

func TestForgeSearchRejectsMalformedOutput(t *testing.T) {
	const valid = `[{"index":7,"title":"Issue"}]`
	for _, fixture := range []struct{ name, output, message string }{
		{"invalid index", `[{"index":"7x","title":"Issue"}]`, "invalid issue index: 7x"},
		{"extra text", valid + "garbage", "unexpected data after issue search results"},
		{"second array", valid + "[]", "unexpected data after issue search results"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			testutil.IsolateFileGit(t)
			repo := forgefixture.Repo(t, "https://codeberg.org/acme/app.git", "feature")
			installForgeSearchCLI(t, "tea", []forgefixture.Rule{
				{Args: "issues list", Prefix: true, Stdout: fixture.output},
			})
			items, err := workspace.SearchIssuesAndPullRequests(t.Context(), repo, "", 20, []string{"issue"})
			if err == nil {
				t.Fatal("expected malformed search output rejection")
			}
			if err.Error() != fixture.message {
				t.Fatalf("expected %q, got %v", fixture.message, err)
			}
			if len(items) != 0 {
				t.Fatalf("unexpected search results: %+v", items)
			}
		})
	}
}

func TestForgeSearchEnterpriseHostContract(t *testing.T) {
	for _, signedIn := range []bool{true, false} {
		name := "authenticated"
		if !signedIn {
			name = "unauthenticated"
		}
		t.Run(name, func(t *testing.T) {
			testutil.IsolateFileGit(t)
			srv := newIsolatedTestServer(t, t.TempDir())
			const host = "ghe.example.invalid"
			repo := forgefixture.Repo(t, "https://"+host+"/acme/app.git", "feature")
			auth := forgefixture.Rule{Args: "auth status --hostname " + host}
			rules := []forgefixture.Rule{auth}
			if signedIn {
				const fields = "number,title,url,state,body,labels,baseRefName,headRefName,updatedAt"
				rules = append(rules, forgefixture.Rule{
					Args:   "pr list --limit 20 --json " + fields + " --search 7",
					Stdout: `[{"number":7,"title":"Review","url":"https://ghe.example.invalid/acme/app/pull/7"}]`,
				})
			} else {
				rules[0].Exit = 1
				rules[0].Stderr = "not logged in"
			}
			raw, err := json.Marshal(map[string]any{"type": "forge.search.request", "requestId": "enterprise", "cwd": repo, "kinds": []string{"change_request"}, "query": "https://" + host + "/acme/app/pull/7/files"})
			if err != nil {
				t.Fatal(err)
			}
			installForgeSearchCLI(t, "gh", rules)
			sink := &recordingSink{}
			srv.handleForgeParityOps(t.Context(), sink, "forge.search.request", raw)
			payload := lastSessionPayload[struct {
				Items     []workspace.ForgeSearchItem
				AuthState string
				Error     *string
			}](t, sink, "forge.search.response")
			if payload.AuthState != name {
				t.Fatalf("auth state: %s", payload.AuthState)
			}
			if signedIn {
				if payload.Error != nil || len(payload.Items) != 1 || payload.Items[0].Number != 7 {
					t.Fatalf("enterprise search: %+v", payload)
				}
			} else if payload.Error == nil || len(payload.Items) != 0 {
				t.Fatalf("signed-out search: %+v", payload)
			}
		})
	}
}

// Shadow all forge CLIs so an unexpected adapter cannot invoke a host CLI.
func installForgeSearchCLI(t *testing.T, expected string, rules []forgefixture.Rule) {
	t.Helper()
	for _, binary := range []string{"gh", "glab", "tea"} {
		if binary == expected {
			forgefixture.Install(t, binary, rules)
		} else {
			forgefixture.Install(t, binary, nil)
		}
	}
}
