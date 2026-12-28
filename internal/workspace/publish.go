package workspace

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

type pushTarget struct {
	remote, branch string
	setUpstream    bool
}

func Push(ctx context.Context, cwd string) error {
	return WithCheckoutMutation(ctx, cwd, func() error {
		head, err := publicationHead(ctx, cwd)
		if err != nil {
			return err
		}
		target, err := resolvePushTarget(ctx, cwd, head)
		if err != nil {
			return err
		}
		return pushBranch(ctx, cwd, head, target)
	})
}

func publicationHead(ctx context.Context, cwd string) (string, error) {
	ref, err := runGit(ctx, cwd, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || !strings.HasPrefix(ref, "refs/heads/") {
		return "", errors.New("publishing requires a checked-out branch")
	}
	return strings.TrimPrefix(ref, "refs/heads/"), nil
}

func resolvePushTarget(ctx context.Context, cwd, head string) (pushTarget, error) {
	config := func(key string) string { return gitConfigValue(ctx, cwd, key) }
	prefix := "branch." + head + "."
	upstreamRemote, mergeRef := config(prefix+"remote"), config(prefix+"merge")
	upstream, remoteBranch := strings.CutPrefix(mergeRef, "refs/heads/")
	explicitRemote := config(prefix + "pushRemote")
	hasOrigin := OriginRemoteURL(ctx, cwd) != ""
	configuredRemote := func(remote string) bool { return remote != "" && config("remote."+remote+".url") != "" }

	// A configured HEAD mapping overrides branch tracking.
	if hasOrigin && configuredRemote(explicitRemote) {
		spec, _ := runGit(ctx, cwd, "config", "--get-all", "remote."+explicitRemote+".push")
		if spec != "" {
			destination := headPushRefspecTarget(spec)
			if strings.Contains(spec, "\n") || destination == "" {
				return pushTarget{}, errors.New("Git push refspec does not name one HEAD destination; push from a terminal")
			}
			return pushTarget{explicitRemote, destination, upstreamRemote == "" && mergeRef == ""}, nil
		}
	}

	if remoteBranch && configuredRemote(upstreamRemote) {
		if !hasOrigin {
			out, err := runGit(ctx, cwd, "for-each-ref", "--format=%(push:remotename)%00%(push)%00%(upstream)", "refs/heads/"+head)
			fields := strings.Split(out, "\x00")
			if err != nil || upstream != head || config("push.default") == "matching" ||
				len(fields) != 3 || fields[0] != upstreamRemote || fields[1] == "" || fields[1] != fields[2] {
				return pushTarget{}, errors.New("Git push settings do not confirm the upstream destination; push from a terminal")
			}
		} else if explicitRemote != "" && explicitRemote != upstreamRemote {
			return pushTarget{}, errors.New("configured push remote differs from upstream; push from a terminal")
		}
		return pushTarget{upstreamRemote, upstream, true}, nil
	}
	if !hasOrigin {
		return pushTarget{}, errors.New("Remote 'origin' is not configured and there is no usable upstream")
	}
	selected := explicitRemote
	if selected == "" {
		selected = config("remote.pushDefault")
	}
	if selected == "" && upstreamRemote != "." {
		selected = upstreamRemote
	}
	if selected != "" && selected != "origin" {
		return pushTarget{}, fmt.Errorf("Git is set to push to %q; push from a terminal", selected)
	}
	return pushTarget{"origin", head, true}, nil
}

func pushBranch(ctx context.Context, cwd, head string, target pushTarget) error {
	destination := "refs/heads/" + target.branch
	if _, err := runGit(ctx, cwd, "check-ref-format", destination); err != nil {
		return fmt.Errorf("invalid push branch %q", target.branch)
	}
	// A named remote can have several push URLs. Refuse fan-out, which could
	// publish to more repositories than the action describes.
	urls, err := runGit(ctx, cwd, "remote", "get-url", "--push", "--all", "--", target.remote)
	if err != nil {
		return err
	}
	if urls == "" || strings.Contains(urls, "\n") {
		return errors.New("push requires exactly one destination URL")
	}
	args := []string{"push", "--no-follow-tags", "--recurse-submodules=no"}
	if target.setUpstream {
		args = append(args, "--set-upstream")
	}
	args = append(args, "--", target.remote, "refs/heads/"+head+":"+destination)
	_, err = runGit(ctx, cwd, args...)
	return err
}

// originPRBase uses the recorded worktree base where one exists and accepts an
// explicit branch selection for an ordinary checkout.
func originPRBase(ctx context.Context, cwd, requested string) (string, error) {
	branchName := func(ref string) (string, error) {
		remote, remoteRef := strings.CutPrefix(ref, "refs/remotes/")
		if remoteRef && !strings.HasPrefix(remote, "origin/") {
			return "", errors.New("PR base belongs to a remote other than origin")
		}
		if !remoteRef && !strings.HasPrefix(ref, "refs/") && strings.HasPrefix(ref, "origin/") {
			if _, err := runGit(ctx, cwd, "show-ref", "--verify", "--quiet", "refs/heads/"+ref); err == nil {
				return "", errors.New("ambiguous PR base; use its full branch ref")
			}
		}
		branch := BranchNameFromRef(ref)
		if strings.HasPrefix(branch, "refs/") ||
			branch == "HEAD" || branch == "" {
			return "", errors.New("PR base must be a branch")
		}
		if _, err := runGit(ctx, cwd, "check-ref-format", "refs/heads/"+branch); err != nil {
			return "", errors.New("PR base must be a branch")
		}
		return branch, nil
	}
	var stored string
	gitDir, _, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return "", err
	}
	meta, err := readWorktreeMetadata(gitDir)
	if err != nil {
		return "", fmt.Errorf("read worktree base: %w", err)
	}
	if meta != nil {
		stored = recordedWorktreeBase(ctx, cwd, meta)
	}
	if stored == "" && requested == "" {
		return "", nil
	}
	selected := requested
	if stored != "" {
		selected = stored
	}
	base, err := branchName(selected)
	if err != nil {
		return "", err
	}
	if stored != "" && requested != "" && requested != stored {
		candidate, err := branchName(requested)
		if err != nil || candidate != base {
			return "", fmt.Errorf("worktree base is %s; refresh the checkout before creating a PR", stored)
		}
	}
	return base, nil
}

