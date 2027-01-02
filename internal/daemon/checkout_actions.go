package daemon

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Ask Git for the two effective identity fields only. Keep the actual
// write isolated from global hooks, external programs and credentials.
func checkoutIdentity(dir string, owner bool) ([]string, bool) {
	var options []string
	for _, key := range []string{"user.name", "user.email"} {
		if gitValue(dir, "config", "--local", key) != "" {
			continue
		}
		if !owner {
			return nil, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, "git", "config", "--includes", "--get", key)
		configureGitProcess(cmd)
		cmd.Dir = dir
		cmd.Env = append(baseToolEnv("GIT_CONFIG_GLOBAL"), "GIT_TERMINAL_PROMPT=0")
		raw, err := cmd.Output()
		cancel()
		value := strings.TrimSpace(string(raw))
		if err != nil || value == "" || strings.ContainsAny(value, "\r\n\x00") {
			return nil, false
		}
		options = append(options, "-c", key+"="+value)
	}
	return options, true
}

func checkoutAction(r checkoutRequest, unavailable error) result {
	out := result{"success": false, "error": nil, "branch": r.Branch, "currentBranch": nil, "entries": []result{}}
	fail := func(code, msg string) result { out["error"] = checkoutError(code, msg); return out }
	if unavailable != nil {
		return fail("NOT_ALLOWED", "Workspace unavailable")
	}
	dir, e := repository(r.Cwd)
	if e != nil {
		return fail("NOT_GIT_REPO", "Git checkout required")
	}
	if dir != r.Cwd {
		return fail("NOT_ALLOWED", "Open the repository root before changing branches or committing")
	}
	// Never run repository-defined programs.
	if gitValue(dir, "config", "--local", "--name-only", "--get-regexp", "^(merge\\..*\\.driver|branch\\..*\\.mergeoptions|gpg\\.|core\\.editor|sequence\\.editor|diff\\..*\\.command|core\\.attributesfile|core\\.sshcommand|core\\.gitproxy)") != "" {
		return fail("NOT_ALLOWED", "Unsafe repository settings")
	}
	options := []string{"-c", "commit.gpgSign=false", "-c", "merge.gpgSign=false", "-c", "merge.autoStash=false", "-c", "user.useConfigOnly=true", "-c", "rerere.enabled=false"}
	switch r.Type {
	case "checkout_commit_request", "checkout_merge_request", "checkout_merge_from_base_request", "stash_save_request":
		identity, ok := checkoutIdentity(dir, r.owner)
		if !ok && r.Type == "checkout_commit_request" {
			return fail("UNKNOWN", "Set Git user.name and user.email before committing")
		}
		options = append(options, identity...)
	}
	git := func(args ...string) (string, error) {
		return localGit(dir, "", append(options, args...)...)
	}
	branch := gitValue(dir, "branch", "--show-current")
	valid := func(s string) bool {
		return s != "" && s != "HEAD" && !strings.HasPrefix(s, "-") && gitValue(dir, "check-ref-format", "--branch", s) == s
	}
	var output string
	switch r.Type {
	case "checkout_commit_request":
		if strings.TrimSpace(r.Message) == "" {
			// The standalone Commit button supplies no message. Use the offline fallback.
			r.Message = "Update files"
		}
		if r.AddAll == nil || *r.AddAll {
			files, err := git("ls-files", "--modified", "--deleted", "--others", "--exclude-standard", "-z")
			if err != nil {
				return fail("UNKNOWN", "Cannot list changes")
			}
			for name := range strings.SplitSeq(files, "\x00") {
				if privateFile.MatchString(name) {
					return fail("NOT_ALLOWED", "Review and stage sensitive paths manually")
				}
			}
			if _, e = git("add", "-A", "--", "."); e != nil {
				return fail("UNKNOWN", "Cannot stage changes")
			}
		}
		output, e = git("commit", "--no-gpg-sign", "-m", r.Message)
	case "checkout_switch_branch_request", "checkout.rename_branch.request":
		if !valid(r.Branch) {
			return fail("NOT_ALLOWED", "Invalid branch")
		}
		if r.Type == "checkout.rename_branch.request" {
			_, e = git("branch", "-m", r.Branch)
		} else if _, err := git("show-ref", "--verify", "--quiet", "refs/heads/"+r.Branch); err == nil {
			out["source"] = "local"
			_, e = git("switch", "--no-guess", "--", r.Branch)
		} else {
			out["source"] = "remote"
			_, e = git("switch", "--track", "-c", r.Branch, "refs/remotes/origin/"+r.Branch)
		}
		out["currentBranch"] = nullable(gitValue(dir, "branch", "--show-current"))
	case "checkout_merge_request", "checkout_merge_from_base_request":
		base := strings.TrimPrefix(strings.TrimPrefix(r.BaseRef, "refs/heads/"), "origin/")
		if !valid(base) || branch == "" || base == branch {
			return fail("NOT_ALLOWED", "Select a distinct base branch")
		}
		ref := "refs/heads/" + base
		if strings.HasPrefix(r.BaseRef, "refs/remotes/") || strings.HasPrefix(r.BaseRef, "origin/") {
			ref = "refs/remotes/" + strings.TrimPrefix(r.BaseRef, "refs/remotes/")
		}
		if r.Type == "checkout_merge_request" {
			ref = "refs/heads/" + branch
			trees, _ := registeredTrees(dir)
			if len(trees) == 0 || trees[0].branch != base || trees[0].path == dir {
				return fail("NOT_ALLOWED", "Open the base branch in the primary checkout")
			}
			dir = trees[0].path
			if actual, err := repository(dir); err != nil || actual != dir {
				return fail("NOT_ALLOWED", "Base checkout unavailable")
			}
		}
		if status, err := git("status", "--porcelain", "--ignore-submodules=all"); err != nil || status != "" {
			return fail("NOT_ALLOWED", "Working directory has uncommitted changes")
		}
		if r.Strategy == "squash" {
			_, e = git("merge", "--squash", "--no-edit", ref)
			if e == nil {
				_, e = git("commit", "-m", "Merge "+branch)
			}
		} else {
			_, e = git("merge", "--no-edit", "--no-gpg-sign", ref)
		}
	case "stash_save_request":
		_, e = git("stash", "push", "--include-untracked", "-m", "BySpace: "+branch)
	case "stash_list_request":
		rows := []result{}
		output, e = git("stash", "list", "--format=%gs")
		for i, line := range strings.Split(output, "\n") {
			_, s, _ := strings.Cut(line, ": ")
			own := strings.HasPrefix(s, "BySpace: ")
			if line != "" && (own || r.PaseoOnly != nil && !*r.PaseoOnly) {
				rows = append(rows, result{"index": i, "message": line, "isPaseo": own, "branch": nullable(strings.TrimPrefix(s, "BySpace: "))})
			}
		}
		out["entries"] = rows
		output = ""
	case "stash_pop_request":
		if r.StashIndex == nil || *r.StashIndex < 0 {
			return fail("NOT_ALLOWED", "Missing stash index")
		}
		_, e = git("stash", "pop", "stash@{"+strconv.Itoa(*r.StashIndex)+"}")
	case "checkout.discard_changes.request":
		if len(r.Paths) == 0 {
			return fail("NOT_ALLOWED", "Select files to discard")
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return fail("NOT_ALLOWED", "Checkout unavailable")
		}
		defer root.Close()
		tracked := []string{}
		untracked := []string{}
		for _, name := range r.Paths {
			if name == "." || !fs.ValidPath(name) || privateFile.MatchString(name) || strings.ContainsAny(name, "\\:\x00") {
				return fail("NOT_ALLOWED", "Invalid path")
			}
			st, err := safeEntry(root, name)
			if err == nil && !st.Mode().IsRegular() || err != nil && !errors.Is(err, os.ErrNotExist) {
				return fail("NOT_ALLOWED", "Invalid file")
			}
			if _, err = git("cat-file", "-e", "HEAD:"+name); err == nil {
				if gitValue(dir, "cat-file", "-t", "HEAD:"+name) != "blob" {
					return fail("NOT_ALLOWED", "Select files only")
				}
				tracked = append(tracked, ":(literal)"+name)
			} else if mode := gitValue(dir, "ls-files", "--stage", "-z", "--", ":(literal)"+name); (strings.HasPrefix(mode, "100644 ") || strings.HasPrefix(mode, "100755 ")) && strings.Count(mode, "\x00") == 1 && strings.HasSuffix(mode, " 0\t"+name+"\x00") {
				// Only a normal stage-zero file with the exact confirmed path.
				// Restoring both index and worktree removes an addition absent in HEAD.
				tracked = append(tracked, ":(literal)"+name)
			} else if gitValue(dir, "ls-files", "--others", "--exclude-standard", "-z", "--", ":(literal)"+name) == name+"\x00" {
				untracked = append(untracked, name)
			} else {
				return fail("NOT_ALLOWED", "Unknown file")
			}
		}
		if len(tracked) > 0 {
			_, e = git(append([]string{"restore", "--source=HEAD", "--staged", "--worktree", "--"}, tracked...)...)
		}
		for _, name := range untracked {
			if e == nil {
				e = root.Remove(name)
			}
		}
	default:
		return fail("NOT_ALLOWED", "Unsupported checkout action")
	}
	if e != nil {
		if gitValue(dir, "ls-files", "-u") != "" {
			return fail("MERGE_CONFLICT", "Resolve conflicts in the checkout before continuing")
		}
		return fail("UNKNOWN", "Git operation failed. Check branch, index and working tree.")
	}
	out["success"] = true
	if output != "" {
		out["output"] = output
	}
	return out
}
