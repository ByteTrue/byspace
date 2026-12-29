package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The current branch's merge request on GitLab, ported from getCurrentPullRequestStatus in the
// archived Node daemon's gitlab-service.ts.
//
// The MR is found by source branch, not by asking glab for "the current branch's" MR: an open MR
// wins, and a merged or closed one counts only while the checkout is still on its head commit. Its
// checks are the latest pipeline's jobs, and the aggregate is GitLab's own pipeline status.

type gitLabPipelineRef struct {
	SHA    string  `json:"sha"`
	ID     *int64  `json:"id"`
	Status *string `json:"status"`
	WebURL *string `json:"web_url"`
}

type gitLabMergeRequest struct {
	SourceID                    int                `json:"source_project_id"`
	TargetID                    int                `json:"target_project_id"`
	SquashOnMerge               *bool              `json:"squash_on_merge"`
	IID                         int                `json:"iid"`
	Title                       string             `json:"title"`
	WebURL                      string             `json:"web_url"`
	State                       string             `json:"state"`
	SourceBranch                string             `json:"source_branch"`
	TargetBranch                string             `json:"target_branch"`
	SHA                         string             `json:"sha"`
	Draft                       *bool              `json:"draft"`
	WorkInProgress              *bool              `json:"work_in_progress"`
	HasConflicts                *bool              `json:"has_conflicts"`
	BlockingDiscussionsResolved *bool              `json:"blocking_discussions_resolved"`
	MergeWhenPipelineSucceeds   *bool              `json:"merge_when_pipeline_succeeds"`
	ApprovalsRequired           *int               `json:"approvals_required"`
	ApprovalsGiven              *int               `json:"approvals_given"`
	MergedAt                    *string            `json:"merged_at"`
	DetailedMergeStatus         *string            `json:"detailed_merge_status"`
	MergeStatus                 *string            `json:"merge_status"`
	HeadPipeline                *gitLabPipelineRef `json:"head_pipeline"`
	References                  *struct {
		Full string `json:"full"`
	} `json:"references"`
}

type gitLabApprovalsResponse struct {
	ApprovedBy        []json.RawMessage `json:"approved_by"`
	ApprovalsRequired *int              `json:"approvals_required"`
	ApprovalsLeft     *int              `json:"approvals_left"`
}

type gitLabPipelineJob struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Stage        string   `json:"stage"`
	Status       string   `json:"status"`
	AllowFailure bool     `json:"allow_failure"`
	WebURL       *string  `json:"web_url"`
	Duration     *float64 `json:"duration"`
}

var noMergeRequestPattern = regexp.MustCompile(`(?i)no (open )?merge requests?`)

// gitLabActivePipelineStatuses are GitLab's not-yet-finished statuses (protocol gitlab-pipeline.ts).
var gitLabActivePipelineStatuses = map[string]bool{
	"created": true, "waiting_for_resource": true, "preparing": true, "pending": true,
	"running": true, "canceling": true, "scheduled": true,
}

// currentGitLabMergeRequest resolves and describes the checkout's MR; nil when it has none.
func currentGitLabMergeRequest(ctx context.Context, cwd string, target PRLookupTarget) (map[string]any, error) {
	if !forgeCLIInstalled("glab") {
		return nil, nil
	}
	mr, err := resolveCurrentGitLabMergeRequest(ctx, cwd, target)
	if err != nil {
		if noMergeRequestPattern.MatchString(err.Error()) {
			return nil, nil
		}
		return nil, err
	}
	if mr == nil {
		return nil, nil
	}
	approvals := fetchGitLabMergeRequestApprovals(ctx, cwd, *mr)
	checks, pipelineStatus := fetchGitLabMergeRequestJobs(ctx, cwd, *mr)
	facts := gitLabStatusFacts(*mr, approvals)
	facts["autoMergeMethods"], facts["canCancelAutoMerge"] = gitLabAutoMergeOptions(ctx, cwd, target, *mr)
	return gitLabMergeRequestStatus(*mr, facts, checks, pipelineStatus), nil
}

