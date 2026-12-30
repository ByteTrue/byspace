package daemon

import (
	"strconv"
	"strings"
)

func checkoutHistory(r checkoutRequest, err error) result {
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
		for _, file := range diff.Files {
			if file["path"] == r.Path && file["status"] == "ok" {
				out["file"] = file
				break
			}
		}
		return out
	}
	base := gitValue(dir, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if base == "" {
		for _, ref := range []string{"main", "master", "trunk"} {
			if _, err := localGit(dir, "", "show-ref", "--verify", "--quiet", "refs/heads/"+ref); err == nil {
				base = "refs/heads/" + ref
				break
			}
		}
	}
	out["baseRef"] = nullable(base)
	// One log process returns both metadata and per-file counts. No shell or pager.
	data, e := localGit(dir, "", "log", "--max-count=100", "--format=%x00%x00%H%x00%h%x00%s%x00%an%x00%aI", "--numstat", "-z", "--no-renames", "--no-textconv", "--no-ext-diff", "--ignore-submodules=all", "--", ":(literal).")
	if e != nil {
		return out
	}
	on := func(rev string) map[string]bool {
		m := map[string]bool{}
		if rev != "" {
			for sha := range strings.SplitSeq(gitValue(dir, "rev-list", "--max-count=5000", rev, "--"), "\n") {
				m[sha] = true
			}
		}
		return m
	}
	remote, baseline := on("@{upstream}"), on(base)
	for chunk := range strings.SplitSeq(data, "\x00\x00") {
		fields := strings.Split(strings.TrimLeft(chunk, "\x00"), "\x00")
		if len(fields) < 5 {
			continue
		}
		files := []result{}
		for _, line := range fields[5:] {
			parts := strings.SplitN(strings.TrimPrefix(line, "\n"), "\t", 3)
			if len(parts) != 3 || privateFile.MatchString(parts[2]) {
				continue
			}
			add, _ := strconv.Atoi(parts[0])
			del, _ := strconv.Atoi(parts[1])
			files = append(files, result{"path": parts[2], "additions": add, "deletions": del})
		}
		out["commits"] = append(out["commits"].([]result), result{"sha": fields[0], "shortSha": fields[1], "subject": fields[2], "authorName": fields[3], "authorDate": fields[4], "files": files, "isOnRemote": remote[fields[0]], "isOnBase": baseline[fields[0]]})
	}
	return out
}
