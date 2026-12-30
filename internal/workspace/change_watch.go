package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

// ChangeObservation contains only stable facts. Never retain comment text, durations,
// credentials or rendered HTML in a long-lived watch or a prompt.
type ChangeObservation struct {
	Head, State, Checks string
	Failed              []string
	Pending             bool
	Activity            map[string]string
}

var changeHead = regexp.MustCompile(`^[a-fA-F0-9]{1,64}$`)

// ObserveChange reads by number, not branch. Branch lookup can silently switch to
// a different PR on the next push or lose a terminal result after a checkout.
func ObserveChange(ctx context.Context, cwd, expectedURL string, number int) (ChangeObservation, error) {
	var result ChangeObservation
	invalid := errors.New("change request identity unavailable")
	origin := OriginRemoteURL(ctx, cwd)
	repo, ok := projectkey.ParseRemote(origin)
	if !ok {
		return result, invalid
	}
	parts := strings.Split(repo.Path, "/")
	forge := ForgeForRemote(origin)
	if len(parts) < 2 || (forge != "gitlab" && len(parts) != 2) {
		return result, invalid
	}
	for _, part := range parts {
		if !gitHubRepoSegmentRe.MatchString(part) || part == "." || part == ".." {
			return result, invalid
		}
	}
	owner, name := parts[0], parts[len(parts)-1]
	id := strconv.Itoa(number)
	var status map[string]any
	switch forge {
	case "gitlab":
		raw, err := runForgeTimelineCommand(ctx, "glab", cwd, "mr", "view", id, "-F", "json")
		var mr gitLabMergeRequest
		if err != nil || json.Unmarshal([]byte(raw), &mr) != nil || mr.WebURL != expectedURL || mr.IID != number {
			return result, invalid
		}
		if mr.State != "opened" && mr.State != "merged" && mr.State != "closed" {
			return result, invalid
		}
		checks, pipeline := fetchGitLabMergeRequestJobs(ctx, cwd, mr)
		status = gitLabMergeRequestStatus(mr, nil, checks, pipeline)
		result.Head = mr.SHA
	case "gitea":
		r := giteaRepo{cwd: cwd, owner: owner, name: name}
		raw, err := runTea(ctx, cwd, "api", r.apiPath("pulls/"+id))
		var pr giteaPullAPI
		if err != nil || json.Unmarshal([]byte(raw), &pr) != nil || pr.HTMLURL != expectedURL || pr.Number != number {
			return result, invalid
		}
		item := pr.listItem()
		status = withGiteaChecks(ctx, cwd, item, giteaPRStatus(item))
		result.Head = pr.Head.Sha
	default:
		raw, err := runGitHubPRStatusCommand(ctx, cwd, []string{"pr", "view", id})
		var pr gitHubPRViewItem
		if err != nil || json.Unmarshal([]byte(raw), &pr) != nil {
			return result, invalid
		}
		status = gitHubPRStatus(pr, time.Now())
		result.Head = pr.HeadRefOid
	}
	result.State, _ = status["state"].(string)
	if status["url"] != expectedURL || status["number"] != number || !changeHead.MatchString(result.Head) || (result.State != "open" && result.State != "closed" && result.State != "merged") {
		return result, invalid
	}
	result.Checks, _ = status["checksStatus"].(string)
	checks, _ := status["checks"].([]map[string]any)
	for _, check := range checks {
		switch check["status"] {
		case "failure":
			result.Failed = append(result.Failed, fmt.Sprint(check["name"]))
		case "pending":
			result.Pending = true
		}
	}
	items, _, err := PullRequestTimeline(ctx, forge, cwd, owner, name, number)
	if err != nil && result.State == "open" {
		return result, err
	}
	result.Activity = map[string]string{}
	for _, item := range items {
		id, ok := item["id"].(string)
		if !ok || id == "" || strings.ContainsAny(id, "<>\n\r") {
			continue
		}
		key := fmt.Sprintf("%s %s", item["kind"], id)
		result.Activity[key] = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(item["body"]))))
	}
	return result, nil
}
