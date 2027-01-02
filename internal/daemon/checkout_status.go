package daemon

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type checkoutRequest struct {
	owner                                                                     bool
	RepoOwner, RepoName                                                       string
	PrNumber, CheckRunID, WorkflowRunID, ChangeRequestNumber                  int
	Rebase, ForceWithLease                                                    bool
	Title, Body, MergeMethod                                                  string
	Branch, BranchName, Query, RefMode, Message, BaseRef, Strategy, Sha, Path string
	Limit                                                                     int
	Paths                                                                     []string
	AddAll, PaseoOnly                                                         *bool
	StashIndex                                                                *int
	Type, Cwd, RequestID, SubscriptionID                                      string
	Base, Head                                                                struct{ Kind, Rev string }
	MergeBase, IgnoreWhitespace                                               bool
	Compare                                                                   struct {
		Mode, BaseRef    string
		IgnoreWhitespace bool
	}
}

func checkoutError(code, msg string) result { return result{"code": code, "message": msg} }
func (a *access) checkoutFrame(p *peer, raw []byte) bool {
	var r checkoutRequest
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	r.Cwd = filepath.FromSlash(r.Cwd)
	write := false
	switch r.Type {
	case "checkout_commit_request", "checkout_switch_branch_request", "checkout.rename_branch.request", "checkout_merge_request", "checkout_merge_from_base_request", "stash_save_request", "stash_pop_request", "checkout.discard_changes.request":
		write = true
	case "checkout.forge.get_check_details.request", "checkout.github.get_check_details.request", "pull_request_timeline_request", "stash_list_request", "checkout_pr_status_request", "checkout.refresh.request":
	case "checkout_push_request", "checkout_pull_request", "checkout.sync.request", "checkout.fetch.request":
		write = true
	case "checkout_pr_merge_request", "checkout_pr_create_request":
		write = true
	case "diff.subscribe.request", "subscribe_checkout_diff_request", "diff.unsubscribe.request", "unsubscribe_checkout_diff_request":
		a.watchReview(p, r)
		return true
	case "checkout_status_request", "checkout.diff.get.request", "branch_suggestions_request", "validate_branch_request", "checkout.commits.list.request", "checkout.commits.file_diff.request":
	default:
		return false
	}
	if !a.caller(p).can("workspace.read") || write && !a.caller(p).can("workspace.write") {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "permission_denied", "error": "Permission denied"})
		return true
	}
	root, err := a.fileRoot(r.Cwd)
	// Branch selection precedes creation of the first workspace. A registered
	// project may supply suggestions, never file contents or mutation rights.
	if err != nil && (r.Type == "branch_suggestions_request" || r.Type == "validate_branch_request") {
		var active bool
		if a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects WHERE root=?)", r.Cwd).Scan(&active) == nil && active {
			root, err = a.openWorkspaceRoot(r.Cwd)
		}
	}
	if err == nil {
		root.Close()
	}
	var data result
	if r.Type == "checkout.refresh.request" || r.forgeRead() {
		a.scheduleCheckoutRead(p, r, err)
		return true
	} else if r.Type == "checkout_push_request" || r.Type == "checkout_pull_request" || r.Type == "checkout.sync.request" || r.Type == "checkout.fetch.request" {
		if p.account != "owner" {
			err = denied
		}
		a.mu.Unlock()
		data = a.syncCheckout(p, r, err)
		a.mu.Lock()
	} else if strings.HasPrefix(r.Type, "checkout_pr_") {
		if p.account != "owner" {
			err = denied
		}
		a.mu.Unlock()
		data = a.forgeRequest(p, r, err)
		a.mu.Lock()
	} else if write || r.Type == "stash_list_request" {
		r.owner = p.account == a.data.Accounts[0].ID
		data = checkoutAction(r, err)
	} else {
		a.scheduleLocalCheckoutRead(p, r, err)
		return true
	}
	if a.peers[p] && a.caller(p).can("workspace.read") {
		data["cwd"], data["requestId"] = r.Cwd, r.RequestID
		p.emit(strings.TrimSuffix(r.Type, "request")+"response", data)
		if write && data["success"] == true {
			for other := range a.peers {
				if other.wants("checkout_status_update") && a.caller(other).can("workspace.read") {
					a.scheduleCheckoutRead(other, checkoutRequest{Cwd: r.Cwd}, nil)
				}
			}
		}
	}
	return true
}

