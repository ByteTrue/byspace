package workspace

import (
	"context"
	"errors"
	"fmt"
	"net/url"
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
	upstreamRemote := config(prefix + "remote")
	mergeRef, _ := runGit(ctx, cwd, "config", "--get-all", prefix+"merge")
	if strings.Contains(mergeRef, "\n") {
		return pushTarget{}, errors.New("multiple configured upstream branches; push from a terminal")
	}
	upstream, remoteBranch := strings.CutPrefix(mergeRef, "refs/heads/")
	explicitRemote := config(prefix + "pushRemote")
	configuredPushRemote := explicitRemote
	if configuredPushRemote == "" {
		configuredPushRemote = config("remote.pushDefault")
	}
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
			if err := protectPushBase(ctx, cwd, head, destination); err != nil {
				return pushTarget{}, err
			}
			return pushTarget{explicitRemote, destination, upstreamRemote == "" && mergeRef == ""}, nil
		}
	}

	if remoteBranch && configuredRemote(upstreamRemote) {
		if config("remote."+upstreamRemote+".push") != "" {
			return pushTarget{}, errors.New("configured push refspec and upstream are ambiguous; push from a terminal")
		}
		if !hasOrigin && upstream != head {
			return pushTarget{}, errors.New("Git push settings do not confirm the upstream destination; push from a terminal")
		}
		if configuredPushRemote != "" && configuredPushRemote != upstreamRemote {
			return pushTarget{}, errors.New("configured push remote differs from upstream; push from a terminal")
		}
		if err := protectPushBase(ctx, cwd, head, upstream); err != nil {
			return pushTarget{}, err
		}
		if !hasOrigin || upstream != head {
			out, err := runGit(ctx, cwd, "for-each-ref", "--format=%(push:remotename)%00%(push)%00%(upstream)", "refs/heads/"+head)
			fields := strings.Split(out, "\x00")
			if err != nil || config("push.default") == "matching" ||
				len(fields) != 3 || fields[0] != upstreamRemote || fields[1] == "" || fields[1] != fields[2] {
				return pushTarget{}, errors.New("Git push settings do not confirm the upstream destination; push from a terminal")
			}
		}
		return pushTarget{upstreamRemote, upstream, true}, nil
	}
	if !hasOrigin {
		return pushTarget{}, errors.New("Remote 'origin' is not configured and there is no usable upstream")
	}
	selected := configuredPushRemote
	if selected == "" && upstreamRemote != "." {
		selected = upstreamRemote
	}
	if selected != "" && selected != "origin" {
		return pushTarget{}, fmt.Errorf("Git is set to push to %q; push from a terminal", selected)
	}
	if config("remote.origin.push") != "" {
		return pushTarget{}, errors.New("configured origin push refspec is ambiguous; push from a terminal")
	}
	return pushTarget{"origin", head, true}, nil
}

func protectPushBase(ctx context.Context, cwd, head, destination string) error {
	if head == destination {
		return nil
	}
	var recordedBase string
	if meta := worktreeMetadataHint(ctx, cwd); meta != nil {
		recordedBase = BranchNameFromRef(recordedWorktreeBase(ctx, cwd, meta))
	}
	if destination == recordedBase || destination == BranchNameFromRef(resolveRepositoryBaseRef(ctx, cwd)) {
		return errors.New("push would send this topic to a base branch; set a topic upstream before pushing")
	}
	return nil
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
	repo = host + "/" + slug
	defaultRepo, err := runGH(ctx, cwd, "repo", "set-default", "--view")
	if err != nil {
		return "", "", "", fmt.Errorf("read GitHub default repository: %w", err)
	}
	if defaultRepo != "" && !strings.EqualFold(defaultRepo, slug) && !strings.EqualFold(defaultRepo, repo) {
		return "", "", "", errors.New("GitHub's configured PR repository differs from origin; create the PR from a terminal")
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
	localMirror := fetchURL == pushURL && (filepath.IsAbs(fetchURL) || strings.HasPrefix(fetchURL, "file://"))
	for _, endpoint := range []string{fetchURL, pushURL} {
		if localMirror {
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
	if localMirror {
		// Git accepted the push at the mirror. The forge must resolve the same
		// head before it can create a PR against the hosted repository.
		expected, err := runGit(ctx, cwd, "rev-parse", "--verify", "refs/heads/"+head)
		if err != nil {
			return "", "", "", err
		}
		path := "repos/" + slug + "/git/ref/heads/" + url.PathEscape(head)
		actual, err := runGH(ctx, cwd, "api", "--hostname", host, path, "--jq", ".object.sha")
		if err != nil || actual != expected {
			return "", "", "", errors.New("the hosted repository does not have the published branch commit")
		}
	}
	return repo, head, base, nil
}

// committedPRDiff describes what is going to the forge, without including
// working tree edits or untracked files.
func committedPRDiff(ctx context.Context, cwd, requestedBase, headSHA string) (string, error) {
	base, err := originPRBase(ctx, cwd, requestedBase)
	if err != nil {
		return "", err
	}
	if base == "" {
		base = BranchNameFromRef(resolveRepositoryBaseRef(ctx, cwd))
	}
	for _, ref := range []string{"refs/remotes/origin/" + base, "refs/heads/" + base} {
		if _, err := runGit(ctx, cwd, "show-ref", "--verify", "--quiet", ref); err != nil {
			continue
		}
		diff, err := runGit(ctx, cwd, "diff", "--no-ext-diff", ref+"..."+headSHA, "--")
		if err == nil {
			return clampPromptDiff(diff, 20000), nil
		}
	}
	return "", nil
}