func resolveCurrentGitLabMergeRequest(ctx context.Context, cwd string, target PRLookupTarget) (*gitLabMergeRequest, error) {
	if strings.HasPrefix(target.HeadRef, "-") {
		return nil, fmt.Errorf("refusing branch name that starts with a dash: %q", target.HeadRef)
	}
	out, stderr, err := runForgeCLIWithStderr(ctx, forgeCommandTimeout, "glab", cwd, "mr", "list", "--all",
		"--source-branch", target.HeadRef, "--order", "updated_at", "--sort", "desc", "--per-page", "100", "-F", "json")
	if err != nil {
		return nil, fmt.Errorf("%s", strings.TrimSpace(stderr+" "+err.Error()))
	}
	var listed []gitLabMergeRequest
	if strings.TrimSpace(out) != "" {
		if err := json.Unmarshal([]byte(out), &listed); err != nil {
			return nil, err
		}
	}
	var match *gitLabMergeRequest
	for i := range listed {
		if listed[i].SourceBranch == target.HeadRef && gitLabMergeRequestState(listed[i].State) == "open" {
			match = &listed[i]
			break
		}
	}
	if match == nil && target.HeadSha != "" {
		for i := range listed {
			if listed[i].SourceBranch == target.HeadRef && gitLabMergeRequestState(listed[i].State) != "open" && listed[i].SHA == target.HeadSha {
				match = &listed[i]
				break
			}
		}
	}
	if match == nil {
		return nil, nil
	}
	out, stderr, err = runForgeCLIWithStderr(ctx, forgeCommandTimeout, "glab", cwd, "mr", "view", strconv.Itoa(match.IID), "-F", "json")
	if err != nil {
		return nil, fmt.Errorf("%s", strings.TrimSpace(stderr+" "+err.Error()))
	}
	var mr gitLabMergeRequest
	if err := json.Unmarshal([]byte(out), &mr); err != nil {
		return nil, err
	}
	return &mr, nil
}

// fetchGitLabMergeRequestApprovals is best-effort: a host without the endpoint keeps the MR status.
func fetchGitLabMergeRequestApprovals(ctx context.Context, cwd string, mr gitLabMergeRequest) *gitLabApprovalsResponse {
	projectPath := gitLabProjectPath(gitLabFullReference(mr))
	if projectPath == "" {
		return nil
	}
	out, _, err := runForgeCLIWithStderr(ctx, forgeCommandTimeout, "glab", cwd, "api",
		fmt.Sprintf("projects/%s/merge_requests/%d/approvals", url.PathEscape(projectPath), mr.IID))
	if err != nil {
		return nil
	}
	var approvals gitLabApprovalsResponse
	if json.Unmarshal([]byte(out), &approvals) != nil {
		return nil
	}
	return &approvals
}

// fetchGitLabMergeRequestJobs reads the MR's latest pipeline: its jobs as checks, and its status.
func fetchGitLabMergeRequestJobs(ctx context.Context, cwd string, mr gitLabMergeRequest) ([]map[string]any, string) {
	if mr.HeadPipeline == nil || mr.HeadPipeline.ID == nil {
		return []map[string]any{}, ""
	}
	out, _, err := runForgeCLIWithStderr(ctx, forgeCommandTimeout, "glab", cwd, "ci", "get",
		"--merge-request", strconv.Itoa(mr.IID), "--with-job-details", "-F", "json")
	if err != nil {
		return []map[string]any{}, ""
	}
	var pipeline struct {
		Status string              `json:"status"`
		Jobs   []gitLabPipelineJob `json:"jobs"`
	}
	if json.Unmarshal([]byte(out), &pipeline) != nil {
		return []map[string]any{}, ""
	}
	// glab lists jobs newest first; ascending id is creation order.
	sort.SliceStable(pipeline.Jobs, func(i, j int) bool { return pipeline.Jobs[i].ID < pipeline.Jobs[j].ID })
	checks := make([]map[string]any, 0, len(pipeline.Jobs))
	for _, job := range pipeline.Jobs {
		checks = append(checks, gitLabJobCheck(job))
	}
	return checks, pipeline.Status
}

func gitLabJobCheck(job gitLabPipelineJob) map[string]any {
	raw := strings.ToLower(job.Status)
	var status string
	switch {
	case raw == "failed" && job.AllowFailure:
		// GitLab counts it as passed with a warning: the aggregate stays green.
		status = "success"
	case raw == "manual" && job.AllowFailure:
		status = "skipped"
	default:
		status = gitLabJobCheckStatus(raw)
	}
	check := map[string]any{
		"name":       job.Name,
		"status":     status,
		"url":        nil,
		"workflow":   job.Stage,
		"checkRunId": job.ID,
	}
	if job.WebURL != nil {
		check["url"] = *job.WebURL
	}
	switch {
	case raw == "manual" && job.AllowFailure:
		check["traits"] = []string{"manual"}
	case raw == "manual":
		check["traits"] = []string{"manual", "action_required"}
	case raw == "failed" && job.AllowFailure:
		check["traits"] = []string{"warning"}
	}
	return check
}

