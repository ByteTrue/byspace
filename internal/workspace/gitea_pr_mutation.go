package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var giteaRepoPath = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

type giteaProject struct {
	ID          int64
	FullName    string `json:"full_name"`
	URL         string `json:"html_url"`
	Fork        bool
	Parent      struct{ ID int64 }
	Permissions struct{ Push bool }
	Merge       bool `json:"allow_merge_commits"`
	Squash      bool `json:"allow_squash_merge"`
	Rebase      bool `json:"allow_rebase"`
}

type giteaCheckout struct {
	cwd, site, login, branch, sha, base, baseSHA string
	target                                       pushTarget
	origin, source                               giteaProject
	number                                       int
}

// Compare configured and effective endpoints, including pushurl and insteadOf.
// Never route a write through tea's default login or its choice of remote.
func giteaLocation(ctx context.Context, remote string) (string, string, error) {
	loc, ok := parseRemoteLocation(remote)
	if !ok || strings.ContainsAny(remote, "\r\n?#") || !giteaRepoPath.MatchString(loc.path) {
		return "", "", errors.New("invalid Gitea repository")
	}
	host := resolvedRemoteHost(ctx, loc)
	if !validHostPattern.MatchString(host) {
		return "", "", errors.New("invalid Gitea host")
	}
	if loc.transport == "https" || loc.transport == "http" {
		u, err := url.Parse(remote)
		if err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(host, u.Hostname()) {
			return "", "", errors.New("invalid Gitea HTTPS remote")
		}
		host = strings.ToLower(u.Host)
	}
	return "https://" + host, loc.path, nil
}

func (c giteaCheckout) api(ctx context.Context, path string, dest any) error {
	raw, err := runTea(ctx, c.cwd, "api", "--login", c.login, "repos/"+path)
	if err != nil || json.Unmarshal([]byte(raw), dest) != nil {
		return errors.New("Gitea lookup failed; check tea authentication and permissions")
	}
	return nil
}

func (c giteaCheckout) project(ctx context.Context, remote string, push bool) (p giteaProject, err error) {
	site, path, err := giteaLocation(ctx, gitConfigValue(ctx, c.cwd, "remote."+remote+".url"))
	if err != nil || site != c.site {
		return p, errors.New("Gitea source repository is missing or on another host")
	}
	flags := [][]string{{"--all", "--", remote}}
	if push {
		flags = append(flags, []string{"--push", "--all", "--", remote})
	}
	for _, args := range flags {
		raw, e := runGit(ctx, c.cwd, append([]string{"remote", "get-url"}, args...)...)
		s, r, err := giteaLocation(ctx, raw)
		if e != nil || err != nil || s != site || r != path {
			return p, errors.New("Gitea remote destination changed")
		}
	}
	if err = c.api(ctx, path, &p); err != nil {
		return p, err
	}
	if p.ID <= 0 || p.FullName != path || p.URL != site+"/"+path {
		return p, errors.New("Gitea repository identity changed")
	}
	return p, nil
}

func (c giteaCheckout) branchSHA(ctx context.Context, p giteaProject, ref string) (string, error) {
	var b struct {
		Name   string
		Commit struct{ ID string }
	}
	if err := c.api(ctx, p.FullName+"/branches/"+url.PathEscape(ref), &b); err != nil {
		return "", err
	}
	if b.Name != ref || b.Commit.ID == "" {
		return "", errors.New("unverified Gitea branch")
	}
	return b.Commit.ID, nil
}

func giteaLogin(ctx context.Context, cwd, site string) (string, error) {
	var selected string
	raw, err := runTea(ctx, cwd, "login", "list", "-o", "json")
	var logins []struct{ Name, URL string }
	if err != nil || json.Unmarshal([]byte(raw), &logins) != nil {
		return "", errors.New("check tea installation and authentication")
	}
	for _, login := range logins {
		if strings.TrimRight(login.URL, "/") == site {
			if selected != "" || login.Name == "" {
				return "", errors.New("ambiguous Gitea login")
			}
			selected = login.Name
		}
	}
	if selected == "" {
		return "", errors.New("Gitea authentication required for " + site)
	}
	return selected, nil
}