// The app caches status until pushed, even while the Changes pane is closed.
// Editor actions only affect local Git state, so don't query the forge.
func (a *access) refreshEditedCheckout(cwd string) {
	for other := range a.peers {
		if other.wants("checkout_status_update") && a.caller(other).can("workspace.read") {
			a.scheduleCheckoutRead(other, checkoutRequest{Cwd: cwd, Type: "local"}, nil)
		}
	}
}

func (a *access) readCheckout(r checkoutRequest, err error) result {
	if r.Type == "checkout.diff.get.request" {
		d := reviewDiff(r, err)
		if d.Error != nil && d.Error["code"] != "NOT_GIT_REPO" {
			d.Error = checkoutError("UNKNOWN", str(d.Error["message"]))
		}
		return d.payload()
	} else if r.Type != "checkout_status_request" {
		return a.checkoutHistory(r, err)
	}
	data := result{"isGit": false, "isPaseoOwnedWorktree": false, "repoRoot": nil, "currentBranch": nil, "isDirty": nil, "baseRef": nil, "aheadBehind": nil, "aheadOfOrigin": nil, "behindOfOrigin": nil, "hasRemote": false, "remoteUrl": nil, "error": nil}
	if err != nil {
		data["error"] = checkoutError("NOT_ALLOWED", "Workspace unavailable")
	} else {
		a.checkoutStatus(r.Cwd, data)
	}
	return data
}
func gitValue(dir string, args ...string) string { v, _ := localGit(dir, "", args...); return v }
func gitCounts(dir, ref string) result {
	if ref == "" {
		return nil
	}
	parts := strings.Fields(gitValue(dir, "rev-list", "--left-right", "--count", "HEAD..."+ref, "--"))
	if len(parts) != 2 {
		return nil
	}
	ahead, _ := strconv.Atoi(parts[0])
	behind, _ := strconv.Atoi(parts[1])
	return result{"ahead": ahead, "behind": behind}
}

// Read related values in one Git invocation. Git lowercases section and
// variable names, but branch names (including dots) are case sensitive.
func checkoutRemotes(raw, branch string) (origin, pull, push string) {
	var fallback string
	for entry := range strings.SplitSeq(raw, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		switch key {
		case "remote.origin.url":
			origin = value
		case "remote.pushdefault":
			fallback = value
		case "branch." + branch + ".remote":
			pull = value
		case "branch." + branch + ".pushremote":
			push = value
		}
	}
	if push == "" {
		push = fallback
	}
	if push == "" {
		push = pull
	}
	if push == "" && origin != "" {
		push = "origin"
	}
	return
}