func gitLabJobCheckStatus(raw string) string {
	switch raw {
	case "success", "passed":
		return "success"
	case "failed":
		return "failure"
	case "canceled", "cancelled":
		return "cancelled"
	case "skipped":
		return "skipped"
	default:
		// running, pending, manual, created and anything still active or unknown.
		return "pending"
	}
}

// gitLabPipelineChecksStatus is GitLab's own aggregate: post-success manual deploy jobs must not
// hold an MR at "pending" forever, which deriving it from the jobs would.
func gitLabPipelineChecksStatus(status string) string {
	switch status {
	case "success", "passed":
		return "success"
	case "failed":
		return "failure"
	case "canceled", "cancelled":
		return "none"
	case "manual":
		return "pending"
	}
	if gitLabActivePipelineStatuses[status] {
		return "pending"
	}
	return "none"
}

func gitLabMergeRequestState(state string) string {
	switch state {
	case "opened":
		return "open"
	case "merged":
		return "merged"
	default:
		return "closed"
	}
}

func gitLabFullReference(mr gitLabMergeRequest) string {
	if mr.References == nil {
		return ""
	}
	return mr.References.Full
}

func gitLabMergeRequestStatus(mr gitLabMergeRequest, facts map[string]any, checks []map[string]any, pipelineStatus string) map[string]any {
	projectPath := gitLabProjectPath(gitLabFullReference(mr))
	status := map[string]any{
		"number":         mr.IID,
		"url":            mr.WebURL,
		"title":          mr.Title,
		"state":          gitLabMergeRequestState(mr.State),
		"baseRefName":    mr.TargetBranch,
		"headRefName":    mr.SourceBranch,
		"isMerged":       mr.State == "merged" || (mr.MergedAt != nil && *mr.MergedAt != ""),
		"isDraft":        gitLabDraft(mr),
		"mergeable":      gitLabMergeable(mr),
		"checks":         checks,
		"reviewDecision": nil,
		"forgeSpecific":  facts,
	}
	if pipelineStatus == "" && mr.HeadPipeline != nil && mr.HeadPipeline.Status != nil {
		pipelineStatus = *mr.HeadPipeline.Status
	}
	status["checksStatus"] = gitLabPipelineChecksStatus(pipelineStatus)
	if projectPath != "" {
		status["projectPath"] = projectPath
		segments := strings.Split(strings.Trim(projectPath, "/"), "/")
		status["repoOwner"] = segments[0]
		status["repoName"] = segments[len(segments)-1]
	}
	return status
}

func gitLabDraft(mr gitLabMergeRequest) bool {
	if mr.Draft != nil {
		return *mr.Draft
	}
	return mr.WorkInProgress != nil && *mr.WorkInProgress
}

// gitLabMergeable reads GitLab's merge signals: detailed_merge_status (15.6+), else the legacy
// merge_status without conflicts.
func gitLabMergeable(mr gitLabMergeRequest) string {
	conflicts := mr.HasConflicts != nil && *mr.HasConflicts
	if conflicts {
		return "CONFLICTING"
	}
	if mr.DetailedMergeStatus != nil {
		if *mr.DetailedMergeStatus == "mergeable" {
			return "MERGEABLE"
		}
		return "UNKNOWN"
	}
	if mr.MergeStatus != nil && *mr.MergeStatus == "can_be_merged" {
		return "MERGEABLE"
	}
	return "UNKNOWN"
}

