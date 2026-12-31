package daemon

import (
	"path/filepath"
	"strconv"
	"strings"
)

func (a *access) checkoutHistory(r checkoutRequest, err error) result {
	out := result{"error": nil, "branches": []string{}, "exists": false, "resolvedRef": nil, "isRemote": false, "baseRef": nil, "commits": []result{}, "file": nil, "sha": r.Sha, "path": r.Path}
	dir := ""
	if err == nil {
		dir, err = repository(r.Cwd)
	}
	if r.Type == "branch_suggestions_request" || r.Type == "validate_branch_request" {
		if err != nil {
			out["error"] = "Git checkout required"
			return out
		}
		limit := r.Limit
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		seen := map[string]bool{}
		for line := range strings.SplitSeq(gitValue(dir, "for-each-ref", "--sort=-committerdate", "--format=%(refname)", "refs/heads", "refs/remotes"), "\n") {
			if line == "" || strings.HasSuffix(line, "/HEAD") {
				continue
			}
			name := strings.TrimPrefix(strings.TrimPrefix(line, "refs/heads/"), "refs/remotes/")
			remote := strings.HasPrefix(line, "refs/remotes/")
			if remote {
				_, name, _ = strings.Cut(name, "/")
			}
			if r.Type == "validate_branch_request" {
				if name == r.BranchName || line == r.BranchName || strings.TrimPrefix(line, "refs/remotes/") == r.BranchName {
					out["exists"], out["resolvedRef"], out["isRemote"] = true, line, remote
					if !remote {
						break
					}
				}
				continue
			}
			if r.RefMode == "exact" {
				name = line
			}
			if !seen[name] && strings.Contains(strings.ToLower(name), strings.ToLower(r.Query)) {
				out["branches"] = append(out["branches"].([]string), name)
				seen[name] = true
				if len(seen) >= limit {
					break
				}
			}
		}
		return out
	}
	if err != nil {
		out["error"] = checkoutError("NOT_GIT_REPO", "Checkout unavailable")
		return out
	}
	if r.Type == "checkout.commits.file_diff.request" {
		if r.Sha == "" || gitValue(dir, "rev-parse", "--verify", "--end-of-options", r.Sha+"^{commit}") != r.Sha || privateFile.MatchString(r.Path) {
			out["error"] = checkoutError("NOT_ALLOWED", "Invalid commit or file")
			return out
		}
		r.Head.Kind, r.Head.Rev = "rev", r.Sha
		r.Base.Kind, r.Base.Rev = "rev", r.Sha+"^"
		if gitValue(dir, "rev-parse", "--verify", r.Base.Rev) == "" {
			r.Base.Kind = "empty"
		}
		diff := reviewDiff(r, nil)
		if diff.Error != nil {
			out["error"] = diff.Error
			return out
		}
		for _, file := range diff.Files {
			if file["path"] == r.Path && file["status"] == "ok" {
				out["file"] = file
				break
			}
		}
		return out
	}
	// The wire protocol has a single range, not a cursor. Show the branch
	// followed by the ten commits at its fork, never an arbitrary HEAD slice.
	branch := gitValue(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if branch == "" || gitValue(dir, "rev-parse", "--verify", "HEAD") == "" {
		return out
	}
	fail := func(message string) result { out["error"] = checkoutError("UNKNOWN", message); return out }
	base := gitValue(dir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	candidates := []string{base, "refs/heads/main", "refs/heads/master", "refs/heads/trunk", "refs/remotes/origin/main", "refs/remotes/origin/master", "refs/remotes/origin/trunk"}
	if a != nil && a.db != nil && hasTreeStamp(a.db, dir) {
		var saved string
		a.db.QueryRow("SELECT json_extract(descriptor,'$.baseBranch') FROM workspaces WHERE cwd=? AND archived IS NULL AND json_extract(descriptor,'$.baseBranch') IS NOT NULL ORDER BY seq LIMIT 1", r.Cwd).Scan(&saved)
		if saved == "HEAD" {
			if trees, _ := registeredTrees(dir); len(trees) > 0 {
				saved = trees[0].branch
			}
		}
		if saved != "" {
			candidates = append([]string{saved, "refs/heads/" + saved}, candidates...)
		}
	}
	base = ""
	for _, ref := range candidates {
		if !strings.HasPrefix(ref, "refs/heads/") && !strings.HasPrefix(ref, "refs/remotes/") {
			continue
		}
		if _, e := localGit(dir, "", "show-ref", "--verify", "--quiet", ref); e == nil {
			base = ref
			break
		}
	}
	name := strings.TrimPrefix(base, "refs/heads/")
	if tail, ok := strings.CutPrefix(base, "refs/remotes/"); ok {
		_, name, _ = strings.Cut(tail, "/")
	}
	fork := "HEAD"
	commits := []result{}
	if base != "" && name != branch {
		out["baseRef"] = name
		workspace, ok := readCommitRange(dir, r.Cwd, base+"..HEAD", 1001, false)
		if !ok || len(workspace) > 1000 {
			return fail("Cannot load branch history within the 1000 commit limit")
		}
		commits = workspace
		fork = gitValue(dir, "merge-base", base, "HEAD")
	}
	if fork != "" {
		recent, ok := readCommitRange(dir, r.Cwd, fork, 10, true)
		if !ok {
			return fail("Cannot read base history")
		}
		commits = append(commits, recent...)
	}
	// --remotes only inspects existing local tracking references.
	local, e := localGit(dir, "", "rev-list", "HEAD", "--not", "--remotes", "--")
	if e != nil {
		return fail("Cannot classify local commits")
	}
	unpushed := map[string]bool{}
	for sha := range strings.SplitSeq(local, "\n") {
		unpushed[sha] = true
	}
	for _, c := range commits {
		c["isOnRemote"] = !unpushed[str(c["sha"])]
	}
	out["commits"] = commits
	return out
}

func readCommitRange(dir, cwd, rev string, limit int, onBase bool) ([]result, bool) {
	args := []string{"log", rev, "--max-count=" + strconv.Itoa(limit), "--root", "--diff-merges=first-parent", "--no-show-signature", "--no-relative", "-z", "--format=%x1e%H%x00%h%x00%an%x00%aI%x00%s", "--raw", "--numstat", "-M", "--no-textconv", "--no-ext-diff", "--ignore-submodules=all", "--"}
	if dir != cwd {
		rel, err := filepath.Rel(dir, cwd)
		if err != nil {
			return nil, false
		}
		args = append(args, ":(literal)"+filepath.ToSlash(rel))
	}
	data, e := localGit(dir, "", args...)
	if e != nil || len(data) > 8<<20 {
		return nil, false
	}
	fields := strings.Split(data, "\x00")
	pop := func() string {
		if len(fields) == 0 {
			return ""
		}
		v := fields[0]
		fields = fields[1:]
		return v
	}
	var rows []result
	var commit result
	var statuses map[string]string
	for len(fields) > 0 {
		field := pop()
		if sha, ok := strings.CutPrefix(field, "\x1e"); ok {
			commit = result{"sha": sha, "shortSha": pop(), "authorName": pop(), "authorDate": pop(), "subject": pop(), "isOnBase": onBase, "files": []result{}}
			rows = append(rows, commit)
			statuses = map[string]string{}
			continue
		}
		if commit == nil || field == "" {
			continue
		}
		field = strings.TrimPrefix(field, "\n")
		if strings.HasPrefix(field, ":") {
			mode := field[strings.LastIndexByte(field, ' ')+1:]
			if mode == "" {
				return nil, false
			}
			if mode[0] == 'R' || mode[0] == 'C' {
				pop()
			}
			statuses[pop()] = map[byte]string{'A': "added", 'C': "added", 'D': "deleted", 'R': "renamed", 'M': "modified", 'T': "modified"}[mode[0]]
			continue
		}
		parts := strings.SplitN(field, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		old, path := "", parts[2]
		if path == "" {
			old, path = pop(), pop()
		}
		if path == "" || privateFile.MatchString(old) || privateFile.MatchString(path) {
			continue
		}
		add, _ := strconv.Atoi(parts[0])
		del, _ := strconv.Atoi(parts[1])
		file := result{"path": path, "additions": add, "deletions": del}
		if status := statuses[path]; status != "" {
			file["status"] = status
		}
		commit["files"] = append(commit["files"].([]result), file)
	}
	return rows, true
}
