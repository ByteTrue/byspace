package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type gitLabProject struct {
	ID     int
	Parent struct{ ID int } `json:"forked_from_project"`
	Path   string           `json:"path_with_namespace"`
	URL    string           `json:"web_url"`
	Squash string           `json:"squash_option"`
}

type gitLabCheckout struct {
	host, path, branch, sha, base string
	sourcePath, remote, head      string
	number                        int
}

var gitLabPathPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(/[A-Za-z0-9_][A-Za-z0-9_.-]*)+$`)

func gitLabLocation(ctx context.Context, remote string) (string, string, error) {
	loc, ok := parseRemoteLocation(remote)
	validPath := gitLabPathPattern.MatchString(loc.path) && !strings.ContainsAny(remote, "\r\n")
	if !ok || !validPath {
		return "", "", errors.New("invalid GitLab project")
	}
	host := resolvedRemoteHost(ctx, loc)
	if !validHostPattern.MatchString(host) {
		return "", "", errors.New("invalid GitLab host")
	}
	if loc.transport != "scp" {
		u, err := url.Parse(remote)
		if err != nil {
			return "", "", errors.New("invalid GitLab remote URL")
		}
		hasSuffix := u.RawQuery != "" || u.Fragment != ""
		if hasSuffix {
			return "", "", errors.New("invalid GitLab remote URL")
		}
		if loc.transport != "ssh" && u.Port() != "" {
			return "", "", errors.New("unsupported GitLab remote URL")
		}
	}
	return host, loc.path, nil
}

// The configured URL names the project. Git can select a different first
// URL or rewrite it entirely, including when pushing to a separate fork.
func (c gitLabCheckout) checkEndpoint(ctx context.Context, cwd, expected string, flags ...string) error {
	endpoint, err := runGit(ctx, cwd, append([]string{"remote", "get-url"}, flags...)...)
	if err != nil {
		return err
	}
	host, path, err := gitLabLocation(ctx, endpoint)
	sameProject := host == c.host && path == expected
	if err != nil || !sameProject {
		return errors.New("configured and effective GitLab URLs must identify the same project")
	}
	return nil
}

func readGitLabCheckout(ctx context.Context, cwd, requested string) (c gitLabCheckout, err error) {
	if c.host, c.path, err = gitLabLocation(ctx, OriginRemoteURL(ctx, cwd)); err != nil {
		return c, err
	}
	if err := c.checkEndpoint(ctx, cwd, c.path, "--all", "--", "origin"); err != nil {
		return c, err
	}
	if c.branch, err = publicationHead(ctx, cwd); err != nil {
		return c, err
	}
	if c.sha, err = runGit(ctx, cwd, "rev-parse", "--verify", "HEAD"); err != nil {
		return c, err
	}
	if c.base, err = originPRBase(ctx, cwd, requested); err != nil {
		return c, err
	}
	dir, _, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return c, err
	}
	meta, err := readWorktreeMetadata(dir)
	if err != nil {
		return c, err
	}
	c.head = c.branch
	if meta != nil {
		if meta.UntrustedSource != nil {
			return c, errors.New("cannot verify GitLab source project for this checkout")
		}
		if hint := meta.ChangeRequestLookupTarget; hint != nil {
			wrongBranch := !changeRequestHintMatchesBranch(*hint, c.branch)
			invalidHint := hint.ChangeRequestNumber <= 0 || hint.HeadRef == "" || hint.HeadRepositoryOwner != ""
			if wrongBranch || invalidHint {
				return c, errors.New("GitLab checkout identity unavailable")
			}
			c.number, c.head = hint.ChangeRequestNumber, hint.HeadRef
		}
	}
	target, err := resolvePushTarget(ctx, cwd, c.branch)
	if err != nil {
		return c, err
	}
	if target.branch != c.branch && target.branch != c.head {
		return c, errors.New("GitLab push branch differs from checkout")
	}
	c.remote = target.remote
	host, path, err := gitLabLocation(ctx, gitConfigValue(ctx, cwd, "remote."+c.remote+".url"))
	if err != nil || host != c.host {
		return c, errors.New("GitLab source project is missing or on another host")
	}
	if c.remote != "origin" {
		if err := c.checkEndpoint(ctx, cwd, path, "--all", "--", c.remote); err != nil {
			return c, err
		}
	}
	c.sourcePath = path
	return c, nil
}

func (c gitLabCheckout) unchanged(ctx context.Context, cwd, requested string) bool {
	current, err := readGitLabCheckout(ctx, cwd, requested)
	return err == nil && current == c
}

// Remote-derived hosts must use their own glab login. An ambient access
// token has no host binding and must not be forwarded to a self-host.
func (c gitLabCheckout) glab(ctx context.Context, cwd string, args ...string) (string, error) {
	env := append(os.Environ(), "GITLAB_HOST="+c.host, "GIT_TERMINAL_PROMPT=0", "GLAB_CHECK_UPDATE=0", "GLAB_ENABLE_CI_AUTOLOGIN=false")
	if forgeCloudHosts[c.host] != "gitlab" {
		env = append(env, "GITLAB_TOKEN=", "GITLAB_ACCESS_TOKEN=", "OAUTH_TOKEN=", "CI_JOB_TOKEN=")
	}
	out, _, err := runForgeCommand(ctx, forgeCommandTimeout, "glab", cwd, env, args...)
	return out, err
}

func (c gitLabCheckout) api(ctx context.Context, cwd string, dest any, args ...string) error {
	out, err := c.glab(ctx, cwd, append([]string{"api", "--hostname", c.host}, args...)...)
	if err != nil {
		return errors.New("GitLab request failed; check glab installation, authentication and project access")
	}
	if json.Unmarshal([]byte(out), dest) != nil {
		return errors.New("invalid GitLab response")
	}
	return nil
}

type gitLabProjects struct {
	gitLabProject
	sourceID int
}

func (c gitLabCheckout) projects(ctx context.Context, cwd string) (gitLabProjects, error) {
	var pair gitLabProjects
	if _, err := c.glab(ctx, cwd, "auth", "status", "--hostname", c.host); err != nil {
		return pair, errors.New("check glab installation and authentication for " + c.host)
	}
	p, err := c.project(ctx, cwd, c.path)
	if err != nil {
		return pair, err
	}
	pair.gitLabProject, pair.sourceID = p, p.ID
	if c.sourcePath != c.path {
		fork, err := c.project(ctx, cwd, c.sourcePath)
		if err != nil {
			return pair, err
		}
		if fork.ID == p.ID || fork.Parent.ID != p.ID {
			return pair, errors.New("GitLab source is not a verified fork of origin")
		}
		pair.sourceID = fork.ID
	}
	return pair, nil
}

func (c gitLabCheckout) recheckProjects(ctx context.Context, cwd string, p gitLabProjects) error {
	latest, err := c.projects(ctx, cwd)
	if err != nil {
		return err
	}
	if latest != p {
		return errors.New("GitLab project or merge policy changed")
	}
	return nil
}

func (c gitLabCheckout) project(ctx context.Context, cwd, path string) (gitLabProject, error) {
	var p gitLabProject
	if err := c.api(ctx, cwd, &p, "projects/"+url.PathEscape(path)); err != nil {
		return p, err
	}
	correctPath := p.Path == path && p.URL == "https://"+c.host+"/"+path
	if p.ID <= 0 || !correctPath {
		return p, errors.New("GitLab project identity unavailable or changed")
	}
	return p, nil
}

func (p gitLabProject) matches(m gitLabMergeRequest) bool {
	return m.IID > 0 && m.TargetID == p.ID && m.WebURL == p.URL+"/-/merge_requests/"+strconv.Itoa(m.IID)
}

func createGitLabMR(ctx context.Context, cwd string, opts CreatePROptions) (string, error) {
	requested, title := opts.BaseRef, opts.Title
	ctx, cancel := context.WithTimeout(ctx, forgeCommandTimeout)
	defer cancel()
	c, err := readGitLabCheckout(ctx, cwd, requested)
	if err != nil {
		return "", err
	}
	sameBranch := c.base == c.branch && c.sourcePath == c.path
	if c.base == "" || sameBranch {
		return "", errors.New("choose a distinct GitLab target branch")
	}
	target, err := resolvePushTarget(ctx, cwd, c.branch)
	if err != nil {
		return "", err
	}
	if c.number != 0 {
		return "", errors.New("this checkout already references a GitLab MR")
	}
	if target.remote != c.remote || target.branch != c.branch {
		return "", errors.New("GitLab push target differs from origin head")
	}
	p, err := c.projects(ctx, cwd)
	if err != nil {
		return "", err
	}
	if err := c.checkEndpoint(ctx, cwd, c.sourcePath, "--push", "--all", "--", c.remote); err != nil {
		return "", err
	}
	if !c.unchanged(ctx, cwd, requested) {
		return "", errors.New("checkout changed before GitLab push")
	}
	if err := pushBranch(ctx, cwd, c.branch, target); err != nil {
		return "", err
	}
	prefix := fmt.Sprintf("projects/%d/", p.sourceID)
	var branch struct {
		Name   string
		Commit struct{ ID string }
	}
	if err := c.api(ctx, cwd, &branch, prefix+"repository/branches/"+url.PathEscape(c.branch)); err != nil {
		return "", err
	}
	if err := c.recheckProjects(ctx, cwd, p); err != nil {
		return "", err
	}
	if branch.Name != c.branch || branch.Commit.ID != c.sha {
		return "", errors.New("GitLab branch differs from published commit")
	}
	if !c.unchanged(ctx, cwd, requested) {
		return "", errors.New("checkout changed before GitLab creation")
	}
	if opts.Draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
		title = "Draft: " + title
	}
	var mr gitLabMergeRequest
	// Use the source project endpoint with an explicit target, including for
	// same-project requests. A fork must never redirect creation by default.
	err = c.api(ctx, cwd, &mr, prefix+"merge_requests", "--method", "POST",
		"-f", "source_branch="+c.branch, "-f", "target_branch="+c.base,
		"-F", "target_project_id="+strconv.Itoa(p.ID),
		"-f", "title="+title, "-f", "description="+opts.Body)
	if err != nil {
		return "", err
	}
	lostDraft := opts.Draft && !gitLabDraft(mr)
	if !c.matches(p, mr) || lostDraft {
		return "", errors.New("GitLab did not confirm the requested MR; check the project before retrying")
	}
	return mr.WebURL, nil
}

func (p gitLabProject) checkMethod(method string) error {
	switch p.Squash {
	case "default_on", "default_off":
		return nil
	case "never":
		if method != "squash" {
			return nil
		}
	case "always":
		if method == "squash" {
			return nil
		}
	}
	return errors.New("GitLab merge method unsupported or project policy unavailable")
}

func (c gitLabCheckout) matches(p gitLabProjects, m gitLabMergeRequest) bool {
	source := m.SourceID == p.sourceID && m.SourceBranch == c.head && m.SHA == c.sha
	base := m.TargetBranch != "" && (c.base == "" || m.TargetBranch == c.base)
	number := c.number == 0 || c.number == m.IID
	return source && base && number && p.matches(m) && m.State == "opened"
}

func (m gitLabMergeRequest) sameIIDAndBase(other gitLabMergeRequest) bool {
	return m.IID == other.IID && m.TargetBranch == other.TargetBranch
}

func (m gitLabMergeRequest) ready(action prAction) bool {
	if action == cancelMerge {
		return boolOrFalse(m.MergeWhenPipelineSucceeds)
	}
	published := m.Draft != nil && !*m.Draft && !boolOrFalse(m.WorkInProgress)
	unscheduled := m.MergeWhenPipelineSucceeds != nil && !*m.MergeWhenPipelineSucceeds
	clear := m.HasConflicts != nil && !*m.HasConflicts
	eligible := published && unscheduled && clear
	if action == scheduleMerge {
		return eligible && m.activeHeadPipelineID() > 0
	}
	return eligible && gitLabMergeable(m) == "MERGEABLE"
}

func (c gitLabCheckout) readMR(ctx context.Context, cwd string, p gitLabProjects, action prAction) (gitLabMergeRequest, error) {
	var mr gitLabMergeRequest
	prefix := fmt.Sprintf("projects/%d/merge_requests", p.ID)
	var candidates []gitLabMergeRequest
	if err := c.api(ctx, cwd, &candidates, prefix+"?state=opened&source_branch="+url.QueryEscape(c.head)+"&per_page=2"); err != nil {
		return mr, err
	}
	if len(candidates) != 1 || !c.matches(p, candidates[0]) {
		return mr, errors.New("missing or ambiguous GitLab MR identity")
	}
	candidate := candidates[0]
	if err := c.api(ctx, cwd, &mr, prefix+"/"+strconv.Itoa(candidate.IID)); err != nil {
		return mr, err
	}
	if !mr.sameIIDAndBase(candidate) || !c.matches(p, mr) {
		return mr, errors.New("GitLab MR identity changed")
	}
	if !mr.ready(action) {
		return mr, errors.New("GitLab MR not ready for the requested action")
	}
	return mr, nil
}

func mutateGitLabMR(ctx context.Context, cwd string, action prAction, method string) error {
	if action == cancelMerge && method != "" {
		return errors.New("mergeMethod is not allowed when disabling auto-merge")
	}
	if action == scheduleMerge && method == "rebase" {
		return errors.New("GitLab cannot schedule a rebase at the reviewed SHA; rebase first and refresh the MR")
	}
	c, err := readGitLabCheckout(ctx, cwd, "")
	if err != nil {
		return err
	}
	p, err := c.projects(ctx, cwd)
	if err != nil {
		return err
	}
	if action != cancelMerge {
		if err := p.checkMethod(method); err != nil {
			return err
		}
	}
	mr, err := c.readMR(ctx, cwd, p, action)
	if err != nil {
		return err
	}
	if err := c.recheckProjects(ctx, cwd, p); err != nil {
		return err
	}
	fresh, err := c.readMR(ctx, cwd, p, action)
	if err != nil {
		return err
	}
	if !mr.sameIIDAndBase(fresh) {
		return errors.New("GitLab MR identity changed")
	}
	if !c.unchanged(ctx, cwd, "") {
		return errors.New("checkout changed before GitLab merge")
	}
	if action == scheduleMerge {
		if mr.activeHeadPipelineID() != fresh.activeHeadPipelineID() {
			return errors.New("GitLab pipeline changed before scheduling")
		}
	}
	if action != mergeNow {
		return c.setAutoMerge(ctx, cwd, p, fresh, action, method)
	}
	// glab schedules by default during a running pipeline. Pin the reviewed head
	// at the write as well as checking the checkout and readiness above.
	args := []string{"mr", "merge", strconv.Itoa(mr.IID), "--repo", p.URL, "--sha", c.sha, "--auto-merge=false", "--yes"}
	switch method {
	case "squash":
		args = append(args, "--squash")
	case "rebase":
		args = append(args, "--rebase")
	}
	if _, err := c.glab(ctx, cwd, args...); err != nil {
		return errors.New("GitLab direct merge failed; refresh the MR and check glab permissions")
	}
	return nil
}
