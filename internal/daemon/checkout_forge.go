package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/config"
)

// Only the local owner can add grants, using daemon config set gitGrants.
// Matching the repository root and the entire remote keeps a changed origin,
// fork, or another checkout from inheriting an existing approval.
type gitGrant struct {
	Root, Remote, Forge string
	Operations          []string
}

func (a *access) gitGrant(dir, remote string) gitGrant {
	doc, err := config.Read(a.home)
	if err != nil {
		return gitGrant{}
	}
	raw, _ := json.Marshal(doc["gitGrants"])
	var grants []gitGrant
	if json.Unmarshal(raw, &grants) == nil {
		for _, grant := range grants {
			if grant.Root == dir && grant.Remote == remote && remote != "" {
				return grant
			}
		}
	}
	return gitGrant{}
}

type forgeTarget struct {
	gitGrant
	host, project, branch, cli, login string
}

func (a *access) forgeTarget(dir string) forgeTarget {
	remote := gitValue(dir, "config", "--local", "--get-all", "remote.origin.url")
	t := forgeTarget{gitGrant: a.gitGrant(dir, remote), branch: gitValue(dir, "branch", "--show-current")}
	parts := originName.FindStringSubmatch(remote)
	if parts == nil || parts[2] != "" || strings.HasPrefix(remote, "http://") {
		return forgeTarget{}
	}
	t.host = strings.ToLower(parts[1])
	t.project = strings.TrimSuffix(parts[3], ".git")
	for _, seg := range strings.Split(t.project, "/") {
		if !repositoryName.MatchString("a/" + seg) {
			return forgeTarget{}
		}
	}
	known := map[string]string{"github.com": "github", "gitlab.com": "gitlab", "gitea.com": "gitea", "codeberg.org": "codeberg"}[t.host]
	if known != "" && t.Forge != "" && known != t.Forge {
		return forgeTarget{}
	}
	if known != "" {
		t.Forge = known
	}
	if !strings.Contains(t.project, "/") || t.Forge != "gitlab" && !repositoryName.MatchString(t.project) {
		return forgeTarget{}
	}
	t.cli = map[string]string{"github": "gh", "gitlab": "glab", "gitea": "tea", "forgejo": "tea", "codeberg": "tea"}[t.Forge]
	return t
}

var cliFailed = errors.New("Forge request failed")

