package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

func (m gitLabMergeRequest) activeHeadPipeline() bool {
	p := m.HeadPipeline
	if p == nil || p.ID == nil || p.Status == nil {
		return false
	}
	sameHead := m.SHA != "" && p.SHA == m.SHA
	active := *p.ID > 0 && gitLabActivePipelineStatuses[*p.Status]
	return sameHead && active
}

// REST auto_merge=true can fall through to an immediate merge if CI ends
// during dispatch. GitLab's GraphQL accept mutation with an explicit strategy
// checks eligibility and SHA without that fallback. Never retry via REST.
const gitLabScheduleMutation = `mutation($project:ID!,$iid:String!,$sha:String!,$squash:Boolean!){
 mergeRequestAccept(input:{projectPath:$project,iid:$iid,sha:$sha,squash:$squash,strategy:MERGE_WHEN_CHECKS_PASS}){
  mergeRequest{iid} errors
 }
}`

func (c gitLabCheckout) schedule(ctx context.Context, cwd string, iid int, method string) bool {
	var result struct {
		Errors []json.RawMessage
		Data   struct {
			MergeRequestAccept struct {
				Errors       []string
				MergeRequest struct{ IID string }
			}
		}
	}
	number := strconv.Itoa(iid)
	err := c.api(ctx, cwd, &result, "graphql", "--method", "POST", "-f", "query="+gitLabScheduleMutation,
		"-f", "project="+c.path, "-f", "iid="+number, "-f", "sha="+c.sha, "-F", "squash="+strconv.FormatBool(method == "squash"))
	accepted := result.Data.MergeRequestAccept
	valid := err == nil && len(result.Errors) == 0
	noErrors := accepted.Errors != nil && len(accepted.Errors) == 0
	return valid && noErrors && accepted.MergeRequest.IID == number
}

func (c gitLabCheckout) setAutoMerge(ctx context.Context, cwd string, p gitLabProjects, mr gitLabMR, action prAction, method string) error {
	endpoint := fmt.Sprintf("projects/%d/merge_requests/%d", p.ID, mr.IID)
	enable := action == scheduleMerge
	var accepted bool
	if enable {
		accepted = c.schedule(ctx, cwd, mr.IID, method)
	} else {
		// Cancellation has no SHA precondition. Use only the checked project and IID.
		var result struct{ Status string }
		err := c.api(ctx, cwd, &result, endpoint+"/cancel_merge_when_pipeline_succeeds", "--method", "POST")
		accepted = err == nil && result.Status == "success"
	}
	// A lost response can follow a committed write. Reconcile once even on
	// refusal, without treating a concurrent actor's change as our success.
	var current gitLabMR
	err := c.api(ctx, cwd, &current, endpoint, "--method", "GET")
	same := c.matches(p, current) && mr.sameTarget(current)
	confirmed := current.MergeWhenPipelineSucceeds != nil && *current.MergeWhenPipelineSucceeds == enable
	squash := current.SquashOnMerge
	strategy := !enable || (squash != nil && *squash == (method == "squash"))
	verified := err == nil && same && confirmed && strategy
	if !accepted || !verified {
		return errors.New("GitLab auto-merge change unconfirmed; check MR status, permissions and server support before retrying")
	}
	return nil
}
