package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

type prAction string

const (
	mergeNow      prAction = "mergePullRequest"
	scheduleMerge prAction = "enablePullRequestAutoMerge"
	cancelMerge   prAction = "disablePullRequestAutoMerge"
)

func MergePR(ctx context.Context, cwd, method string) error {
	return mutatePR(ctx, cwd, mergeNow, method)
}

func SetAutoMerge(ctx context.Context, cwd string, enabled bool, method string) error {
	if enabled {
		return mutatePR(ctx, cwd, scheduleMerge, method)
	}
	return mutatePR(ctx, cwd, cancelMerge, method)
}

// Keep lookup, readiness and dispatch inside the same gate as publication.
func mutatePR(ctx context.Context, cwd string, action prAction, method string) error {
	// Both web requests have a 60s deadline. Share one command budget across all reads and the write.
	ctx, cancel := context.WithTimeout(ctx, forgeCommandTimeout)
	defer cancel()
	return WithCheckoutMutation(ctx, cwd, func() error {
		if action != cancelMerge {
			switch method {
			case "merge", "squash", "rebase":
			default:
				return errors.New("choose a supported merge method")
			}
		}
		switch DetectForge(ctx, cwd) {
		case "gitea":
			if action != mergeNow {
				return errors.New("auto-merge is unavailable on Gitea")
			}
			return mergeGiteaPR(ctx, cwd, method)
		case "gitlab":
			return mutateGitLabMR(ctx, cwd, action, method)
		}
		target, err := readMutationTarget(ctx, cwd)
		if err != nil {
			return err
		}
		pr, err := target.readPullRequest(ctx, cwd)
		if err != nil {
			return err
		}
		if err := pr.check(action, method); err != nil {
			return err
		}
		// Recheck the selected PR after discovery. GitHub also compares the
		// expected head atomically for direct merge and enable-auto.
		fresh, err := target.readPullRequest(ctx, cwd)
		if err != nil {
			return err
		}
		samePR := fresh.ID == pr.ID && fresh.Number == pr.Number && fresh.repo == pr.repo
		sameSchedule := action != cancelMerge || fresh.schedule() == pr.schedule()
		if !samePR || fresh.BaseRefName != pr.BaseRefName || !sameSchedule {
			return errors.New("pull request changed before dispatch")
		}
		if err := fresh.check(action, method); err != nil {
			return err
		}
		current, err := readMutationTarget(ctx, cwd)
		if err != nil || current != target {
			return errors.New("checkout changed before pull request action")
		}
		return target.dispatch(ctx, cwd, pr.ID, action, method)
	})
}

type prMutationTarget struct {
	PRLookupTarget
	branch, host, owner, name, base string
	number                          int
}

func readMutationTarget(ctx context.Context, cwd string) (prMutationTarget, error) {
	var t prMutationTarget
	branch, err := publicationHead(ctx, cwd)
	if err != nil {
		return t, err
	}
	t.branch = branch
	remote := OriginRemoteURL(ctx, cwd)
	loc, ok := parseRemoteLocation(remote)
	if !ok || ForgeForRemote(remote) != "github" {
		return t, errors.New("this pull request action requires a GitHub repository")
	}
	t.owner, t.name, _ = strings.Cut(twoSegmentRepoPath(loc.path), "/")
	if !gitHubRepoSegmentRe.MatchString(t.owner) || !gitHubRepoSegmentRe.MatchString(t.name) {
		return t, errors.New("invalid GitHub repository")
	}
	t.host = "github.com"
	if !isGitHubCloudHost(resolvedRemoteHost(ctx, loc)) {
		host, err := gitHubRoutingHost(ctx, cwd)
		if err != nil || host == "" {
			return t, errors.New("GitHub host unavailable")
		}
		t.host = host
	}
	lookup := prLookupForBranch(ctx, cwd, branch)
	if lookup == nil || lookup.HeadRef == "" || lookup.HeadSha == "" {
		return t, errors.New("missing pull request head")
	}
	t.PRLookupTarget = *lookup
	if t.HeadRepositoryOwner == "" {
		t.HeadRepositoryOwner = t.owner
	}
	dir, _, err := ResolveGitDirs(ctx, cwd)
	if err != nil {
		return t, err
	}
	meta, err := readWorktreeMetadata(dir)
	if err != nil {
		return t, err
	}
	if meta != nil && meta.ChangeRequestLookupTarget != nil {
		hint := meta.ChangeRequestLookupTarget
		if !changeRequestHintMatchesBranch(*hint, branch) {
			return t, errors.New("checkout no longer matches recorded pull request")
		}
		t.number = hint.ChangeRequestNumber
	}
	t.base, err = originPRBase(ctx, cwd, "")
	return t, err
}