func readGiteaCheckout(ctx context.Context, cwd, requested string) (c giteaCheckout, err error) {
	c.cwd = cwd
	if c.site, _, err = giteaLocation(ctx, OriginRemoteURL(ctx, cwd)); err != nil {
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
	if c.target, err = resolvePushTarget(ctx, cwd, c.branch); err != nil {
		return c, err
	}
	if c.target.branch != c.branch {
		return c, errors.New("Gitea push branch differs from checkout")
	}
	if c.login, err = giteaLogin(ctx, cwd, c.site); err != nil {
		return c, err
	}
	if c.origin, err = c.project(ctx, "origin", c.target.remote == "origin"); err != nil {
		return c, err
	}
	c.source = c.origin
	if c.target.remote != "origin" {
		if c.source, err = c.project(ctx, c.target.remote, true); err != nil {
			return c, err
		}
		_, name, _ := strings.Cut(c.origin.FullName, "/")
		owner, forkName, _ := strings.Cut(c.source.FullName, "/")
		if !c.source.Fork || c.source.Parent.ID != c.origin.ID || c.source.ID == c.origin.ID || name != forkName || strings.HasPrefix(c.origin.FullName, owner+"/") {
			return c, errors.New("Gitea source is not a verified fork of origin")
		}
	}
	dir, _, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return c, err
	}
	meta, err := readWorktreeMetadata(dir)
	if err != nil {
		return c, err
	}
	if meta != nil {
		if meta.UntrustedSource != nil {
			return c, errors.New("unverified Gitea checkout")
		}
		if h := meta.ChangeRequestLookupTarget; h != nil {
			wrongOwner := h.HeadRepositoryOwner != "" && !strings.HasPrefix(c.source.FullName, h.HeadRepositoryOwner+"/")
			if !changeRequestHintMatchesBranch(*h, c.branch) || h.ChangeRequestNumber <= 0 || h.HeadRef != c.branch || wrongOwner {
				return c, errors.New("Gitea checkout identity changed")
			}
			c.number = h.ChangeRequestNumber
		}
	}
	if c.base != "" {
		c.baseSHA, err = c.branchSHA(ctx, c.origin, c.base)
	}
	return c, err
}

type giteaWritePR struct {
	Number            int
	URL               string `json:"html_url"`
	Title, State      string
	Draft             bool
	Merged, Mergeable *bool
	Head, Base        struct {
		Ref, SHA string
		Repo     giteaProject
	}
}

func (c giteaCheckout) detail(ctx context.Context, n int) (pr giteaWritePR, err error) {
	path := "/pulls/" + strconv.Itoa(n)
	if err = c.api(ctx, c.origin.FullName+path, &pr); err != nil {
		return pr, err
	}
	source := pr.Head.Repo.ID == c.source.ID && pr.Head.Repo.FullName == c.source.FullName && pr.Head.Ref == c.branch && pr.Head.SHA == c.sha
	base := pr.Base.Repo.ID == c.origin.ID && pr.Base.Repo.FullName == c.origin.FullName && pr.Base.Ref != "" && (c.base == "" || pr.Base.Ref == c.base)
	if n <= 0 || pr.Number != n || c.number != 0 && n != c.number || pr.URL != c.origin.URL+path || !source || !base {
		return pr, errors.New("Gitea pull request identity changed")
	}
	return pr, nil
}

// Never treat a partial list or a second possible target as absence. Read
// the selected PR by number before trusting a list entry or a lost reply.
func (c giteaCheckout) openPR(ctx context.Context) (giteaWritePR, error) {
	var selected giteaWritePR
	for page := 1; page <= giteaOpenPRLookupMaxPages; page++ {
		var rows []giteaWritePR
		path := c.origin.FullName + "/pulls?state=open&limit=" + strconv.Itoa(giteaPRLookupPageSize) + "&page=" + strconv.Itoa(page)
		if err := c.api(ctx, path, &rows); err != nil {
			return selected, err
		}
		if rows == nil {
			return selected, errors.New("incomplete Gitea pull request lookup")
		}
		for _, row := range rows {
			if row.Head.Ref == "" || row.Base.Ref == "" || row.Number <= 0 {
				return selected, errors.New("incomplete Gitea pull request identity")
			}
			if row.Head.Ref != c.branch || c.base != "" && row.Base.Ref != c.base || c.number != 0 && row.Number != c.number {
				continue
			}
			if row.Head.Repo.ID != c.source.ID && row.Head.Repo.ID > 0 && row.Head.Repo.FullName != "" && row.Head.Repo.FullName != c.source.FullName {
				continue
			}
			if selected.Number != 0 {
				return selected, errors.New("ambiguous Gitea pull request")
			}
			selected = row
		}
		if len(rows) < giteaPRLookupPageSize {
			if selected.Number == 0 {
				return selected, nil
			}
			pr, err := c.detail(ctx, selected.Number)
			if err != nil {
				return pr, err
			}
			sameHead := pr.Head.SHA == selected.Head.SHA && pr.Head.Repo.ID == selected.Head.Repo.ID && pr.Head.Repo.FullName == selected.Head.Repo.FullName
			sameBase := pr.Base.Ref == selected.Base.Ref && pr.Base.Repo.ID == selected.Base.Repo.ID && pr.Base.Repo.FullName == selected.Base.Repo.FullName
			if !pr.open() || !sameHead || !sameBase || pr.URL != selected.URL {
				return pr, errors.New("Gitea pull request identity changed")
			}
			return pr, nil
		}
	}
	return selected, errors.New("incomplete Gitea pull request lookup")
}