func (a *access) checkoutStatus(cwd string, data result) {
	// Validate configuration at the requested location, before following
	// any repository-supplied worktree path. Reuse it for remote selection.
	var wg sync.WaitGroup
	var config string
	var configErr error
	wg.Go(func() {
		config, configErr = localGit(cwd, "", "config", "--local", "--no-includes", "--null", "--list")
	})
	info, err := localGit(cwd, "", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir", "--short", "HEAD")
	wg.Wait()
	if err != nil {
		// An unborn branch has no HEAD to abbreviate.
		info, err = localGit(cwd, "", "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
		if err != nil {
			return
		}
	}
	fields := strings.Split(info, "\n")
	if configErr != nil || validateLocalConfig(config) != nil || (len(fields) != 3 && len(fields) != 4) {
		data["error"] = checkoutError("NOT_ALLOWED", "Cannot validate repository settings")
		return
	}
	dir := filepath.Clean(fields[0])
	var short, refList string
	if len(fields) == 4 {
		short = fields[3]
	}
	var trees []treeEntry
	wg.Go(func() {
		refList = gitValue(dir, "for-each-ref", "--format=%(HEAD)%00%(refname)%00%(symref)%00%(upstream)", "refs/heads", "refs/remotes")
	})
	if fields[1] != fields[2] {
		wg.Go(func() { trees, _ = registeredTrees(dir) })
	}
	raw, err := localGit(dir, "", "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=all")
	wg.Wait()
	if err != nil {
		data["error"] = checkoutError("UNKNOWN", "Cannot read checkout status")
		return
	}
	var branch, upstream, base string
	refs := map[string]bool{}
	for line := range strings.SplitSeq(refList, "\n") {
		fields := strings.Split(line, "\x00")
		if len(fields) != 4 {
			continue
		}
		ref := fields[1]
		refs[ref] = true
		if fields[0] == "*" && strings.HasPrefix(ref, "refs/heads/") {
			branch, upstream = strings.TrimPrefix(ref, "refs/heads/"), fields[3]
		}
		if ref == "refs/remotes/origin/HEAD" {
			base = fields[2]
		}
	}
	if !refs[upstream] {
		upstream = ""
	}
	relative, _ := filepath.Rel(dir, cwd)
	if relative == "." {
		relative = ""
	}
	data["worktreeRelativeCwd"] = filepath.ToSlash(relative)
	data["isGit"], data["repoRoot"], data["currentBranch"], data["isDirty"] = true, dir, nullable(branch), raw != ""
	data["headShortSha"] = nullable(short)
	conflicts := 0
	for raw != "" {
		var entry string
		entry, raw, _ = strings.Cut(raw, "\x00")
		if len(entry) < 3 {
			continue
		}
		switch entry[:2] {
		case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
			conflicts++
		default:
			// With -z, a rename or copy has a second path without a status.
			if strings.ContainsAny(entry[:2], "RC") {
				_, raw, _ = strings.Cut(raw, "\x00")
			}
		}
	}
	data["hasConflicts"], data["conflictedCount"] = conflicts > 0, conflicts
	origin, pull, push := checkoutRemotes(config, branch)
	data["hasRemote"] = origin != ""
	if originName.MatchString(origin) {
		data["remoteUrl"] = origin
	}
	data["pullRemote"], data["pushRemote"], data["upstreamRef"], data["upstreamState"] = nullable(pull), nullable(push), nullable(upstream), "none"
	if pull != "" {
		data["upstreamState"] = "gone"
	}
	counts := gitCounts(dir, upstream)
	if counts != nil {
		data["aheadOfOrigin"], data["behindOfOrigin"], data["upstreamState"] = counts["ahead"], counts["behind"], "tracked"
	}
	if base == "" {
		for _, name := range []string{"main", "master", "trunk"} {
			if refs["refs/remotes/origin/"+name] {
				base = "refs/remotes/origin/" + name
				break
			}
			if refs["refs/heads/"+name] {
				base = "refs/heads/" + name
				break
			}
		}
	}
	data["defaultBaseRef"] = nullable(base)
	if len(trees) > 0 && trees[0].path != dir {
		data["mainRepoRoot"] = trees[0].path
		if hasTreeStamp(a.db, dir) {
			var saved string
			a.db.QueryRow("SELECT json_extract(descriptor,'$.baseBranch') FROM workspaces WHERE cwd=? AND archived IS NULL AND json_extract(descriptor,'$.baseBranch') IS NOT NULL ORDER BY seq LIMIT 1", cwd).Scan(&saved)
			if saved == "HEAD" && trees[0].branch != "" {
				saved = "refs/heads/" + trees[0].branch
			}
			if saved != "" {
				base = saved
			}
			data["isPaseoOwnedWorktree"] = base != ""
		}
	}
	if base != "" {
		name := strings.TrimPrefix(base, "refs/heads/")
		remote := ""
		if tail, ok := strings.CutPrefix(base, "refs/remotes/"); ok {
			remote, name, _ = strings.Cut(tail, "/")
		}
		switch {
		case base == "refs/heads/"+branch && short != "":
			counts = result{"ahead": 0, "behind": 0}
		case base != upstream:
			counts = gitCounts(dir, base)
		}
		data["baseRef"], data["baseRefExact"], data["comparisonBaseRef"], data["aheadBehind"] = name, base, base, counts
		data["baseRefBranch"] = result{"branch": name, "remote": nullable(remote), "isCurrent": branch == name || upstream == base}
	}
}

func (p *peer) reserveCheckoutRead(r checkoutRequest) bool {
	if p.checkoutReads >= 6 {
		if r.RequestID != "" {
			p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "busy", "error": "Checkout refresh in progress"})
		}
		return false
	}
	p.checkoutReads++
	return true
}