func gitLabStatusFacts(mr gitLabMergeRequest, approvals *gitLabApprovalsResponse) map[string]any {
	required := 0
	if approvals != nil && approvals.ApprovalsRequired != nil {
		required = *approvals.ApprovalsRequired
	} else if mr.ApprovalsRequired != nil {
		required = *mr.ApprovalsRequired
	}
	given := 0
	switch {
	case approvals != nil && approvals.ApprovedBy != nil:
		given = len(approvals.ApprovedBy)
	case approvals != nil && approvals.ApprovalsRequired != nil && approvals.ApprovalsLeft != nil:
		given = max(0, *approvals.ApprovalsRequired-*approvals.ApprovalsLeft)
	case mr.ApprovalsGiven != nil:
		given = *mr.ApprovalsGiven
	}
	facts := map[string]any{
		"forge":                       "gitlab",
		"detailedMergeStatus":         stringOrNil(mr.DetailedMergeStatus),
		"mergeStatus":                 stringOrNil(mr.MergeStatus),
		"hasConflicts":                mr.HasConflicts != nil && *mr.HasConflicts,
		"blockingDiscussionsResolved": mr.BlockingDiscussionsResolved == nil || *mr.BlockingDiscussionsResolved,
		"approvalsRequired":           required,
		"approvalsGiven":              given,
		"pipelineStatus":              nil,
		"pipelineId":                  nil,
		"pipelineUrl":                 nil,
		"mergeWhenPipelineSucceeds":   mr.MergeWhenPipelineSucceeds != nil && *mr.MergeWhenPipelineSucceeds,
	}
	if pipeline := mr.HeadPipeline; pipeline != nil {
		facts["pipelineStatus"] = stringOrNil(pipeline.Status)
		facts["pipelineUrl"] = stringOrNil(pipeline.WebURL)
		if pipeline.ID != nil {
			facts["pipelineId"] = *pipeline.ID
		}
	}
	return facts
}

type gitLabPipelineDetails struct {
	ID     int64               `json:"id"`
	Status string              `json:"status"`
	Ref    *string             `json:"ref"`
	SHA    *string             `json:"sha"`
	WebURL *string             `json:"web_url"`
	Jobs   []gitLabPipelineJob `json:"jobs"`
}

// gitlabCheckDetails fetches a GitLab pipeline's stages and jobs for the PR pane.
//
// changeRequestNumber routes to the merge request's head pipeline (`--merge-request`), which also
// resolves fork/detached MR pipelines in their source project. Without it, checkRunId addresses
// the pipeline directly (`--pipeline-id`). When both are present, a differing pipeline id is only
// accepted if checkRunId names one of that pipeline's jobs; otherwise the request points at a
// different or stale pipeline and is rejected instead of silently returning another pipeline.
func gitlabCheckDetails(ctx context.Context, cwd string, opts CheckDetailsOptions) (map[string]any, error) {
	if opts.WorkflowRunID > 0 {
		return nil, fmt.Errorf("GitLab check details do not accept workflowRunId; require checkRunId or changeRequestNumber")
	}
	if opts.CheckRunID <= 0 && opts.ChangeRequestNumber <= 0 {
		return nil, fmt.Errorf("GitLab check details require checkRunId or changeRequestNumber")
	}
	if !forgeCLIInstalled("glab") {
		return nil, fmt.Errorf("glab is not installed")
	}
	args := []string{"ci", "get"}
	selector := ""
	if opts.ChangeRequestNumber > 0 {
		args = append(args, "--merge-request", strconv.Itoa(opts.ChangeRequestNumber))
		selector = fmt.Sprintf("merge request #%d", opts.ChangeRequestNumber)
	} else {
		args = append(args, "--pipeline-id", strconv.Itoa(opts.CheckRunID))
		selector = fmt.Sprintf("pipeline %d", opts.CheckRunID)
	}
	args = append(args, "--with-job-details", "-F", "json")
	out, stderr, err := runForgeCLIWithStderr(ctx, forgeCommandTimeout, "glab", cwd, args...)
	if err != nil {
		return nil, fmt.Errorf("could not load GitLab %s: %s", selector, forgeCommandFailure(stderr, err))
	}
	var pipeline gitLabPipelineDetails
	if err := json.Unmarshal([]byte(out), &pipeline); err != nil {
		return nil, fmt.Errorf("could not read GitLab %s: %w", selector, err)
	}
	if pipeline.ID <= 0 {
		return nil, fmt.Errorf("GitLab %s did not include a pipeline id", selector)
	}
	if pipeline.Status == "" {
		return nil, fmt.Errorf("GitLab pipeline %d did not include a status", pipeline.ID)
	}
	if opts.CheckRunID > 0 && pipeline.ID != int64(opts.CheckRunID) {
		if opts.ChangeRequestNumber <= 0 || !gitLabPipelineHasJob(pipeline, int64(opts.CheckRunID)) {
			return nil, fmt.Errorf("GitLab pipeline %d for %s does not match requested check %d", pipeline.ID, selector, opts.CheckRunID)
		}
	}
	for _, job := range pipeline.Jobs {
		if job.ID <= 0 || strings.TrimSpace(job.Name) == "" || strings.TrimSpace(job.Stage) == "" || strings.TrimSpace(job.Status) == "" {
			return nil, fmt.Errorf("GitLab pipeline %d contained an invalid job", pipeline.ID)
		}
	}
	return gitLabPipelineCheckDetails(pipeline), nil
}