func createGiteaPR(ctx context.Context, cwd string, opts CreatePROptions) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, forgeCommandTimeout)
	defer cancel()
	c, err := readGiteaCheckout(ctx, cwd, opts.BaseRef)
	if err != nil {
		return "", err
	}
	if c.number != 0 || c.base == "" || c.base == c.branch && c.source.ID == c.origin.ID {
		return "", errors.New("choose a distinct Gitea base and unpublished branch")
	}
	if !c.source.Permissions.Push {
		return "", errors.New("Gitea source push permission unavailable")
	}
	title := opts.Title
	if opts.Draft && !strings.HasPrefix(strings.ToLower(title), "wip:") {
		title = "WIP: " + title
	}
	existing, err := c.openPR(ctx)
	if err != nil {
		return "", err
	}
	if existing.Number != 0 {
		if existing.Title != title {
			return "", errors.New("a different Gitea pull request already exists for this head")
		}
		return existing.URL, nil
	}
	before, err := readGiteaCheckout(ctx, cwd, opts.BaseRef)
	if err != nil || before != c {
		return "", errors.New("checkout changed before Gitea publication")
	}
	if err := c.checkHead(ctx); err != nil {
		return "", err
	}
	if err := pushBranch(ctx, cwd, c.branch, c.target); err != nil {
		return "", err
	}
	fresh, err := readGiteaCheckout(ctx, cwd, opts.BaseRef)
	if err != nil || fresh != c {
		return "", errors.New("checkout changed before Gitea creation")
	}
	sha, err := c.branchSHA(ctx, c.source, c.branch)
	if err != nil || sha != c.sha {
		return "", errors.New("Gitea branch differs from published commit")
	}
	if err := c.checkHead(ctx); err != nil {
		return "", err
	}
	head := c.branch
	if c.source.ID != c.origin.ID {
		owner, _, _ := strings.Cut(c.source.FullName, "/")
		head = owner + ":" + head
	}
	out, err := runTea(ctx, cwd, "pr", "create", "--login", c.login, "--repo", c.origin.FullName, "--title", title, "--description", opts.Body, "--head", head, "--base", c.base)
	if err != nil || out == "" {
		pr, lookupErr := c.openPR(ctx)
		if lookupErr == nil && pr.Number > 0 && pr.Title == title {
			return pr.URL, nil
		}
		return "", errors.New("Gitea creation unconfirmed; refresh the pull request")
	}
	for _, field := range strings.Fields(out) {
		if raw, ok := strings.CutPrefix(field, c.origin.URL+"/pulls/"); ok {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 {
				break
			}
			pr, err := c.detail(ctx, n)
			if err == nil && pr.URL == field && pr.open() && pr.Title == title {
				return pr.URL, nil
			}
		}
	}
	return "", errors.New("Gitea did not confirm the requested pull request URL")
}

func (pr giteaWritePR) open() bool { return pr.State == "open" && pr.Merged != nil && !*pr.Merged }

// Git commands outside BySpace do not participate in the mutation gate.
func (c giteaCheckout) checkHead(ctx context.Context) error {
	branch, err := publicationHead(ctx, c.cwd)
	if err != nil || branch != c.branch {
		return errors.New("Gitea checkout branch changed")
	}
	sha, err := runGit(ctx, c.cwd, "rev-parse", "--verify", "HEAD")
	if err != nil || sha != c.sha {
		return errors.New("Gitea checkout commit changed")
	}
	return nil
}

