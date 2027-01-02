package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Never pass an unchecked remote name to a transport. Resolve a single
// destination, then use that literal value and explicit branch refspecs.
func (a *access) syncCheckout(p *peer, r checkoutRequest, err error) result {
	fail := func(code, msg string) result { return result{"success": false, "error": checkoutError(code, msg)} }
	blocked := fail("NOT_ALLOWED", "Approve this repository, operation and exact remote in local Git settings")
	if err != nil {
		return blocked
	}
	dir, err := repository(r.Cwd)
	if err != nil || dir != r.Cwd {
		return blocked
	}
	branch := gitValue(dir, "branch", "--show-current")
	if branch == "" || strings.HasPrefix(branch, "-") {
		return blocked
	}
	remote := gitValue(dir, "config", "--local", "--get", "branch."+branch+".remote")
	if r.Type == "checkout_push_request" {
		if push := gitValue(dir, "config", "--local", "--get", "branch."+branch+".pushRemote"); push != "" {
			remote = push
		} else if push = gitValue(dir, "config", "--local", "--get", "remote.pushDefault"); push != "" {
			remote = push
		}
	}
	if remote == "" {
		remote = "origin"
	}
	if !repositoryName.MatchString("r/" + remote) {
		return blocked
	}
	dest := gitValue(dir, "config", "--local", "--get-all", "remote."+remote+".url")
	if dest == "" || strings.ContainsAny(dest, "\r\n") {
		return blocked
	}
	grant := a.gitGrant(dir, dest)
	fetch, push := r.Type != "checkout_push_request", r.Type == "checkout_push_request" || r.Type == "checkout.sync.request"
	if fetch && !slices.Contains(grant.Operations, "fetch") || push && !slices.Contains(grant.Operations, "push") || r.ForceWithLease && !slices.Contains(grant.Operations, "forceWithLease") {
		return blocked
	}
	protocol := "https"
	if filepath.IsAbs(dest) {
		protocol = "file"
		if safeTreeParent(dest, false) != nil || gitValue(dir, "--git-dir="+dest, "rev-parse", "--is-bare-repository") != "true" {
			return blocked
		}
		if _, e := os.Lstat(filepath.Join(dest, "hooks")); !os.IsNotExist(e) {
			return blocked
		}
		keys, e := localGit(dir, "", "--git-dir="+dest, "config", "--local", "--no-includes", "--name-only", "--list")
		if e != nil {
			return blocked
		}
		for key := range strings.SplitSeq(keys, "\n") {
			if !slices.Contains([]string{"core.repositoryformatversion", "core.filemode", "core.bare", "core.ignorecase", "core.symlinks", "core.logallrefupdates", "core.precomposeunicode"}, key) {
				return blocked
			}
		}
	} else if !strings.HasPrefix(dest, "https://") || !originName.MatchString(dest) || strings.Contains(dest, "..") {
		return blocked
	}
	// Block local transport overrides, URL rewrites, credential helpers,
	// per-URL headers, custom merge drivers and active Git programs.
	keys, e := localGit(dir, "", "config", "--local", "--no-includes", "--list", "--name-only")
	if e != nil {
		return blocked
	}
	for key := range strings.SplitSeq(strings.ToLower(keys), "\n") {
		if strings.HasPrefix(key, "remote.") && (strings.HasSuffix(key, ".url") || strings.HasSuffix(key, ".fetch")) {
			continue
		}
		if strings.HasPrefix(key, "branch.") && !strings.HasSuffix(key, ".mergeoptions") {
			continue
		}
		if strings.HasPrefix(key, "user.") || strings.HasPrefix(key, "core.") && !strings.Contains(key, "command") && !strings.Contains(key, "proxy") && !strings.Contains(key, "editor") {
			continue
		}
		if key != "remote.pushdefault" {
			return blocked
		}
	}
	upstream := gitValue(dir, "config", "--local", "--get", "branch."+branch+".merge")
	if upstream == "" {
		upstream = "refs/heads/" + branch
	}
	if !strings.HasPrefix(upstream, "refs/heads/") || gitValue(dir, "check-ref-format", "--normalize", upstream) != upstream {
		return blocked
	}
	tracking := "refs/remotes/" + remote + "/" + strings.TrimPrefix(upstream, "refs/heads/")
	git := func(args ...string) (string, error) {
		a.mu.Lock()
		allowed := a.peers[p] && a.caller(p).can("workspace.write")
		if allowed {
			root, e := a.fileRoot(r.Cwd)
			allowed = e == nil
			if allowed {
				root.Close()
			}
		}
		a.mu.Unlock()
		if !allowed || gitValue(dir, "branch", "--show-current") != branch || gitValue(dir, "config", "--local", "--get-all", "remote."+remote+".url") != dest || !slices.Equal(a.gitGrant(dir, dest).Operations, grant.Operations) {
			return "", denied
		}
		options := []string{"-c", "http.followRedirects=false", "-c", "http.sslVerify=true", "-c", "commit.gpgSign=false", "-c", "merge.gpgSign=false", "-c", "user.useConfigOnly=true"}
		if args[0] == "rebase" {
			identity, _ := checkoutIdentity(dir, p.account == "owner")
			options = append(options, identity...)
		}
		return gitWithProtocol(dir, "", protocol, append(options, args...)...)
	}
	if fetch {
		spec := "+" + upstream + ":" + tracking
		if r.Type == "checkout.fetch.request" {
			spec = "+refs/heads/*:refs/remotes/" + remote + "/*"
		}
		if _, e = git("fetch", "--no-tags", "--no-recurse-submodules", "--", dest, spec); e != nil {
			return fail("UNKNOWN", "Fetch failed")
		}
		if r.Type != "checkout.fetch.request" {
			if r.Rebase {
				_, e = git("rebase", tracking)
			} else {
				_, e = git("merge", "--ff-only", tracking)
			}
			if e != nil {
				if gitValue(dir, "ls-files", "-u") != "" {
					return fail("MERGE_CONFLICT", "Resolve conflicts in the checkout")
				}
				return fail("UNKNOWN", "Could not integrate upstream. Check local changes and divergence.")
			}
		}
	}
	if push {
		args := []string{"push", "--porcelain", "--no-recurse-submodules"}
		local := "refs/heads/" + branch
		if r.ForceWithLease {
			known := gitValue(dir, "rev-parse", "--verify", "refs/remotes/"+remote+"/"+branch)
			if known == "" {
				return blocked
			}
			args = append(args, "--force-with-lease="+local+":"+known)
		}
		head := gitValue(dir, "rev-parse", "--verify", "HEAD")
		if head == "" {
			return fail("UNKNOWN", "Commit before pushing")
		}
		if _, e = git(append(args, "--", dest, head+":"+local)...); e != nil {
			return fail("UNKNOWN", "Push rejected or unavailable")
		}
		if _, e = localGit(dir, "", "update-ref", "refs/remotes/"+remote+"/"+branch, head); e != nil {
			return fail("UNKNOWN", "Pushed, but tracking ref update failed")
		}
		if gitValue(dir, "config", "--get", "branch."+branch+".remote") == "" {
			if _, e = localGit(dir, "", "branch", "--set-upstream-to="+remote+"/"+branch, branch); e != nil {
				return fail("UNKNOWN", "Pushed, but tracking configuration failed")
			}
		}
	}
	return result{"success": true, "error": nil}
}