func preparePRPublication(ctx context.Context, cwd, requested string) (repo, head, base string, err error) {
	origin := OriginRemoteURL(ctx, cwd)
	location, ok := parseRemoteLocation(origin)
	slug := remoteRepositoryIdentity(origin)
	if !ok || slug == "" {
		return "", "", "", errors.New("PR creation requires a hosted origin repository")
	}
	host := resolvedRemoteHost(ctx, location)
	if !validHostPattern.MatchString(host) {
		return "", "", "", errors.New("invalid origin host")
	}
	head, err = publicationHead(ctx, cwd)
	if err != nil {
		return "", "", "", err
	}
	base, err = originPRBase(ctx, cwd, requested)
	if err != nil {
		return "", "", "", err
	}
	if base == head {
		return "", "", "", errors.New("PR head and base must be different branches")
	}

	target, err := resolvePushTarget(ctx, cwd, head)
	if err != nil {
		return "", "", "", err
	}
	if target.remote != "origin" || target.branch != head {
		return "", "", "", errors.New("the configured push target differs from this origin PR's head; create the PR from a terminal")
	}
	// A distinct push URL is allowed when it still denotes the same repository
	// (for example HTTPS for reads and SSH for writes).
	fetchURL, err := runGit(ctx, cwd, "remote", "get-url", "origin")
	if err != nil {
		return "", "", "", err
	}
	pushURL, err := runGit(ctx, cwd, "remote", "get-url", "--push", "origin")
	if err != nil {
		return "", "", "", err
	}
	for _, endpoint := range []string{fetchURL, pushURL} {
		if fetchURL == pushURL && (filepath.IsAbs(endpoint) || strings.HasPrefix(endpoint, "file://")) {
			continue
		}
		actual, parsed := parseRemoteLocation(endpoint)
		if !parsed || !strings.EqualFold(resolvedRemoteHost(ctx, actual), host) || !strings.EqualFold(actual.path, location.path) {
			return "", "", "", errors.New("origin's push and fetch URLs must identify the PR repository")
		}
	}
	if err := pushBranch(ctx, cwd, head, target); err != nil {
		return "", "", "", err
	}
	return host + "/" + slug, head, base, nil
}