// Ask for two rows so an ambiguous branch cannot select an arbitrary PR.
// A fork checkout can target either its origin or its parent.
const mutationLookup = `query($owner:String!,$name:String!,$head:String!){
 repository(owner:$owner,name:$name){ ...Candidates parent { ...Candidates } }
}
fragment Candidates on Repository {
 nameWithOwner autoMergeAllowed mergeCommitAllowed squashMergeAllowed rebaseMergeAllowed
 pullRequests(first:2,states:[OPEN],headRefName:$head){
  totalCount nodes { id number state isDraft baseRefName headRefName headRefOid
   headRepositoryOwner {login} mergeable ` + gitHubPRFactsFields + `
  }
 }
}`

type mutationPR struct {
	gitHubPRFactsNode
	ID, State, BaseRefName, HeadRefName, HeadRefOid, Mergeable string
	Number                                                     int
	IsDraft                                                    *bool
	HeadRepositoryOwner                                        struct{ Login string }
	AutoMergeRequest                                           json.RawMessage `json:"autoMergeRequest"`
	repo                                                       string
	policy                                                     gitHubMergePolicy
}
type mutationRepoFacts struct {
	gitHubMergePolicy
	NameWithOwner string
	PullRequests  struct {
		TotalCount *int
		Nodes      []mutationPR
	}
	Parent *mutationRepoFacts
}

func (t prMutationTarget) readPullRequest(ctx context.Context, cwd string) (mutationPR, error) {
	var result struct{ Repository *mutationRepoFacts }
	err := t.graphql(ctx, cwd, &result, "owner="+t.owner, "name="+t.name, "head="+t.HeadRef, "query="+mutationLookup)
	if err != nil {
		return mutationPR{}, err
	}
	repo := result.Repository
	if repo == nil || !strings.EqualFold(repo.NameWithOwner, t.owner+"/"+t.name) {
		return mutationPR{}, errors.New("unexpected GitHub repository")
	}
	var match *mutationPR
	for _, candidate := range []*mutationRepoFacts{repo, repo.Parent} {
		if candidate == nil {
			continue
		}
		set := candidate.PullRequests
		if set.TotalCount == nil || *set.TotalCount != len(set.Nodes) {
			return mutationPR{}, errors.New("incomplete pull request lookup")
		}
		for _, pr := range set.Nodes {
			if !strings.EqualFold(pr.HeadRepositoryOwner.Login, t.HeadRepositoryOwner) {
				continue
			}
			if match != nil {
				return mutationPR{}, errors.New("ambiguous pull request head")
			}
			if candidate.NameWithOwner == "" {
				return mutationPR{}, errors.New("missing pull request repository")
			}
			pr.repo = candidate.NameWithOwner
			pr.policy = candidate.gitHubMergePolicy
			match = &pr
		}
	}
	if match == nil || match.ID == "" || match.Number <= 0 || match.State != "OPEN" {
		return mutationPR{}, errors.New("no matching open pull request")
	}
	wrongHead := match.HeadRefName != t.HeadRef || match.HeadRefOid != t.HeadSha
	wrongBase := match.BaseRefName == "" || (t.base != "" && match.BaseRefName != t.base)
	wrongNumber := t.number != 0 && match.Number != t.number
	if wrongHead || wrongBase || wrongNumber {
		return mutationPR{}, errors.New("pull request target changed")
	}
	return *match, nil
}