// A local Git read can span several seconds on Windows. Keep draining the
// desktop pipe for terminal input and heartbeats while Git is running.
func (a *access) scheduleLocalCheckoutRead(p *peer, r checkoutRequest, err error) {
	if !p.reserveCheckoutRead(r) {
		return
	}
	go func() {
		data := a.readCheckout(r, err)
		a.mu.Lock()
		defer a.mu.Unlock()
		p.checkoutReads--
		if a.peers[p] && a.caller(p).can("workspace.read") {
			data["cwd"], data["requestId"] = r.Cwd, r.RequestID
			p.emit(strings.TrimSuffix(r.Type, "request")+"response", data)
		}
	}()
}

// Slow forge reads run off the session reader. Only the owning socket may
// receive a reply. A released diff observation can never trigger an archive.
func (a *access) scheduleCheckoutRead(p *peer, r checkoutRequest, err error) {
	if !p.reserveCheckoutRead(r) {
		return
	}
	watch := p.reviews[r.SubscriptionID]
	go func() {
		var pr, local result
		if r.forgeRead() {
			if p.account != "owner" {
				err = denied
			}
			pr = a.forgeRequest(p, r, err)
		} else {
			if r.Type != "local" && p.account == "owner" {
				pr = a.forgeRequest(p, checkoutRequest{Cwd: r.Cwd, Type: "checkout_pr_status_request"}, err)
			}
			local = a.readCheckout(checkoutRequest{Type: "checkout_status_request", Cwd: r.Cwd}, err)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		p.checkoutReads--
		if !a.peers[p] || !a.caller(p).can("workspace.read") || r.SubscriptionID != "" && (watch == nil || p.reviews[r.SubscriptionID] != watch) {
			return
		}
		sha := str(pr["archiveHead"])
		delete(pr, "archiveHead")
		if pr != nil {
			pr["cwd"], pr["requestId"] = r.Cwd, r.RequestID
		}
		if r.forgeRead() {
			p.emit(strings.TrimSuffix(r.Type, "request")+"response", pr)
		} else {
			if r.Type == "checkout.refresh.request" {
				problem := local["error"]
				if problem == nil {
					problem = pr["error"]
				}
				p.emit("checkout.refresh.response", result{"cwd": r.Cwd, "requestId": r.RequestID, "success": problem == nil, "error": problem})
			}
			if p.wants("checkout_status_update") {
				local["cwd"], local["requestId"] = r.Cwd, "subscription:"+r.Cwd
				if pr != nil {
					pr["requestId"] = local["requestId"]
					local["prStatus"] = pr
				}
				p.emitEvent("checkout_status_update", "checkout_status_update", local)
			}
		}
		if sha != "" {
			a.archiveMerged(p, r.Cwd, sha, object(pr["status"]))
		}
	}()
}