func (pr giteaWritePR) ready() bool {
	title := strings.ToLower(strings.TrimSpace(pr.Title))
	return !pr.Draft && title != "" && !strings.HasPrefix(title, "wip:") && !strings.HasPrefix(title, "draft:") && !strings.HasPrefix(title, "[wip]") && boolOrFalse(pr.Mergeable)
}

// tea api --include writes HTTP headers to stderr and can exit zero even
// on HTTP errors. Require one status line and keep diagnostics private.
func (c giteaCheckout) apiStatus(ctx context.Context, args ...string) (string, int, error) {
	args = append([]string{"api", "--login", c.login, "--include"}, args...)
	body, headers, err := runForgeCLIWithStderr(ctx, forgeCommandTimeout, "tea", c.cwd, args...)
	line, rest, _ := strings.Cut(strings.TrimSpace(headers), "\n")
	fields := strings.Fields(line)
	if len(fields) < 2 || len(fields[1]) != 3 || strings.Contains("\n"+rest, "\nHTTP/") {
		return body, 0, err
	}
	if _, _, ok := http.ParseHTTPVersion(fields[0]); !ok {
		return body, 0, err
	}
	code, _ := strconv.Atoi(fields[1])
	return body, code, err
}

// The release handlers in Gitea 1.24–1.27 pass head_commit_id to the
// merge service and only schedule if requested. Newer handlers may enqueue
// even a direct POST. Verify the selected login and CLI before any write.
var directGiteaVersion = regexp.MustCompile(`^1\.2[4-7]\.(0|[1-9][0-9]*)$`)

func (c giteaCheckout) supportsDirectMerge(ctx context.Context) bool {
	if strings.Contains(c.site, "forgejo") || c.site == "https://codeberg.org" {
		return false
	}
	body, status, err := c.apiStatus(ctx, "version")
	var server struct{ Version string }
	return err == nil && status == http.StatusOK && json.Unmarshal([]byte(body), &server) == nil && directGiteaVersion.MatchString(server.Version)
}

func mergeGiteaPR(ctx context.Context, cwd, method string) error {
	c, err := readGiteaCheckout(ctx, cwd, "")
	if err != nil {
		return err
	}
	if !c.supportsDirectMerge(ctx) {
		return errors.New("direct merge unavailable: verify tea api --include support and a stable Gitea 1.24–1.27 server")
	}
	if !c.origin.Permissions.Push {
		return errors.New("Gitea merge permission unavailable")
	}
	if !map[string]bool{"merge": c.origin.Merge, "squash": c.origin.Squash, "rebase": c.origin.Rebase}[method] {
		return errors.New("Gitea merge method unavailable")
	}
	pr, err := c.openPR(ctx)
	if err != nil {
		return err
	}
	if !pr.ready() {
		return errors.New("Gitea pull request is not ready for direct merge")
	}
	fresh, err := readGiteaCheckout(ctx, cwd, "")
	if err != nil || fresh != c {
		return errors.New("checkout or Gitea permissions changed before merge")
	}
	current, err := c.openPR(ctx)
	if err != nil {
		return err
	}
	if current.Number != pr.Number || current.Base.Ref != pr.Base.Ref || current.Base.SHA != pr.Base.SHA || !current.ready() {
		return errors.New("Gitea pull request or readiness changed before merge")
	}
	if err := c.checkHead(ctx); err != nil {
		return err
	}
	body, status, err := c.apiStatus(ctx, "--method", "POST", "-f", "do="+method, "-f", "head_commit_id="+c.sha,
		"-F", "force_merge=false", "-F", "merge_when_checks_succeed=false", "-F", "delete_branch_after_merge=false",
		"repos/"+c.origin.FullName+"/pulls/"+strconv.Itoa(pr.Number)+"/merge")
	if status == http.StatusConflict {
		return errors.New("Gitea merge conflict (HTTP 409): refresh the pull request and review the current head")
	}
	if status == http.StatusOK && body == "" && err == nil {
		return nil
	}
	if status != 0 && status != http.StatusOK {
		return errors.New("Gitea direct merge unavailable (HTTP " + strconv.Itoa(status) + "). Refresh the pull request and check permissions")
	}
	// A lost response can follow a successful write. Reconcile by number,
	// repository, base and reviewed SHA without issuing another POST.
	result, lookupErr := c.detail(ctx, pr.Number)
	if lookupErr == nil && result.Base.Ref == pr.Base.Ref && result.State == "closed" && boolOrFalse(result.Merged) {
		return nil
	}
	return errors.New("Gitea direct merge unconfirmed. Refresh the pull request before retrying")
}