type autoMergeIdentity struct {
	EnabledAt, MergeMethod string
	EnabledBy              struct{ Login string }
}

func (pr mutationPR) schedule() autoMergeIdentity {
	var request autoMergeIdentity
	if json.Unmarshal(pr.AutoMergeRequest, &request) != nil {
		return autoMergeIdentity{}
	}
	return request
}

func (pr mutationPR) check(action prAction, method string) error {
	if pr.IsMergeQueueEnabled == nil || pr.IsInMergeQueue == nil || *pr.IsMergeQueueEnabled || *pr.IsInMergeQueue {
		return errors.New("pull request merge queue active or unknown")
	}
	if action == cancelMerge {
		if pr.schedule().EnabledAt == "" || !boolOrFalse(pr.ViewerCanDisableAutoMerge) {
			return errors.New("auto-merge cancellation is unavailable")
		}
		return nil
	}
	if string(pr.AutoMergeRequest) != "null" || pr.IsDraft == nil || *pr.IsDraft || pr.Mergeable != "MERGEABLE" {
		return errors.New("pull request is not ready or already scheduled")
	}
	allowed := map[string]*bool{"merge": pr.policy.MergeCommitAllowed, "rebase": pr.policy.RebaseMergeAllowed, "squash": pr.policy.SquashMergeAllowed}
	if !boolOrFalse(allowed[method]) || pr.MergeStateStatus == nil {
		return errors.New("merge method or readiness unavailable")
	}
	if action == mergeNow {
		if *pr.MergeStateStatus != "CLEAN" && *pr.MergeStateStatus != "HAS_HOOKS" {
			return errors.New("pull request is not ready for direct merge")
		}
		return nil
	}
	if *pr.MergeStateStatus != "BLOCKED" || !boolOrFalse(pr.ViewerCanEnableAutoMerge) || !boolOrFalse(pr.policy.AutoMergeAllowed) {
		return errors.New("auto-merge scheduling is unavailable")
	}
	return nil
}

func (t prMutationTarget) graphql(ctx context.Context, cwd string, dest any, fields ...string) error {
	args := []string{"api", "graphql", "--hostname", t.host}
	for _, field := range fields {
		args = append(args, "-f", field)
	}
	raw, _, err := runForgeCommand(ctx, forgeCommandTimeout, "gh", cwd, ghProbeEnv(), args...)
	if err != nil {
		return errors.New("GitHub pull request command failed")
	}
	var envelope struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &envelope) != nil || len(envelope.Errors) != 0 || json.Unmarshal(envelope.Data, dest) != nil {
		return errors.New("GitHub returned incomplete pull request data")
	}
	return nil
}

func (t prMutationTarget) dispatch(ctx context.Context, cwd, id string, action prAction, method string) error {
	fields := []string{"id=" + id}
	signature, input := "$id:ID!", "pullRequestId:$id"
	if action != cancelMerge {
		fields = append(fields, "sha="+t.HeadSha, "method="+strings.ToUpper(method))
		signature += ",$sha:GitObjectID!,$method:PullRequestMergeMethod!"
		input += ",expectedHeadOid:$sha,mergeMethod:$method"
	}
	query := "mutation(" + signature + "){result:" + string(action) + "(input:{" + input + "}){pullRequest{id}}}"
	var response struct {
		Result struct{ PullRequest struct{ ID string } }
	}
	if err := t.graphql(ctx, cwd, &response, append(fields, "query="+query)...); err != nil {
		return err
	}
	if response.Result.PullRequest.ID != id {
		return errors.New("GitHub did not confirm the requested pull request")
	}
	return nil
}
