// Offline CLI stand-in shared by Windows and Unix. Only responds to the
// fixture repository and uses files next to the executable for coordination.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	dir := filepath.Dir(exe)
	path := func(name string) string { return filepath.Join(dir, name) }
	read := func(name string) string { b, _ := os.ReadFile(path(name)); return string(b) }
	write := func(name string) {
		if os.WriteFile(path(name), []byte("ok"), 0600) != nil {
			os.Exit(2)
		}
	}
	args := strings.Join(os.Args[1:], " ")
	switch read("scenario") {
	case "slow":
		write("waiting")
		for range 200 {
			if _, err := os.Stat(path("release")); err == nil {
				fmt.Println("[]")
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(3)
	case "merged":
		fmt.Println(read("pull.json"))
		return
	case "actions":
		head := read("head")
		switch {
		case strings.HasPrefix(args, "pr list --repo github.com/demo/repo "):
			if read("created") == "" {
				fmt.Println("[]")
				return
			}
			fmt.Printf(`[{"number":8,"title":"Demo","url":"https://github.com/demo/repo/pull/8","state":"OPEN","baseRefName":"trunk","headRefName":"topic","headRefOid":"%s","isCrossRepository":false,"mergeable":"MERGEABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"SUCCESS"}]}]`, head)
		case args == "pr create --repo github.com/demo/repo --head topic --base trunk --title Demo --body Details":
			write("created")
			fmt.Println("https://github.com/demo/repo/pull/8")
		case args == "pr merge 8 --repo github.com/demo/repo --squash --match-head-commit "+head:
			write("merged")
		default:
			os.Exit(1)
		}
		return
	case "read":
		switch {
		case args == "api --hostname github.com repos/demo/repo/check-runs/7":
			fmt.Println(`{"id":7,"head_sha":"abc","name":"unit","status":"completed","conclusion":"failure","output":{"summary":"Tests failed"}}`)
		case args == "api --hostname github.com repos/demo/repo/issues/8/comments?per_page=100":
			fmt.Println(`[{"id":4,"user":{"login":"demo"},"body":"Check tests","created_at":"2026-03-01T00:00:00Z"}]`)
		case args == "api --hostname github.com repos/demo/repo/pulls/8/reviews?per_page=100", args == "api --hostname github.com repos/demo/repo/pulls/8/comments?per_page=100":
			fmt.Println("[]")
		case args == "login list -o json":
			fmt.Println(`[{"name":"local","url":"https://gitea.com"},{"name":"test","url":"https://forgejo.invalid"}]`)
		case strings.HasPrefix(args, "pr list --repo github.com/demo/repo "):
			fmt.Println(`[{"number":8,"title":"Demo","url":"https://github.com/demo/repo/pull/8","state":"OPEN","baseRefName":"trunk","headRefName":"topic","headRefOid":"abc","mergeable":"MERGEABLE","statusCheckRollup":[{"name":"unit","status":"COMPLETED","conclusion":"FAILURE","detailsUrl":"https://github.com/demo/repo/actions/runs/2/job/7"}]}]`)
		case strings.HasPrefix(args, "api --hostname gitlab.com projects/demo%2Frepo/merge_requests?"):
			fmt.Println(`[{"iid":8,"title":"Demo","web_url":"https://gitlab.com/demo/repo/-/merge_requests/8","state":"opened","source_branch":"topic","target_branch":"trunk","sha":"abc","head_pipeline":{"status":"success"}}]`)
		case strings.HasPrefix(args, "api --login ") && strings.Contains(args, " repos/demo/repo/pulls?"):
			host := map[string]string{"local": "gitea.com", "test": "forgejo.invalid"}[os.Args[3]]
			if host == "" {
				os.Exit(1)
			}
			fmt.Printf(`[{"number":8,"title":"Demo","html_url":"https://%s/demo/repo/pulls/8","state":"open","base":{"ref":"trunk"},"head":{"ref":"topic","sha":"abc","repo":{"full_name":"demo/repo"}}}]`, host)
		case strings.HasPrefix(args, "api --login ") && strings.HasSuffix(args, " repos/demo/repo/commits/abc/status"):
			fmt.Println(`{"statuses":[]}`)
		default:
			os.Exit(1)
		}
	default:
		os.Exit(1)
	}
}