func gitLabPipelineHasJob(pipeline gitLabPipelineDetails, jobID int64) bool {
	for _, job := range pipeline.Jobs {
		if job.ID == jobID {
			return true
		}
	}
	return false
}

func gitLabPipelineCheckDetails(pipeline gitLabPipelineDetails) map[string]any {
	name := fmt.Sprintf("Pipeline #%d", pipeline.ID)
	if ref := stringValue(pipeline.Ref); ref != "" {
		name = fmt.Sprintf("Pipeline (%s)", ref)
	}
	webURL := nullableString(stringValue(pipeline.WebURL))
	return map[string]any{
		"checkRunId":    pipeline.ID,
		"workflowRunId": nil,
		"name":          name,
		"status":        nil,
		"conclusion":    nil,
		"url":           webURL,
		"detailsUrl":    webURL,
		"output":        nil,
		"annotations":   []map[string]any{},
		"failedJobs":    []map[string]any{},
		"truncated":     false,
		"pipeline":      gitLabPipelinePayload(pipeline),
	}
}

func gitLabPipelinePayload(pipeline gitLabPipelineDetails) map[string]any {
	jobs := append([]gitLabPipelineJob(nil), pipeline.Jobs...)
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].ID < jobs[j].ID })

	type stageAccumulator struct {
		name   string
		jobs   []map[string]any
		states []gitLabPipelineJobState
	}
	stages := make([]*stageAccumulator, 0)
	byStage := map[string]*stageAccumulator{}
	for _, job := range jobs {
		status := gitLabPipelineDetailStatus(job.Status)
		urlValue := any(nil)
		if job.WebURL != nil {
			urlValue = *job.WebURL
		}
		var durationValue any
		if job.Duration != nil {
			durationValue = *job.Duration
		}
		jobPayload := map[string]any{
			"id":              job.ID,
			"name":            job.Name,
			"stage":           job.Stage,
			"status":          status,
			"url":             urlValue,
			"allowFailure":    job.AllowFailure,
			"durationSeconds": durationValue,
		}
		stage := byStage[job.Stage]
		if stage == nil {
			stage = &stageAccumulator{name: job.Stage}
			byStage[job.Stage] = stage
			stages = append(stages, stage)
		}
		stage.jobs = append(stage.jobs, jobPayload)
		stage.states = append(stage.states, gitLabPipelineJobState{status: status, allowFailure: job.AllowFailure})
	}

	stagePayloads := make([]map[string]any, 0, len(stages))
	for _, stage := range stages {
		stagePayloads = append(stagePayloads, map[string]any{
			"name":   stage.name,
			"status": gitLabStageStatus(stage.states),
			"jobs":   stage.jobs,
		})
	}
	return map[string]any{
		"id":     pipeline.ID,
		"status": gitLabPipelineDetailStatus(pipeline.Status),
		"url":    nullableString(stringValue(pipeline.WebURL)),
		"ref":    nullableString(stringValue(pipeline.Ref)),
		"sha":    nullableString(stringValue(pipeline.SHA)),
		"stages": stagePayloads,
	}
}

type gitLabPipelineJobState struct {
	status       string
	allowFailure bool
}

func gitLabPipelineDetailStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "success", "passed":
		return "success"
	case "failed":
		return "failed"
	case "running":
		return "running"
	case "created":
		return "created"
	case "canceled", "cancelled":
		return "canceled"
	case "skipped":
		return "skipped"
	case "manual":
		return "manual"
	default:
		if gitLabActivePipelineStatuses[strings.ToLower(strings.TrimSpace(raw))] {
			return "pending"
		}
		return "unknown"
	}
}

var gitLabStageStatusPriority = []string{"running", "failed", "pending", "created", "manual", "canceled", "skipped", "success"}

func gitLabStageStatus(jobs []gitLabPipelineJobState) string {
	present := map[string]bool{}
	for _, job := range jobs {
		status := job.status
		if job.allowFailure && (status == "failed" || status == "manual") {
			status = "success"
		}
		present[status] = true
	}
	for _, status := range gitLabStageStatusPriority {
		if present[status] {
			return status
		}
	}
	return "unknown"
}