func (t forgeTarget) run(args ...string) (string, error) {
	path, err := exec.LookPath(t.cli)
	if err != nil || !filepath.IsAbs(path) {
		return "", exec.ErrNotFound
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	configureGitProcess(cmd)
	// CLI owns login. No token, shell, repository config, pager or proxy is inherited.
	cmd.Dir = os.TempDir()
	cmd.Env = []string{"GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "GLAB_PROMPT_DISABLED=1", "NO_COLOR=1", "GH_PAGER=", "PAGER=", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
	for _, k := range []string{"PATH", "SYSTEMROOT", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "TMPDIR", "TEMP", "TMP"} {
		if v := os.Getenv(k); v != "" {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	b, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && (exit.ExitCode() == 4 || strings.Contains(string(exit.Stderr), "401")) {
			return "", denied
		}
		return "", cliFailed
	}
	if len(b) > 4<<20 {
		return "", cliFailed
	}
	return strings.TrimSpace(string(b)), nil
}
func (t *forgeTarget) teaLogin() error {
	raw, e := t.run("login", "list", "-o", "json")
	if e != nil {
		return e
	}
	var logins []struct{ Name, URL string }
	if json.Unmarshal([]byte(raw), &logins) != nil {
		return cliFailed
	}
	for _, l := range logins {
		if strings.TrimSuffix(l.URL, "/") == "https://"+t.host && l.Name != "" && !strings.HasPrefix(l.Name, "-") {
			t.login = l.Name
			return nil
		}
	}
	return denied
}
func (t forgeTarget) webURL(n int) string {
	segment := "/pulls/"
	if t.Forge == "github" {
		segment = "/pull/"
	} else if t.Forge == "gitlab" {
		segment = "/-/merge_requests/"
	}
	return "https://" + t.host + "/" + t.project + segment + strconv.Itoa(n)
}
func (t forgeTarget) read() (result, string, error) {
	var raw string
	var e error
	switch t.cli {
	case "gh":
		raw, e = t.run("pr", "list", "--repo", t.host+"/"+t.project, "--head", t.branch, "--state", "all", "--limit", "20", "--json", "number,title,url,state,baseRefName,headRefName,headRefOid,isDraft,isCrossRepository,mergeable,statusCheckRollup,reviewDecision")
	case "glab":
		raw, e = t.run("api", "--hostname", t.host, "projects/"+url.PathEscape(t.project)+"/merge_requests?scope=all&source_branch="+url.QueryEscape(t.branch)+"&order_by=updated_at")
	case "tea":
		raw, e = t.run("api", "--login", t.login, "repos/"+t.project+"/pulls?state=all&sort=recentupdate&limit=50")
	default:
		return nil, "", denied
	}
	if e != nil {
		return nil, "", e
	}
	var items []result
	if json.Unmarshal([]byte(raw), &items) != nil || items == nil {
		return nil, "", cliFailed
	}
	for _, item := range items {
		head, base, sha, link := str(item["headRefName"]), str(item["baseRefName"]), str(item["headRefOid"]), str(item["url"])
		state := strings.ToLower(str(item["state"]))
		draft := item["isDraft"] == true
		number, _ := item["number"].(float64)
		checks := []result{}
		aggregate := "none"
		add := func(name, status, link string) {
			if name == "" {
				return
			}
			switch strings.ToLower(status) {
			case "success", "passed":
				status = "success"
			case "failure", "failed", "error", "timed_out", "action_required":
				status = "failure"
			case "cancelled", "canceled":
				status = "cancelled"
			case "skipped", "neutral":
				status = "skipped"
			default:
				status = "pending"
			}
			if status == "failure" {
				aggregate = "failure"
			} else if aggregate != "failure" && status != "success" {
				aggregate = "pending"
			} else if aggregate == "none" {
				aggregate = "success"
			}
			if !strings.HasPrefix(link, "https://"+t.host+"/") {
				link = ""
			}
			entry := result{"name": name, "status": status, "url": nullable(link)}
			if runs, ok := strings.CutPrefix(link, "https://"+t.host+"/"+t.project+"/actions/runs/"); ok {
				run, job, _ := strings.Cut(runs, "/job/")
				if id, e := strconv.Atoi(run); e == nil && id > 0 {
					entry["workflowRunId"] = id
				}
				if id, e := strconv.Atoi(job); e == nil && id > 0 {
					entry["checkRunId"] = id
				}
			}
			checks = append(checks, entry)
		}
		mergeable := "UNKNOWN"
		switch t.cli {
		case "gh":
			if item["isCrossRepository"] == true {
				continue
			}
			if item["mergeable"] == "MERGEABLE" || item["mergeable"] == "CONFLICTING" {
				mergeable = str(item["mergeable"])
			}
			entries, _ := item["statusCheckRollup"].([]any)
			for _, entry := range entries {
				c := object(entry)
				if c["context"] != nil {
					add(str(c["context"]), str(c["state"]), str(c["targetUrl"]))
				} else {
					add(str(c["name"]), str(c["conclusion"]), str(c["detailsUrl"]))
				}
			}
		case "glab":
			source, _ := item["source_project_id"].(float64)
			target, _ := item["target_project_id"].(float64)
			if source != target {
				continue
			}
			head, base, sha, link = str(item["source_branch"]), str(item["target_branch"]), str(item["sha"]), str(item["web_url"])
			number, _ = item["iid"].(float64)
			draft = item["draft"] == true
			if state == "opened" {
				state = "open"
			}
			if item["has_conflicts"] == true {
				mergeable = "CONFLICTING"
			} else if item["detailed_merge_status"] == "mergeable" {
				mergeable = "MERGEABLE"
			}
			pipeline := object(item["head_pipeline"])
			if status := str(pipeline["status"]); status != "" {
				add("Pipeline", status, str(pipeline["web_url"]))
				if n, ok := pipeline["id"].(float64); ok && n > 0 {
					checks[0]["checkRunId"] = int(n)
				}
			}
		case "tea":
			h := object(item["head"])
			if object(h["repo"])["full_name"] != t.project {
				continue
			}
			head, base, sha, link = str(h["ref"]), str(object(item["base"])["ref"]), str(h["sha"]), str(item["html_url"])
			if item["merged"] == true {
				state = "merged"
			}
			if item["mergeable"] == true {
				mergeable = "MERGEABLE"
			}
			draft = item["draft"] == true
		}
		if head != t.branch {
			continue
		}
		if number < 1 || link != t.webURL(int(number)) || sha == "" || strings.Trim(sha, "0123456789abcdefABCDEF") != "" || base == "" || !slices.Contains([]string{"open", "closed", "merged"}, state) {
			return nil, "", cliFailed
		}
		if t.cli == "tea" {
			data, err := t.run("api", "--login", t.login, "repos/"+t.project+"/commits/"+sha+"/status")
			if err != nil {
				return nil, "", err
			}
			var combined struct {
				Statuses []struct {
					ID             int
					Context, State string
					URL            string `json:"target_url"`
				}
			}
			if json.Unmarshal([]byte(data), &combined) != nil || combined.Statuses == nil {
				return nil, "", cliFailed
			}
			for _, c := range combined.Statuses {
				add(c.Context, c.State, c.URL)
				if c.ID > 0 && c.Context != "" {
					checks[len(checks)-1]["checkRunId"] = c.ID
				}
			}
		}
		owner, repo, _ := strings.Cut(t.project, "/")
		return result{"forge": t.Forge, "projectPath": t.project, "repoName": repo, "repoOwner": owner, "number": int(number), "url": link, "title": str(item["title"]), "state": state, "isMerged": state == "merged", "isDraft": draft, "headRefName": head, "baseRefName": base, "checks": checks, "checksStatus": aggregate, "mergeable": mergeable}, sha, nil
	}
	return nil, "", nil
}
func (a *access) forgeRequest(p *peer, r checkoutRequest, err error) result {
	out := result{"forge": "unknown", "githubFeaturesEnabled": false, "authState": "no_remote", "status": nil, "error": nil, "success": false, "url": nil, "number": nil}
	if err != nil {
		out["error"] = checkoutError("NOT_ALLOWED", "Workspace unavailable")
		return out
	}
	dir, e := repository(r.Cwd)
	if e != nil {
		return out
	}
	t := a.forgeTarget(dir)
	if t.cli == "" || t.branch == "" {
		return out
	}
	out["forge"] = t.Forge
	if !slices.Contains(t.Operations, "read") {
		out["authState"] = "unauthenticated"
		out["error"] = checkoutError("NOT_ALLOWED", "Owner approval required for this repository and remote")
		return out
	}
	if t.cli == "tea" {
		e = t.teaLogin()
	}
	var status result
	var sha string
	if e == nil {
		status, sha, e = t.read()
	}
	if e != nil {
		switch e {
		case exec.ErrNotFound:
			out["authState"] = "cli_missing"
		case denied:
			out["authState"] = "unauthenticated"
		default:
			out["authState"] = "error"
			out["error"] = checkoutError("UNKNOWN", "Forge request failed")
		}
		return out
	}
	out["githubFeaturesEnabled"], out["authState"], out["status"] = true, "authenticated", status
	if r.Type == "checkout_pr_status_request" && status["isMerged"] == true && status["checksStatus"] == "success" && slices.Contains(t.Operations, "archive") {
		out["archiveHead"] = sha
	}
	if r.forgeRead() && r.Type != "checkout_pr_status_request" {
		t.readDetail(r, status, sha, out)
	} else if !r.forgeRead() {
		a.forgeAction(p, r, t, status, sha, out)
	}
	return out
}

// Called with the directory lock. Never force removal, infer approval from
// a URL, or repeat a completed archive after the owner has restored it.
func (a *access) archiveMerged(p *peer, cwd, sha string, status result) {
	if !a.peers[p] || p.account != "owner" || !a.caller(p).can("workspace.manage") || a.clientSettings["autoArchiveAfterMerge"] != true || !hasTreeStamp(a.db, cwd) {
		return
	}
	t := a.forgeTarget(cwd)
	if !slices.Contains(t.Operations, "archive") || !slices.Contains(t.Operations, "read") || t.branch != status["headRefName"] || t.Forge != status["forge"] || t.project != status["projectPath"] || t.webURL(status["number"].(int)) != status["url"] || gitValue(cwd, "rev-parse", "--verify", "HEAD") != sha {
		return
	}
	if dirty, e := localGit(cwd, "", "status", "--porcelain", "--ignored=matching", "--ignore-submodules=all"); e != nil || dirty != "" {
		return
	}
	if upstream := gitValue(cwd, "rev-parse", "--verify", "@{upstream}"); upstream != "" && upstream != sha {
		return
	}
	var id, previous string
	if a.db.QueryRow("SELECT id,coalesce(json_extract(descriptor,'$.autoArchivedChangeRequestUrl'),'') FROM workspaces WHERE cwd=? AND archived IS NULL AND (SELECT count(*) FROM workspaces WHERE cwd=? AND archived IS NULL)=1", cwd, cwd).Scan(&id, &previous) != nil || previous == status["url"] {
		return
	}
	a.directory(p, directoryRequest{Type: "archive_workspace_request", WorkspaceID: id, autoMergedURL: str(status["url"])})
}

func (a *access) forgeAction(p *peer, r checkoutRequest, t forgeTarget, status result, sha string, out result) {
	op := "create"
	if r.Type == "checkout_pr_merge_request" {
		op = "merge"
	}
	// A slow status lookup must not outlive its grant or the selected branch.
	a.mu.Lock()
	ok := a.peers[p] && p.account == "owner" && a.caller(p).can("workspace.write") && a.caller(p).can("workspace.read")
	if ok {
		root, e := a.fileRoot(r.Cwd)
		ok = e == nil
		if ok {
			root.Close()
		}
	}
	a.mu.Unlock()
	current := a.forgeTarget(t.Root)
	if !ok || current.Remote != t.Remote || current.branch != t.branch || current.Forge != t.Forge || !slices.Contains(current.Operations, op) || !slices.Contains(current.Operations, "read") {
		out["error"] = checkoutError("NOT_ALLOWED", "Separate owner approval required")
		return
	}
	if op == "merge" {
		if status["state"] != "open" || status["isDraft"] != false || status["mergeable"] != "MERGEABLE" || status["checksStatus"] != "success" || sha == "" || gitValue(t.Root, "rev-parse", "--verify", "HEAD") != sha || !slices.Contains([]string{"merge", "squash", "rebase"}, r.MergeMethod) {
			out["error"] = checkoutError("NOT_ALLOWED", "Merge requires matching HEAD, passing checks and a mergeable request")
			return
		}
		id := strconv.Itoa(status["number"].(int))
		var e error
		switch t.cli {
		case "gh":
			_, e = t.run("pr", "merge", id, "--repo", t.host+"/"+t.project, "--"+r.MergeMethod, "--match-head-commit", sha)
		case "glab":
			if r.MergeMethod == "rebase" {
				out["error"] = checkoutError("NOT_ALLOWED", "Use the project's merge strategy")
				return
			}
			var v string
			v, e = t.run("api", "--hostname", t.host, "--method", "PUT", "projects/"+url.PathEscape(t.project)+"/merge_requests/"+id+"/merge", "-f", "sha="+sha, "-f", "squash="+strconv.FormatBool(r.MergeMethod == "squash"))
			var mr result
			if json.Unmarshal([]byte(v), &mr) != nil || mr["state"] != "merged" {
				e = cliFailed
			}
		case "tea":
			_, e = t.run("pr", "merge", id, "--login", t.login, "--repo", t.project, "--style", r.MergeMethod)
		}
		if e != nil {
			out["error"] = checkoutError("UNKNOWN", "Unable to confirm merge")
			return
		}
		out["success"] = true
		return
	}
	base := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(r.BaseRef, "refs/heads/"), "refs/remotes/origin/"), "origin/")
	title := strings.TrimSpace(r.Title)
	if title == "" {
		title = gitValue(t.Root, "log", "-1", "--format=%s")
	}
	if base == "" || title == "" || base == t.branch || gitValue(t.Root, "check-ref-format", "--branch", base) != base || status["state"] == "open" {
		out["error"] = checkoutError("NOT_ALLOWED", "Select a distinct base, title and published branch")
		return
	}
	var v string
	var e error
	switch t.cli {
	case "gh":
		v, e = t.run("pr", "create", "--repo", t.host+"/"+t.project, "--head", t.branch, "--base", base, "--title", title, "--body", r.Body)
	case "glab":
		v, e = t.run("api", "--hostname", t.host, "--method", "POST", "projects/"+url.PathEscape(t.project)+"/merge_requests", "-f", "source_branch="+t.branch, "-f", "target_branch="+base, "-f", "title="+title, "-f", "description="+r.Body)
		var mr result
		if json.Unmarshal([]byte(v), &mr) != nil {
			e = cliFailed
		}
		v = str(mr["web_url"])
	case "tea":
		v, e = t.run("pr", "create", "--login", t.login, "--repo", t.project, "--head", t.branch, "--base", base, "--title", title, "--description", r.Body)
	}
	if e == nil {
		for word := range strings.FieldsSeq(v) {
			n, err := strconv.Atoi(filepath.Base(word))
			if err == nil && n > 0 && word == t.webURL(n) {
				out["number"], out["url"] = n, word
				return
			}
		}
	}
	out["error"] = checkoutError("UNKNOWN", "Unable to confirm change request creation")
}
