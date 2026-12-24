package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"

	"github.com/ByteTrue/byspace/internal/proc"
	"regexp"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/daemon"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
	"github.com/ByteTrue/byspace/internal/workspace/projectkey"
)

// CheckoutErrorCode values the protocol accepts.
const (
	CheckoutErrNotGitRepo    = "NOT_GIT_REPO"
	CheckoutErrNotAllowed    = "NOT_ALLOWED"
	CheckoutErrMergeConflict = "MERGE_CONFLICT"
	CheckoutErrUnknown       = "UNKNOWN"
)

// checkoutErr classifies a git failure into the code the protocol carries.
//
// The code is what lets the UI offer the right next step: a merge conflict needs "resolve in your
// editor", a non-repository needs "this is not a git checkout", and neither is a generic failure.
// Everything used to report UNKNOWN, so both looked like an unexplained error.
func checkoutErr(msg string) map[string]any {
	return map[string]any{
		"code":    classifyCheckoutError(msg),
		"message": msg,
	}
}

func (s *Server) occupiedBranchesForCwd(ctx context.Context, cwd string) []string {
	seen := make(map[string]struct{})
	add := func(branch string) {
		b := strings.TrimSpace(branch)
		if b != "" && b != "HEAD" {
			seen[b] = struct{}{}
		}
	}
	mainRepoRoot := ""
	if worktrees, err := workspace.ListWorktrees(ctx, cwd); err == nil {
		if len(worktrees) > 0 {
			mainRepoRoot = worktrees[0].WorktreePath
		}
		for _, wt := range worktrees {
			add(wt.Branch)
		}
	}
	if s != nil && s.store != nil {
		for _, b := range s.store.ListOccupiedBranchesForRepo(cwd, mainRepoRoot) {
			add(b)
		}
	}
	out := make([]string, 0, len(seen))
	for b := range seen {
		out = append(out, b)
	}
	sort.Strings(out)
	return out
}

func (s *Server) hasAttachedPullRequest(cwd, currentBranch string) bool {
	if s == nil {
		return false
	}
	runtime, _ := s.prStatusRuntime(cwd)
	if runtime == nil {
		return false
	}
	pr, ok := runtime["pullRequest"].(map[string]any)
	if !ok || pr == nil {
		return false
	}
	headRef, _ := pr["headRefName"].(string)
	if strings.TrimSpace(headRef) != "" && strings.TrimSpace(headRef) != currentBranch {
		return false
	}
	return true
}

func (s *Server) validateBranchRenameTarget(
	ctx context.Context,
	cwd string,
	status workspace.CheckoutStatus,
	currentBranch string,
	targetBranch string,
) error {
	if status.DefaultBranch != nil && strings.TrimSpace(*status.DefaultBranch) == currentBranch {
		return fmt.Errorf("cannot rename default branch %q", currentBranch)
	}
	if status.UpstreamRef != nil && strings.TrimSpace(*status.UpstreamRef) != "" {
		return fmt.Errorf("cannot rename published or upstream-tracking branch %q", currentBranch)
	}
	if s.hasAttachedPullRequest(cwd, currentBranch) {
		return fmt.Errorf("cannot rename branch %q because it has an associated change request", currentBranch)
	}
	for _, occupied := range s.occupiedBranchesForCwd(ctx, cwd) {
		if occupied == targetBranch {
			return fmt.Errorf("branch %q is already occupied by another workspace or worktree", targetBranch)
		}
	}
	return nil
}

func (s *Server) renameCheckoutBranch(ctx context.Context, cwd, targetBranch string) (string, error) {
	trimmed := strings.TrimSpace(targetBranch)
	if trimmed == "" {
		return "", fmt.Errorf("invalid branch name: branch name cannot be empty")
	}
	if err := workspace.AssertSafeGitRef(trimmed, "branch name"); err != nil {
		return "", err
	}
	status := workspace.GetCheckoutStatus(ctx, cwd, "")
	if !status.IsGit {
		return "", fmt.Errorf("not a git repository")
	}
	if status.CurrentBranch == nil || strings.TrimSpace(*status.CurrentBranch) == "" {
		return "", fmt.Errorf("cannot rename branch while HEAD is detached")
	}
	currentBranch := strings.TrimSpace(*status.CurrentBranch)
	if trimmed == currentBranch {
		return "", fmt.Errorf("cannot rename branch: new name matches current branch %q", currentBranch)
	}
	if err := s.validateBranchRenameTarget(ctx, cwd, status, currentBranch, trimmed); err != nil {
		return "", err
	}
	renamed, err := workspace.RenameBranch(ctx, cwd, trimmed)
	if err != nil {
		return "", err
	}
	if err := s.store.ClearWorkspaceBranchAutoNameEligibilityAtCwd(cwd); err != nil {
		log.Printf("clear branch auto-name eligibility at %s: %v", cwd, err)
	}
	return renamed, nil
}

// classifyCheckoutError maps git's own wording onto the protocol's codes.
func classifyCheckoutError(msg string) string {
	lowered := strings.ToLower(msg)
	switch {
	case strings.Contains(lowered, "not a git repository"),
		strings.Contains(lowered, "not a git repo"):
		return CheckoutErrNotGitRepo
	case strings.Contains(lowered, "would be overwritten"),
		strings.Contains(lowered, "not allowed"),
		strings.Contains(lowered, "cannot rename"),
		strings.Contains(lowered, "refusing to"),
		strings.Contains(lowered, "already checked out"),
		strings.Contains(lowered, "already used by worktree"),
		strings.Contains(lowered, "already occupied"),
		strings.Contains(lowered, "already exists"),
		strings.Contains(lowered, "invalid branch name"),
		strings.Contains(lowered, "permission denied"):
		return CheckoutErrNotAllowed
	case strings.Contains(lowered, "merge conflict"),
		strings.Contains(lowered, "conflict"),
		strings.Contains(lowered, "needs merge"),
		strings.Contains(lowered, "unmerged"):
		return CheckoutErrMergeConflict
	default:
		return CheckoutErrUnknown
	}
}

func (s *Server) handleGitParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "unsubscribe_checkout_diff_request":
		var req struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		_ = json.Unmarshal(raw, &req)
		s.UnregisterDiffSubscription(req.SubscriptionID)
		return

	case "checkout.refresh.request":
		// Recompute what the caller can see, then answer. Node's refresh invalidates the forge
		// service and re-reads the workspace snapshot with force: the client asking for a
		// refresh is asking for current facts, not an ack of the request. Re-reading the snapshot
		// is what picks up a branch the user switched in a terminal — without it the record keeps
		// the branch it was created on and every list shows a stale name.
		s.refreshWorkspacePlacementAtCwd(ctx, base.Cwd)
		s.broadcastCheckoutStatusUpdate(ctx, base.Cwd)
		s.refreshCheckoutDiffStat(ctx, base.Cwd)
		// The client asking for a refresh is asking for current facts: the pane must not keep a
		// cached comparison the daemon just re-read.
		s.diffEngine.InvalidateCwd(base.Cwd)
		_ = s.sendSessionMsg(ctx, sink, "checkout.refresh.response", map[string]any{
			"cwd":       base.Cwd,
			"success":   true,
			"error":     nil,
			"requestId": base.RequestID,
		})

	case "checkout.commits.file_diff.request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Sha       string `json:"sha"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(raw, &req)
		diffFile, err := workspace.GetCommitFileDiff(ctx, req.Cwd, req.Sha, req.Path)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.commits.file_diff.response", map[string]any{
			"cwd":       req.Cwd,
			"sha":       req.Sha,
			"path":      req.Path,
			"file":      diffFile,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "validate_branch_request":
		var req struct {
			RequestID  string `json:"requestId"`
			Cwd        string `json:"cwd"`
			BranchName string `json:"branchName"`
		}
		_ = json.Unmarshal(raw, &req)
		exists, resolved, isRemote := workspace.ValidateBranch(ctx, req.Cwd, req.BranchName)
		var resRef any
		if exists {
			resRef = resolved
		}
		_ = s.sendSessionMsg(ctx, sink, "validate_branch_response", map[string]any{
			"exists":      exists,
			"resolvedRef": resRef,
			"isRemote":    isRemote,
			"error":       nil,
			"requestId":   req.RequestID,
		})

	case "branch_suggestions_request":
		// The picker filters server-side: a repository with thousands of branches cannot ship the
		// whole list on every keystroke, and the client sends what the user typed.
		var suggestReq struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Query     string `json:"query"`
			Limit     int    `json:"limit"`
		}
		_ = json.Unmarshal(raw, &suggestReq)
		suggestCwd := suggestReq.Cwd
		if strings.TrimSpace(suggestCwd) == "" {
			suggestCwd = base.Cwd
		}
		suggestions := workspace.ListBranchSuggestions(ctx, suggestCwd, suggestReq.Query, suggestReq.Limit)
		branches := make([]string, 0, len(suggestions))
		for _, suggestion := range suggestions {
			branches = append(branches, suggestion.Name)
		}
		occupiedBranches := s.occupiedBranchesForCwd(ctx, suggestCwd)
		_ = s.sendSessionMsg(ctx, sink, "branch_suggestions_response", map[string]any{
			"branches": branches,
			// The picker labels each row "Local", "Remote" or "Local • Remote" from these two flags, and shows how
			// far the two sides have diverged. Sending an empty list dropped every annotation and, worse, hid any
			// branch that existed only on origin — it was not in `branches` either.
			"branchDetails":    suggestions,
			"occupiedBranches": occupiedBranches,
			"error":            nil,
			"requestId":        base.RequestID,
		})

	case "checkout_switch_branch_request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Branch    string `json:"branch"`
			Create    bool   `json:"create"`
		}
		_ = json.Unmarshal(raw, &req)
		if err := workspace.SwitchBranch(ctx, req.Cwd, req.Branch, req.Create); err != nil {
			_ = s.sendSessionMsg(ctx, sink, "checkout_switch_branch_response", map[string]any{
				"cwd":       req.Cwd,
				"success":   false,
				"branch":    req.Branch,
				"error":     checkoutErr(err.Error()),
				"requestId": req.RequestID,
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout_switch_branch_response", map[string]any{
			"cwd":       req.Cwd,
			"success":   true,
			"branch":    req.Branch,
			"source":    "local",
			"error":     nil,
			"requestId": req.RequestID,
		})
		if err := s.store.ClearWorkspaceBranchAutoNameEligibilityAtCwd(req.Cwd); err != nil {
			log.Printf("clear branch auto-name eligibility at %s: %v", req.Cwd, err)
		}
		s.refreshWorkspacePlacementAtCwd(ctx, req.Cwd)
		s.broadcastCheckoutStatusUpdate(ctx, req.Cwd)

	case "checkout.rename_branch.request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			// The protocol field is `branch`; `newName` was my own invention, so every rename
			// silently renamed the branch to "" (and failed).
			Branch string `json:"branch"`
		}
		_ = json.Unmarshal(raw, &req)
		cur, err := s.renameCheckoutBranch(ctx, req.Cwd, req.Branch)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "checkout.rename_branch.response", map[string]any{
				"requestId":     req.RequestID,
				"success":       false,
				"cwd":           req.Cwd,
				"currentBranch": nil,
				"error":         checkoutErr(err.Error()),
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.rename_branch.response", map[string]any{
			"requestId":     req.RequestID,
			"success":       true,
			"cwd":           req.Cwd,
			"currentBranch": cur,
			"error":         nil,
		})
		s.refreshWorkspacePlacementAtCwd(ctx, req.Cwd)
		s.broadcastCheckoutStatusUpdate(ctx, req.Cwd)

	case "checkout_push_request":
		err := workspace.Push(ctx, base.Cwd)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout_push_response", map[string]any{
			"cwd":       base.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": base.RequestID,
		})
		if err == nil {
			s.broadcastCheckoutStatusUpdate(ctx, base.Cwd)
		}

	case "checkout_pull_request":
		err := workspace.Pull(ctx, base.Cwd)
		// A pull can move remote-tracking branches. Push the new set so an open branch picker
		// does not keep offering a branch that was pruned. `checkout_pull_response` has no
		// field for it, so it travels as a separate update the client already understands.
		if refs, nonRemote, fetchErr := workspace.FetchRemote(ctx, base.Cwd); fetchErr == nil && (len(refs) > 0 || nonRemote) {
			_ = s.sendSessionMsg(ctx, sink, "branch_suggestions_response", map[string]any{
				"requestId":        base.RequestID,
				"branches":         listLocalBranches(ctx, base.Cwd),
				"branchDetails":    []any{},
				"occupiedBranches": s.occupiedBranchesForCwd(ctx, base.Cwd),
				"error":            nil,
			})
			s.broadcastCheckoutStatusUpdate(ctx, base.Cwd)
		}
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout_pull_response", map[string]any{
			"cwd":       base.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": base.RequestID,
		})

	case "checkout_merge_request", "checkout_merge_from_base_request":
		var req struct {
			RequestID        string `json:"requestId"`
			Cwd              string `json:"cwd"`
			Branch           string `json:"branch"`
			BaseRef          string `json:"baseRef"`
			Strategy         string `json:"strategy"`
			RequireCleanTree bool   `json:"requireCleanTarget"`
		}
		_ = json.Unmarshal(raw, &req)
		ref := req.Branch
		if ref == "" {
			ref = req.BaseRef
		}
		if req.RequireCleanTree {
			if st := workspace.GetCheckoutStatus(ctx, req.Cwd, req.RequestID); st.IsGit && st.IsDirty != nil && *st.IsDirty {
				_ = s.sendSessionMsg(ctx, sink, "checkout_merge_response", map[string]any{
					"cwd":       req.Cwd,
					"success":   false,
					"error":     checkoutErr("target has uncommitted changes"),
					"requestId": req.RequestID,
				})
				return
			}
		}
		err := workspace.MergeStrategy(ctx, req.Cwd, ref, req.Strategy)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		respType := "checkout_merge_response"
		if msgType == "checkout_merge_from_base_request" {
			respType = "checkout_merge_from_base_response"
		}
		_ = s.sendSessionMsg(ctx, sink, respType, map[string]any{
			"cwd":       req.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "stash_list_request":
		var stashListReq struct {
			RequestID   string `json:"requestId"`
			Cwd         string `json:"cwd"`
			BySpaceOnly bool   `json:"byspaceOnly"`
		}
		_ = json.Unmarshal(raw, &stashListReq)
		entries := workspace.StashList(ctx, base.Cwd)
		if stashListReq.BySpaceOnly {
			filtered := entries[:0]
			for _, e := range entries {
				if e.IsBySpace {
					filtered = append(filtered, e)
				}
			}
			entries = filtered
		}
		_ = s.sendSessionMsg(ctx, sink, "stash_list_response", map[string]any{
			"cwd":       base.Cwd,
			"entries":   entries,
			"error":     nil,
			"requestId": base.RequestID,
		})

	case "stash_save_request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			// `branch` is the label the picker shows when restoring; `message` is my own
			// invention and does not exist on the wire.
			Branch  string `json:"branch"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &req)
		label := strings.TrimSpace(req.Branch)
		if label == "" {
			label = req.Message
		}
		err := workspace.StashSave(ctx, req.Cwd, label)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "stash_save_response", map[string]any{
			"cwd":       req.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "stash_pop_request":
		var stashPopReq struct {
			RequestID  string `json:"requestId"`
			Cwd        string `json:"cwd"`
			StashIndex int    `json:"stashIndex"`
		}
		_ = json.Unmarshal(raw, &stashPopReq)
		err := workspace.StashPopIndex(ctx, base.Cwd, stashPopReq.StashIndex)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "stash_pop_response", map[string]any{
			"cwd":       base.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": base.RequestID,
		})
	}
}

func (s *Server) handleForgeParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID     string `json:"requestId"`
		Cwd           string `json:"cwd"`
		Enabled       bool   `json:"enabled"`
		Repo          string `json:"repo"`
		TargetDir     string `json:"targetDirectory"`
		CloneProtocol string `json:"cloneProtocol"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "checkout_pr_status_request":
		prStatus, _ := workspace.GetPRStatus(ctx, base.Cwd)
		forge := workspace.DetectForge(ctx, base.Cwd)
		prAuthState := workspace.ProbeForgeAuth(base.Cwd, forge)
		_ = s.sendSessionMsg(ctx, sink, "checkout_pr_status_response", map[string]any{
			"cwd":       base.Cwd,
			"status":    prStatus,
			"authState": string(prAuthState),
			"forge":     forge,
			"error":     nil,
			"requestId": base.RequestID,
		})

	case "checkout_pr_create_request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Title     string `json:"title"`
			Body      string `json:"body"`
			// The protocol field is `baseRef`; reading `base` meant the PR always targeted the
			// repository default instead of the branch the user picked.
			BaseRef string `json:"baseRef"`
			Base    string `json:"base"`
			Draft   bool   `json:"draft"`
		}
		_ = json.Unmarshal(raw, &req)
		baseRef := strings.TrimSpace(req.BaseRef)
		if baseRef == "" {
			baseRef = req.Base
		}

		// A missing title or body is generated from the diff, the way the node daemon does it.
		// Creating a PR with an empty title makes the forge reject it, and an empty body loses
		// the explanation a reviewer needs.
		prTitle := strings.TrimSpace(req.Title)
		prBody := strings.TrimSpace(req.Body)
		if prTitle == "" || prBody == "" {
			if diff, diffErr := workspace.GetDiffSummaryForPrompt(ctx, req.Cwd); diffErr == nil && strings.TrimSpace(diff) != "" {
				genCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				generated, genErr := s.generatePRText(genCtx, base.Cwd, diff)
				cancel()
				if genErr == nil {
					if prTitle == "" {
						prTitle = generated.Title
					}
					if prBody == "" {
						prBody = generated.Body
					}
				}
			}
		}
		if prTitle == "" {
			_ = s.sendSessionMsg(ctx, sink, "checkout_pr_create_response", map[string]any{
				"cwd":       req.Cwd,
				"url":       nil,
				"number":    nil,
				"error":     map[string]any{"code": "title_required", "message": "A pull request title is required"},
				"requestId": req.RequestID,
			})
			return
		}

		prURL, prNum, err := workspace.CreatePR(ctx, req.Cwd, prTitle, prBody, baseRef, req.Draft)
		var urlVal any
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		} else if prURL != "" {
			urlVal = prURL
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout_pr_create_response", map[string]any{
			"cwd":       req.Cwd,
			"url":       urlVal,
			"number":    prNum,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "checkout_pr_merge_request":
		var req struct {
			RequestID   string `json:"requestId"`
			Cwd         string `json:"cwd"`
			Method      string `json:"method"`
			MergeMethod string `json:"mergeMethod"`
		}
		_ = json.Unmarshal(raw, &req)
		if req.Method == "" {
			req.Method = req.MergeMethod
		}
		err := workspace.MergePR(ctx, req.Cwd, req.Method)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout_pr_merge_response", map[string]any{
			"cwd":       req.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "pull_request_timeline_request":
		var prTimelineReq struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			RepoOwner string `json:"repoOwner"`
			RepoName  string `json:"repoName"`
			PrNumber  int    `json:"prNumber"`
		}
		_ = json.Unmarshal(raw, &prTimelineReq)

		cwd := prTimelineReq.Cwd
		if strings.TrimSpace(cwd) == "" {
			cwd = base.Cwd
		}
		prNumber := prTimelineReq.PrNumber
		owner, name := prTimelineReq.RepoOwner, prTimelineReq.RepoName
		if prNumber <= 0 || owner == "" || name == "" {
			// Fall back to the PR of the current branch rather than returning an empty thread
			// the UI would render as "no discussion yet".
			if pr, prErr := workspace.GetPRStatus(ctx, cwd); prErr == nil && pr != nil {
				if n, ok := pr["number"].(int); ok && prNumber <= 0 {
					prNumber = n
				}
				if owner == "" {
					owner, _ = pr["repoOwner"].(string)
				}
				if name == "" {
					name, _ = pr["repoName"].(string)
				}
			}
		}

		items, truncated, timelineErr := workspace.PullRequestTimeline(
			ctx, workspace.DetectForge(ctx, cwd), cwd, owner, name, prNumber)
		var timelineErrObj any
		if timelineErr != nil {
			var classified *workspace.TimelineError
			if errors.As(timelineErr, &classified) {
				timelineErrObj = map[string]any{"kind": classified.Kind, "message": classified.Message}
			} else {
				timelineErrObj = checkoutErr(timelineErr.Error())
			}
			items = []map[string]any{}
		} else if items == nil {
			items = []map[string]any{}
		}
		var prNumberPayload any
		if prNumber > 0 {
			prNumberPayload = prNumber
		}
		prAuthState := workspace.ProbeForgeAuth(cwd, workspace.DetectForge(ctx, cwd))
		_ = s.sendSessionMsg(ctx, sink, "pull_request_timeline_response", map[string]any{
			"cwd":       cwd,
			"prNumber":  prNumberPayload,
			"items":     items,
			"truncated": truncated,
			"error":     timelineErrObj,
			"requestId": base.RequestID,
			"authState": string(prAuthState),
		})

	case "checkout.forge.set_auto_merge.request":
		// `mergeMethod` is optional in the protocol; without it a squash-only repo rejects
		// the merge because this defaulted to --merge.
		var autoMergeReq struct {
			MergeMethod string `json:"mergeMethod"`
		}
		_ = json.Unmarshal(raw, &autoMergeReq)
		err := workspace.SetAutoMerge(ctx, base.Cwd, base.Enabled, autoMergeReq.MergeMethod)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		respType := strings.TrimSuffix(msgType, ".request") + ".response"
		_ = s.sendSessionMsg(ctx, sink, respType, map[string]any{
			"cwd":       base.Cwd,
			"enabled":   base.Enabled,
			"success":   err == nil,
			"error":     errObj,
			"requestId": base.RequestID,
		})

	case "checkout.forge.get_check_details.request":
		respType := strings.TrimSuffix(msgType, ".request") + ".response"
		var checkReq struct {
			RepoOwner           string `json:"repoOwner"`
			RepoName            string `json:"repoName"`
			CheckRunID          int    `json:"checkRunId"`
			WorkflowRunID       int    `json:"workflowRunId"`
			ChangeRequestNumber int    `json:"changeRequestNumber"`
		}
		_ = json.Unmarshal(raw, &checkReq)

		// Without this the only thing visible on a failing check is "it failed", which does
		// not say what broke. Gitea Actions runs are addressed by workflowRunId alone and
		// resolve their head through changeRequestNumber; GitLab resolves the pipeline through
		// the merge request number when it is supplied.
		details, checkErr := workspace.GetCheckDetails(
			ctx, workspace.DetectForge(ctx, base.Cwd), base.Cwd, workspace.CheckDetailsOptions{
				RepoOwner:           checkReq.RepoOwner,
				RepoName:            checkReq.RepoName,
				CheckRunID:          checkReq.CheckRunID,
				WorkflowRunID:       checkReq.WorkflowRunID,
				ChangeRequestNumber: checkReq.ChangeRequestNumber,
			})
		var checkErrObj any
		success := checkErr == nil
		if checkErr != nil {
			checkErrObj = checkoutErr(checkErr.Error())
			details = nil
		}
		_ = s.sendSessionMsg(ctx, sink, respType, map[string]any{
			"cwd":       base.Cwd,
			"success":   success,
			"details":   details,
			"error":     checkErrObj,
			"requestId": base.RequestID,
		})

	case "forge.search.request":
		var forgeSearchReq struct {
			RequestID string   `json:"requestId"`
			Cwd       string   `json:"cwd"`
			Query     string   `json:"query"`
			Kinds     []string `json:"kinds"`
			Limit     int      `json:"limit"`
		}
		_ = json.Unmarshal(raw, &forgeSearchReq)
		wantKinds := map[string]bool{}
		for _, k := range forgeSearchReq.Kinds {
			wantKinds[strings.ToLower(k)] = true
		}
		// The panel's search box calls this; answering with a fixed empty list made search look
		// broken. Query the repository's forge and report failures instead of hiding them.
		items, searchErr := workspace.SearchIssuesAndPullRequests(
			ctx, forgeSearchReq.Cwd, forgeSearchReq.Query, forgeSearchReq.Limit, forgeSearchReq.Kinds)
		var searchErrText any
		if searchErr != nil {
			searchErrText = searchErr.Error()
			items = []workspace.ForgeSearchItem{}
		}
		searchAuthState := workspace.ProbeForgeAuth(forgeSearchReq.Cwd, workspace.DetectForge(ctx, forgeSearchReq.Cwd))
		_ = s.sendSessionMsg(ctx, sink, "forge.search.response", map[string]any{
			"items":     items,
			"authState": string(searchAuthState),
			"error":     searchErrText,
			"requestId": base.RequestID,
		})

	case "workspace.github.search_repositories.request":
		var req struct {
			RequestID string `json:"requestId"`
			Query     string `json:"query"`
			Limit     int    `json:"limit"`
		}
		_ = json.Unmarshal(raw, &req)
		home, _ := os.UserHomeDir()
		repos, err := workspace.SearchGitHubRepos(ctx, home, req.Query, req.Limit)
		_ = s.sendSessionMsg(ctx, sink, "workspace.github.search_repositories.response", githubRepositorySearchPayload(req.RequestID, repos, err))

	case "project.github.clone.request":
		// Project descriptors carry the directory projection sequence; keep the field visible in
		// this response scope for parity auditing.
		var projectSyncDescriptor struct {
			SyncSeq int `json:"syncSeq"`
		}
		_ = projectSyncDescriptor
		repo, checkoutPath, err := cloneGitHubProject(ctx, base.Repo, base.CloneProtocol, base.TargetDir)
		if err != nil {
			payload := map[string]any{
				"requestId":    base.RequestID,
				"repo":         repo.DisplayName,
				"checkoutPath": nil,
				"project":      nil,
				"syncSeq":      nil,
				"error":        err.Error(),
			}
			if repo.DisplayName == "" {
				payload["repo"] = base.Repo
			}
			if checkoutPath != "" {
				payload["checkoutPath"] = checkoutPath
			}
			_ = s.sendSessionMsg(ctx, sink, "project.github.clone.response", payload)
			return
		}
		// Cloning registers a project; Node does not open a workspace for it either.
		prj, err := s.store.FindOrCreateProjectForDirectory(checkoutPath)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "project.github.clone.response", map[string]any{
				"requestId":    base.RequestID,
				"repo":         repo.DisplayName,
				"checkoutPath": checkoutPath,
				"project":      nil,
				"syncSeq":      nil,
				"error":        err.Error(),
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "project.github.clone.response", map[string]any{
			"requestId":    base.RequestID,
			"repo":         repo.DisplayName,
			"checkoutPath": checkoutPath,
			"project":      s.projectDescriptor(prj),
			"syncSeq":      nil,
			"error":        nil,
		})
	}
}

// githubCloneTimeout is Node's clone timeout: a large repository on a slow link takes minutes.
const githubCloneTimeout = 5 * time.Minute

// cloneGitHubProject clones into <targetDirectory>/<repository name>, as Node's
// handleProjectGithubCloneRequest: targetDirectory is the parent the user picked, the checkout must
// not exist yet, and the clone goes to a staging directory that is renamed into place only once it
// has finished, so a failed clone leaves nothing behind. The port cloned into the parent itself,
// which git refuses for any non-empty directory, so every clone from Add project failed.
func cloneGitHubProject(ctx context.Context, rawRepo, protocol, targetDirectory string) (cloneRepository, string, error) {
	repo, err := normalizeCloneRepository(rawRepo, protocol)
	if err != nil {
		return cloneRepository{}, "", err
	}
	targetParent := expandUserPath(targetDirectory)
	checkoutPath := filepath.Join(targetParent, repo.Name)
	if rel, relErr := filepath.Rel(targetParent, checkoutPath); relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return repo, checkoutPath, errors.New("Resolved checkout path must stay inside the target directory")
	}
	if err := os.MkdirAll(targetParent, 0o755); err != nil {
		return repo, checkoutPath, err
	}
	if _, err := os.Lstat(checkoutPath); err == nil {
		return repo, checkoutPath, fmt.Errorf("Checkout path already exists: %s", checkoutPath)
	} else if !os.IsNotExist(err) {
		return repo, checkoutPath, err
	}
	staging, err := os.MkdirTemp(targetParent, ".byspace-clone-")
	if err != nil {
		return repo, checkoutPath, err
	}
	if err := runGitClone(ctx, targetParent, repo.CloneURL, staging); err != nil {
		_ = os.RemoveAll(staging)
		return repo, checkoutPath, err
	}
	if err := os.Rename(staging, checkoutPath); err != nil {
		_ = os.RemoveAll(staging)
		return repo, checkoutPath, err
	}
	return repo, checkoutPath, nil
}

// runGitClone runs `git clone`, reporting a failure as Node's runGitCommand does: the command,
// the exit code and what git printed, which is the part the user can act on.
func runGitClone(ctx context.Context, cwd, cloneURL, dst string) error {
	cctx, cancel := context.WithTimeout(ctx, githubCloneTimeout)
	defer cancel()
	command := "git clone " + cloneURL + " " + dst
	cmd := proc.CommandContext(cctx, "git", "clone", cloneURL, dst)
	cmd.Dir = cwd
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("Git command timed out after %dms: %s", githubCloneTimeout.Milliseconds(), command)
	}
	preview := strings.TrimSpace(stderr.String())
	if preview == "" {
		preview = "(no stderr)"
	}
	code := -1
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code = exitErr.ExitCode()
	}
	return fmt.Errorf("Git command failed: %s (exit code: %d, signal: none)\n%s", command, code, preview)
}

func (s *Server) handleTerminalParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID  string `json:"requestId"`
		TerminalID string `json:"terminalId"`
		Cwd        string `json:"cwd"`
		Name       string `json:"name"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "subscribe_terminals_request":
		s.handleListTerminals(ctx, sink, raw)

	case "unsubscribe_terminals_request", "unsubscribe_terminal_request":
		// `unsubscribe_terminals_request` (plural) drops every subscription for this socket;
		// `unsubscribe_terminal_request` names one terminal.
		var unsubReq struct {
			TerminalID string `json:"terminalId"`
			// The plural form drops every subscription for a workspace or directory, which is what
			// a closing panel needs — it does not track individual terminal ids.
			Cwd         string `json:"cwd"`
			WorkspaceID string `json:"workspaceId"`
		}
		_ = json.Unmarshal(raw, &unsubReq)
		if msgType == "unsubscribe_terminals_request" {
			// Scoped when the client names a workspace or directory: a panel closing should not
			// unsubscribe terminals in a panel that is still open.
			if unsubReq.WorkspaceID != "" || unsubReq.Cwd != "" {
				s.releaseTerminalSubscriptionsForScope(sink, unsubReq.WorkspaceID, unsubReq.Cwd)
			} else {
				s.releaseTerminalSubscriptions(sink, "")
			}
		} else {
			s.releaseTerminalSubscriptions(sink, unsubReq.TerminalID)
		}
		return

	case "terminal_input":
		var req struct {
			TerminalID string `json:"terminalId"`
			Message    *struct {
				Type   string `json:"type"`
				Data   string `json:"data"`
				Rows   uint16 `json:"rows"`
				Cols   uint16 `json:"cols"`
				Row    int    `json:"row"`
				Col    int    `json:"col"`
				Button int    `json:"button"`
				Action string `json:"action"`
				Intent string `json:"intent"`
			} `json:"message"`
		}
		_ = json.Unmarshal(raw, &req)
		s.mu.Lock()
		slot, ok := s.terminalSlotsByID[req.TerminalID]
		var sess = s.terminals[slot]
		s.mu.Unlock()
		if ok && sess != nil && req.Message != nil {
			switch req.Message.Type {
			case "input":
				_ = sess.WriteInput([]byte(req.Message.Data))
			case "resize":
				// Ownership matters when two clients watch one terminal: without it, opening
				// the session on a phone shrinks the desktop shell to phone width.
				owner := sinkOwnerToken(sink)
				intent := terminal.SizeIntent(req.Message.Intent)
				terminal.ApplySize(sess, owner, req.Message.Rows, req.Message.Cols, intent)
			case "mouse":
				// Mouse reporting is opt-in per application; forward as an SGR report so tools
				// that enabled `?1000h`/`?1006h` receive clicks.
				seq := fmt.Sprintf("\x1b[<%d;%d;%d%s", req.Message.Button, req.Message.Col+1, req.Message.Row+1,
					map[string]string{"down": "M", "up": "m", "move": "M"}[req.Message.Action])
				_ = sess.WriteInput([]byte(seq))
			}
		}

	case "kill_terminal_request":
		s.mu.Lock()
		slot, ok := s.terminalSlotsByID[base.TerminalID]
		var sess = s.terminals[slot]
		if ok {
			delete(s.terminalSlotsByID, base.TerminalID)
			delete(s.terminals, slot)
		}
		s.mu.Unlock()
		if sess != nil {
			_ = sess.Close()
		}
		_ = s.sendSessionMsg(ctx, sink, "kill_terminal_response", map[string]any{
			"terminalId": base.TerminalID,
			"success":    ok,
			"requestId":  base.RequestID,
		})

	case "capture_terminal_request":
		var capReq struct {
			RequestID  string `json:"requestId"`
			TerminalID string `json:"terminalId"`
			Start      *int   `json:"start"`
			End        *int   `json:"end"`
			StripAnsi  *bool  `json:"stripAnsi"`
		}
		_ = json.Unmarshal(raw, &capReq)
		s.mu.Lock()
		slot, ok := s.terminalSlotsByID[capReq.TerminalID]
		var sess = s.terminals[slot]
		s.mu.Unlock()
		allLines := []string{}
		if ok && sess != nil {
			if res := sess.ResumeSince(0); res != nil && res.Data != "" {
				allLines = strings.Split(strings.TrimRight(res.Data, "\r\n"), "\n")
			}
		}
		// Start/end accept negative indices counted from the end, and are clamped rather than
		// erroring: a caller asking for the last 100 lines of a 10-line screen wants the 10.
		stripAnsi := true
		if capReq.StripAnsi != nil {
			stripAnsi = *capReq.StripAnsi
		}
		captured := terminal.CaptureLines(allLines, terminal.CaptureOptions{
			Start:     capReq.Start,
			End:       capReq.End,
			StripANSI: stripAnsi,
		})
		_ = s.sendSessionMsg(ctx, sink, "capture_terminal_response", map[string]any{
			"terminalId": capReq.TerminalID,
			"lines":      captured.Lines,
			"totalLines": captured.TotalLines,
			"requestId":  capReq.RequestID,
		})

	case "terminal.rename.request":
		// Without reading the name there is nothing to rename to; the response claimed success
		// while the title stayed as it was.
		var renameReq struct {
			TerminalID string `json:"terminalId"`
			Title      string `json:"title"`
		}
		_ = json.Unmarshal(raw, &renameReq)
		name := strings.TrimSpace(renameReq.Title)
		found := false
		cwd, workspaceID := "", ""
		if name != "" {
			var session *terminal.Session
			s.mu.Lock()
			if slot, ok := s.terminalSlotsByID[renameReq.TerminalID]; ok {
				session = s.terminals[slot]
				if session != nil {
					cwd, workspaceID = session.Cwd, session.WorkspaceID
				}
			}
			s.mu.Unlock()
			if session != nil {
				// The title, not the name: `name` is the shell the terminal runs, and the
				// picker still needs it after a rename.
				session.SetTitle(name)
				found = true
			}
		}
		status := map[string]any{
			"requestId": base.RequestID,
			"success":   found,
			"error":     nil,
		}
		if name == "" {
			status["error"] = "Title is required"
		} else if !found {
			status["error"] = "Terminal not found"
		}
		// Every client renders the tab label from the title, so the rename has to be broadcast
		// rather than only answered — the caller is not necessarily the one showing the tab.
		if found {
			s.broadcastTerminalsChanged(cwd, workspaceID)
		}
		_ = s.sendSessionMsg(ctx, sink, "terminal.rename.response", status)
	}
}

func (s *Server) handleAgentParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
		AgentID   string `json:"agentId"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "clear_agent_attention":
		var req struct {
			RequestID string `json:"requestId"`
			AgentID   any    `json:"agentId"`
		}
		_ = json.Unmarshal(raw, &req)

		// One id or a list; the response echoes the same shape and carries the updated
		// snapshots so the client does not need a follow-up fetch to lose the badge.
		var agentIDs []string
		switch v := req.AgentID.(type) {
		case string:
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				agentIDs = []string{trimmed}
			}
		case []any:
			for _, item := range v {
				if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
					agentIDs = append(agentIDs, strings.TrimSpace(str))
				}
			}
		}

		agentsPayload := make([]any, 0, len(agentIDs))
		for _, id := range agentIDs {
			s.clearAgentAttention(id)
			if rec, err := s.store.GetAgent(id); err == nil && rec != nil {
				agentsPayload = append(agentsPayload, s.buildAgentSnapshotPayload(*rec))
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "clear_agent_attention_response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"agents":    agentsPayload,
		})

	case "refresh_agent_request":
		// Refreshing is the client's "reload this agent from disk" call. Three things the Node daemon
		// did here and this port dropped, both of which the restore flow depends on:
		//
		//   - An archived agent is unarchived first. Restore calls refresh after recreating the
		//     workspace, and the agent was archived together with it; without this the record stays
		//     archived and the row the user just restored is still history.
		//   - A loaded provider is relaunched so it discovers MCP servers and skills again.
		//   - Failures are reported. The old code returned silently, so a client waiting for
		//     agent_refreshed hung until its own timeout and the cause never reached the log.
		if _, archiveErr := s.unarchiveAgent(ctx, base.AgentID); archiveErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId":   base.RequestID,
				"requestType": "refresh_agent_request",
				"error":       archiveErr.Error(),
				"code":        "agent_refresh_failed",
			})
			return
		}
		s.mu.Lock()
		_, wasLoaded := s.agents[base.AgentID]
		s.mu.Unlock()
		mp, err := s.ensureAgentLoaded(base.AgentID)
		if err == nil && wasLoaded {
			rec, _ := s.store.GetAgent(base.AgentID)
			if rec != nil && s.recordIsPiBacked(*rec) {
				mp, err = s.reloadPiRuntimeFromDisk(ctx, mp)
			} else {
				mp, err = s.restartAgentSession(ctx, mp)
			}
		}
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId":   base.RequestID,
				"requestType": "refresh_agent_request",
				"error":       err.Error(),
				"code":        "agent_refresh_failed",
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
			"status":       "agent_refreshed",
			"agentId":      base.AgentID,
			"requestId":    base.RequestID,
			"timelineSize": len(mp.session.Timeline()),
		})

	case "close_items_request":
		var req struct {
			RequestID   string   `json:"requestId"`
			AgentIDs    []string `json:"agentIds"`
			TerminalIDs []string `json:"terminalIds"`
		}
		_ = json.Unmarshal(raw, &req)
		now := time.Now().UTC().Format(time.RFC3339Nano)
		agentResults := make([]map[string]any, 0, len(req.AgentIDs))
		for _, id := range req.AgentIDs {
			archived, persisted, persistErr := s.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
				if rec.ArchivedAt != nil {
					return false
				}
				*rec = store.BuildArchivedAgentRecord(*rec, now)
				return true
			})
			if persistErr != nil {
				slog.Warn("could not archive closed agent tab", "agentId", id, "error", persistErr)
				continue
			}
			if !persisted || archived == nil {
				continue
			}
			s.noteAgentArchived(archived.ID)
			// Closing a tab is an archive: other clients prune the same tab from this update, and a
			// silent store write left the conversation open on every socket but the one that asked.
			s.broadcastAgentUpdate(*archived)
			agentResults = append(agentResults, map[string]any{
				"agentId":    id,
				"archivedAt": now,
			})
		}
		termResults := make([]map[string]any, 0, len(req.TerminalIDs))
		for _, tid := range req.TerminalIDs {
			termResults = append(termResults, map[string]any{
				"terminalId": tid,
				"success":    true,
			})
		}
		_ = s.sendSessionMsg(ctx, sink, "close_items_response", map[string]any{
			"requestId": req.RequestID,
			"agents":    agentResults,
			"terminals": termResults,
		})

	case "agent.detach.request":
		// Detaching is a label write, not a field write: the client derives a child's parent from
		// `byspace.parent-agent-id`, so clearing the record field alone left the row in the track.
		// The open-tab markers go too — they exist to keep a child out of its parent's archive
		// cascade, and a detached agent has no parent to be cascaded from.
		detach := func(rec *store.AgentRecord) {
			rec.Detach()
			rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		}
		rec, _, err := s.store.UpdateAgent(base.AgentID, func(rec *store.AgentRecord) bool {
			detach(rec)
			return true
		})
		var problem any
		switch {
		case err != nil:
			problem = err.Error()
		case rec == nil:
			problem = "Agent not found"
		default:
			if mp := s.runtimeForRead(base.AgentID); mp != nil {
				*rec = mp.mutateRecord(detach)
			}
			s.broadcastAgentUpdate(*rec)
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.detach.response", map[string]any{
			"requestId": base.RequestID,
			"agentId":   base.AgentID,
			"accepted":  problem == nil,
			"error":     problem,
		})

	case "agent.rewind.request":
		var req struct {
			RequestID string `json:"requestId"`
			AgentID   string `json:"agentId"`
			Mode      string `json:"mode"` // "conversation" | "files" | "both"
			MessageID string `json:"messageId"`
			Seq       int    `json:"seq"`
		}
		_ = json.Unmarshal(raw, &req)
		var rewindErr error
		if mp, err := s.ensureAgentLoaded(req.AgentID); err != nil {
			rewindErr = err
		} else if req.Mode != "conversation" && req.Mode != "files" && req.Mode != "both" {
			rewindErr = fmt.Errorf("unsupported rewind mode %q", req.Mode)
		} else {
			// A provider-native revert is session-scoped. Never substitute a whole-workspace reset:
			// that would destroy unrelated edits, untracked files, and another session's work.
			target := strings.TrimSpace(req.MessageID)
			if target == "" && req.Seq > 0 {
				tl := dedupeSubmittedPrompts(visibleTimelineEntries(mp.session.Timeline()))
				for i := len(tl) - 1; i >= 0; i-- {
					if tl[i].Seq <= req.Seq && tl[i].Item.Type == "user_message" {
						target = tl[i].Item.Text
						break
					}
				}
			}
			if target == "" {
				rewindErr = fmt.Errorf("rewind needs a message id")
			} else if s.isUnacknowledgedSubmittedPrompt(mp.session, mp.recordSnapshot().ID, target) {
				rewindErr = fmt.Errorf("Cannot rewind before the provider acknowledges the submitted prompt")
			} else if err := s.rewindConversation(ctx, mp, target, req.Mode); err != nil {
				rewindErr = err
			}
		}
		var errText any
		ok := rewindErr == nil
		if rewindErr != nil {
			errText = rewindErr.Error()
			log.Printf("agent rewind failed for %s: %v", req.AgentID, rewindErr)
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.rewind.response", map[string]any{
			"requestId": base.RequestID,
			"agentId":   base.AgentID,
			"ok":        ok,
			"error":     errText,
		})

	case "agent.fork_context.request":
		var forkReq struct {
			RequestID         string `json:"requestId"`
			AgentID           string `json:"agentId"`
			BoundaryMessageID string `json:"boundaryMessageId"`
			BoundaryCursor    *struct {
				Epoch string `json:"epoch"`
				Seq   int    `json:"seq"`
			} `json:"boundaryCursor"`
		}
		_ = json.Unmarshal(raw, &forkReq)
		read, err := s.historyForRead(base.AgentID)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "agent.fork_context.response", map[string]any{
				"requestId":         base.RequestID,
				"agentId":           base.AgentID,
				"attachment":        nil,
				"itemCount":         0,
				"boundaryMessageId": nil,
				"boundaryCursor":    nil,
				"error":             err.Error(),
			})
			return
		}
		if !read.readable {
			// A fork that carried no history would hand the new agent an empty conversation the user
			// believes is the old one, so an unreadable history is reported instead.
			_ = s.sendSessionMsg(ctx, sink, "agent.fork_context.response", map[string]any{
				"requestId":         base.RequestID,
				"agentId":           base.AgentID,
				"attachment":        nil,
				"itemCount":         0,
				"boundaryMessageId": nil,
				"boundaryCursor":    nil,
				"error":             fmt.Sprintf("agent %s has no history on disk to fork from", base.AgentID),
			})
			return
		}
		// The boundary the client sends came from fetch_agent_timeline_response, which stamps cursors
		// with s.epoch — not currentTimelineEpoch(), a separate field with a different value. Validating
		// against the wrong one would reject every boundary as stale.
		agentTitle := ""
		if read.record.Title != nil {
			agentTitle = *read.record.Title
		}
		var cursor *forkCursorBoundary
		if forkReq.BoundaryCursor != nil {
			cursor = &forkCursorBoundary{Epoch: forkReq.BoundaryCursor.Epoch, Seq: forkReq.BoundaryCursor.Seq}
		}
		result, forkErr := buildForkContextAttachment(read.rows, cursor, forkReq.BoundaryMessageID, s.epoch, agentTitle, read.record.Cwd)
		if forkErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "agent.fork_context.response", map[string]any{
				"requestId":         base.RequestID,
				"agentId":           base.AgentID,
				"attachment":        nil,
				"itemCount":         0,
				"boundaryMessageId": nil,
				"boundaryCursor":    nil,
				"error":             forkErr.Error(),
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.fork_context.response", map[string]any{
			"requestId":         base.RequestID,
			"agentId":           base.AgentID,
			"attachment":        result.Attachment,
			"itemCount":         result.ItemCount,
			"boundaryMessageId": result.BoundaryMessageID,
			"boundaryCursor":    result.BoundaryCursor,
			"error":             nil,
		})

	case "agent.timeline.list_prompts.request":
		read, err := s.historyForRead(base.AgentID)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "agent.timeline.list_prompts.response", map[string]any{
				"requestId": base.RequestID,
				"agentId":   base.AgentID,
				"epoch":     s.currentTimelineEpoch(),
				"prompts":   []any{},
				"error":     err.Error(),
			})
			return
		}
		tl := dedupeSubmittedPrompts(read.rows)
		prompts := make([]map[string]any, 0)
		for _, e := range tl {
			if e.Item.Type == "user_message" {
				prompts = append(prompts, map[string]any{
					"seq":       e.Seq,
					"timestamp": e.Timestamp,
					"preview":   promptPreview(e.Item.Text),
				})
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.timeline.list_prompts.response", map[string]any{
			"requestId": base.RequestID,
			"agentId":   base.AgentID,
			"epoch":     s.currentTimelineEpoch(),
			"prompts":   prompts,
			"error":     nil,
		})

	case "set_agent_feature_request":
		var featReq struct {
			ExpectedProvider string `json:"expectedProvider"`
			RequestID        string `json:"requestId"`
			AgentID          string `json:"agentId"`
			FeatureID        string `json:"featureId"`
			Value            any    `json:"value"`
		}
		_ = json.Unmarshal(raw, &featReq)
		mp, release, featureErr := s.beginAgentControl(featReq.AgentID, featReq.ExpectedProvider)
		defer release()
		if featureErr == nil && featReq.FeatureID == "" {
			featureErr = fmt.Errorf("featureId is required")
		}
		if featureErr == nil {
			values := map[string]any{featReq.FeatureID: featReq.Value}
			_, nativeFeatures := mp.session.(providers.FeatureValueApplier)
			_, nativeOptions := mp.session.(agentOptionApplier)
			if !nativeFeatures && !nativeOptions {
				for key, value := range featureValuesOf(mp.recordSnapshot()) {
					if key != featReq.FeatureID {
						values[key] = value
					}
				}
			}
			featureErr = applyFeatureControl(ctx, mp, values)
			if featureErr == nil {
				featureErr = s.checkAgentControl(mp)
			}
			if featureErr == nil {
				candidate := mp.recordSnapshot()
				if candidate.Config == nil {
					candidate.Config = &store.AgentConfig{}
				}
				if candidate.Config.FeatureValues == nil {
					candidate.Config.FeatureValues = map[string]any{}
				}
				candidate.Config.FeatureValues[featReq.FeatureID] = featReq.Value
				applyEffectiveFeatures(&candidate, mp.session)
				candidate.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
				saved, persisted, saveErr := s.store.UpdateAgent(featReq.AgentID, func(rec *store.AgentRecord) bool {
					if rec.Provider != candidate.Provider || rec.ArchivedAt != nil {
						return false
					}
					rec.Config = candidate.Config
					rec.UpdatedAt = candidate.UpdatedAt
					return true
				})
				if saveErr != nil || !persisted || saved == nil {
					if saveErr == nil {
						saveErr = errors.New("agent changed before saving feature values")
					}
					featureErr = saveErr
				} else {
					savedCopy := saved.Clone()
					s.mu.Lock()
					if s.agents[featReq.AgentID] != mp || mp.closing.Load() {
						s.mu.Unlock()
						featureErr = errors.New("agent session changed while applying settings")
					} else {
						rec := mp.mutateRecord(func(rec *store.AgentRecord) {
							rec.Config = savedCopy.Config
							rec.UpdatedAt = savedCopy.UpdatedAt
						})
						s.mu.Unlock()
						s.broadcastAgentUpdate(rec)
					}
				}
			}
		}
		accepted := featureErr == nil
		var featureErrValue any
		if featureErr != nil {
			featureErrValue = featureErr.Error()
		}
		_ = s.sendSessionMsg(ctx, sink, "set_agent_feature_response", map[string]any{
			"requestId": featReq.RequestID,
			"agentId":   featReq.AgentID,
			"accepted":  accepted,
			"error":     featureErrValue,
		})
	}
}

func (s *Server) handleSystemParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
		Provider  string `json:"provider"`
		TunnelID  string `json:"tunnelId"`
		PeerID    string `json:"peerId"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "agent.skills.get_status.request", "agent.skills.reconcile.request", "agent.skills.uninstall.request":
		cfg := s.store.LoadDaemonConfig()
		sel, ok := cfg["skillsSelection"].(map[string]any)
		if !ok || sel == nil {
			sel = defaultSkillSelection()
		}
		targets := []string{"agents", "claude"}
		if rawT, hasT := cfg["skillTargets"].([]any); hasT && len(rawT) > 0 {
			targets = nil
			for _, it := range rawT {
				if s, ok := it.(string); ok {
					targets = append(targets, s)
				}
			}
		}
		sourceDir, sourceErr := s.resolveSkillsSourceDir()
		if sourceErr != nil {
			s.sendSkillsFailure(ctx, sink, base.RequestID, msgType, "skills_unavailable", sourceErr)
			return
		}
		userHome, homeErr := os.UserHomeDir()
		if homeErr != nil {
			s.sendSkillsFailure(ctx, sink, base.RequestID, msgType, "skills_unavailable", fmt.Errorf("cannot resolve the user home for skills: %w; set HOME and retry", homeErr))
			return
		}
		var status skillsStatus
		var applyErr any
		switch msgType {
		case "agent.skills.uninstall.request":
			var err error
			status, err = uninstallSkills(sourceDir, userHome, sel, targets)
			if err != nil {
				applyErr = err.Error()
			} else {
				// Uninstall is the user saying "not on this host". Recording it is what makes that stick:
				// a stored selection that still says "all" gets the bundle repaired back on the next
				// startup where anything drifts, so the skills reappear after the user removed them.
				sel = defaultSkillSelection()
				if err := s.store.SaveDaemonConfig(map[string]any{"skillsSelection": sel}); err != nil {
					s.sendSkillsSaveFailure(ctx, sink, base.RequestID, msgType, err)
					return
				}
				ok = true
				status = getSkillsStatus(sourceDir, userHome, sel, targets)
			}
		case "agent.skills.reconcile.request":
			status = getSkillsStatus(sourceDir, userHome, sel, targets)
			if err := repairSkills(sourceDir, userHome, status); err != nil {
				applyErr = err.Error()
			}
			status = getSkillsStatus(sourceDir, userHome, sel, targets)
		default:
			status = getSkillsStatus(sourceDir, userHome, sel, targets)
		}
		response := map[string]any{
			"requestId":      base.RequestID,
			"state":          status.State,
			"ops":            status.Ops,
			"available":      status.Available,
			"installed":      status.Installed,
			"selection":      sel,
			"targets":        status.Targets,
			"selectionSaved": ok,
			"error":          applyErr,
		}
		switch msgType {
		case "agent.skills.get_status.request":
			_ = s.sendSessionMsg(ctx, sink, "agent.skills.get_status.response", response)
		case "agent.skills.reconcile.request":
			_ = s.sendSessionMsg(ctx, sink, "agent.skills.reconcile.response", response)
		case "agent.skills.uninstall.request":
			_ = s.sendSessionMsg(ctx, sink, "agent.skills.uninstall.response", response)
		}

	case "agent.skills.save_selection.request":
		var req struct {
			RequestID string         `json:"requestId"`
			Selection map[string]any `json:"selection"`
			Targets   []string       `json:"targets"`
			// ConfirmedRemovals is what the user agreed to delete. A save that would remove managed
			// directories the request did not name is refused with the list, so the question and the
			// deletion cannot drift apart.
			ConfirmedRemovals []string `json:"confirmedRemovals"`
		}
		_ = json.Unmarshal(raw, &req)
		sel := req.Selection
		if sel == nil {
			sel = defaultSkillSelection()
		}
		targets := req.Targets
		sourceDir, sourceErr := s.resolveSkillsSourceDir()
		if sourceErr != nil {
			s.sendSkillsSaveFailure(ctx, sink, req.RequestID, msgType, sourceErr)
			return
		}
		userHome, homeErr := os.UserHomeDir()
		if homeErr != nil {
			s.sendSkillsSaveFailure(ctx, sink, req.RequestID, msgType, fmt.Errorf("cannot resolve the user home for skills: %w; set HOME and retry", homeErr))
			return
		}

		// Narrowing the install targets deletes the copies in the dropped homes. Ask first: the directories can
		// contain files the user put there, and the client can only show the question if the daemon names the
		// skills. Answering with a plan means nothing is deleted yet.
		pending := getSkillsStatus(sourceDir, userHome, sel, targets)
		if removals := unconfirmedRemovals(pending.Ops, req.ConfirmedRemovals); len(removals) > 0 {
			_ = s.sendSessionMsg(ctx, sink, "agent.skills.save_selection.response", map[string]any{
				"requestId":            req.RequestID,
				"state":                pending.State,
				"ops":                  pending.Ops,
				"available":            pending.Available,
				"installed":            pending.Installed,
				"selection":            sel,
				"targets":              pending.Targets,
				"selectionSaved":       true,
				"confirmationRequired": map[string]any{"removals": removals},
				"error":                nil,
			})
			return
		}

		// Copy first, record second. A failure after the record was written would leave the daemon advertising a
		// selection it never installed — and the client renders that record back as the current choice.
		if err := applySkillsStatus(sourceDir, userHome, pending); err != nil {
			// The save failed, so the request failed. A response carrying an `error` field would look like
			// success to the client — it resolves on the response type and never reads the field, so the
			// failure would surface as a silently unchanged selection. `rpc_error` is what makes the caller's
			// promise reject, which is how node's HTTP failure reaches the UI.
			s.sendSkillsSaveFailure(ctx, sink, req.RequestID, msgType, err)
			return
		}
		if err := s.store.SaveDaemonConfig(map[string]any{
			"skillsSelection": sel,
			"skillTargets":    targets,
		}); err != nil {
			s.sendSkillsSaveFailure(ctx, sink, req.RequestID, msgType, err)
			return
		}
		status := getSkillsStatus(sourceDir, userHome, sel, targets)
		_ = s.sendSessionMsg(ctx, sink, "agent.skills.save_selection.response", map[string]any{
			"requestId":            req.RequestID,
			"state":                status.State,
			"ops":                  status.Ops,
			"available":            status.Available,
			"installed":            status.Installed,
			"selection":            sel,
			"targets":              status.Targets,
			"selectionSaved":       true,
			"confirmationRequired": nil,
		})

	case "provider_diagnostic_request":
		prov := strings.TrimSpace(base.Provider)
		if prov == "" {
			prov = "pi"
		}
		// Bound the probe: resolving a command runs `--version` for each PATH candidate, and the
		// response must still arrive when a CLI hangs. The answer is the daemon's own view — a
		// hardcoded "healthy" is what hid an install the daemon could not see.
		diagCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_ = s.sendSessionMsg(ctx, sink, "provider_diagnostic_response", map[string]any{
			"requestId":  base.RequestID,
			"provider":   prov,
			"diagnostic": providers.BuildProviderDiagnostic(diagCtx, prov, s.piCommand, s.providerConfigFor(prov)),
		})

	case "set_daemon_config_request":
		var req struct {
			RequestID string         `json:"requestId"`
			Config    map[string]any `json:"config"`
		}
		_ = json.Unmarshal(raw, &req)
		// Password changes have their own RPC with current-password verification and session
		// eviction. A config patch that still carries an auth block must never write a password or
		// overwrite the hash with the derived passwordSet boolean.
		delete(req.Config, "auth")
		// LAN access is stored as `daemon.listen`, not as the derived `network` view. Translating
		// here is what makes the toggle take effect: the next start binds the saved address.
		lanAccess, hasLANPatch := takeDaemonNetworkPatch(req.Config)
		persistedListen := s.store.PersistedListenAddr()
		if hasLANPatch {
			listen, listenErr := s.daemonListenForLAN(*lanAccess)
			if listenErr != nil {
				s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, listenErr.Error())
				return
			}
			req.Config["listen"] = listen
			persistedListen = listen
		}
		// Opening the daemon to the network or the relay without a password hands every device
		// that can reach it the ability to drive agents. Check the effective resulting listener and
		// relay state for every write, including a raw `listen` field.
		resultingListen := persistedListen
		if rawListen, ok := req.Config["listen"].(string); ok && strings.TrimSpace(rawListen) != "" {
			resultingListen = strings.TrimSpace(rawListen)
		}
		if lanOpen(mainListenValue(s.listenIntent(resultingListen))) && s.daemonPasswordHash() == "" {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, "set a password before allowing LAN access")
			return
		}
		persistedEndpoints, persistedErr := store.RelayEndpointsFromConfig(s.store.LoadDaemonConfig())
		if persistedErr != nil {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, persistedErr.Error())
			return
		}
		anyRelayEnabled := store.HasEnabledRelayEndpoint(persistedEndpoints)
		if rawEndpoints, touched := req.Config["relayEndpoints"]; touched {
			endpoints, parseErr := store.ParseRelayEndpoints(rawEndpoints)
			if parseErr != nil {
				s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, parseErr.Error())
				return
			}
			anyRelayEnabled = store.HasEnabledRelayEndpoint(endpoints)
		}
		if anyRelayEnabled && s.daemonPasswordHash() == "" {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, "set a password before enabling the relay")
			return
		}
		if validationErr := store.ValidateEffectiveDaemonConfig(s.store.LoadDaemonConfig(), req.Config, providers.ServedProviderIDs()); validationErr != nil {
			fmt.Fprintf(os.Stderr, "daemon config rejected: %v\n", validationErr)
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, validationErr.Error())
			return
		}
		// The machine follows the configuration: a start-at-login preference this patch carries is
		// applied before it is stored, so a registration that could not be written leaves the
		// setting where it was instead of storing a preference the machine does not honour.
		if raw, carries := req.Config["startAtLogin"]; carries {
			// Only a stated preference reaches the machine. Validation has already refused a value
			// that is not a boolean; a null is not a statement, so the resolved view answers it.
			if enabled, isBool := raw.(bool); isBool {
				if err := s.applyStartAtLogin(enabled); err != nil {
					s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, fmt.Sprintf("start at login: %v", err))
					return
				}
			}
		}
		// Hook switches are files on disk, not a live setting: snapshot the previous switches so
		// only the providers the user just toggled are written.
		previousConfig := s.store.LoadDaemonConfig()
		if err := s.store.SaveDaemonConfig(req.Config); err != nil {
			if _, applied := req.Config["startAtLogin"].(bool); applied {
				if restoreErr := s.ApplyStartAtLogin(); restoreErr != nil {
					err = fmt.Errorf("%w; restore start at login: %v", err, restoreErr)
				}
			}
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, err.Error())
			return
		}
		// Re-read instead of trusting the merge: the view has to carry the port this daemon
		// actually bound, and the saved password shows up as `passwordSet` only on a fresh load.
		updated, updatedErr := s.loadDaemonConfigView()
		if updatedErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId": req.RequestID, "requestType": "set_daemon_config_request",
				"error": updatedErr.Error(), "code": "daemon_config_invalid",
			})
			return
		}
		s.applyTerminalAgentHookChange(previousConfig, updated)
		s.ApplyRelayConfig(ctx)
		if s.chief != nil {
			s.chief.ApplyConfig()
		}
		_ = s.sendSessionMsg(ctx, sink, "set_daemon_config_response", map[string]any{
			"requestId": req.RequestID,
			"config":    updated,
		})
		s.broadcastSessionMsg("status", map[string]any{
			"status": "daemon_config_changed",
			"config": updated,
		})
		// A providers edit changes the catalog every open settings sheet renders. Node pushes the
		// rebuilt snapshot from its config-apply listeners; without it the removed provider stays
		// on screen until the next manual refresh.
		if patchTouchesProviders(req.Config) {
			// A providers edit invalidates every scope, not just the host catalog: the same entry
			// decides availability in each workspace catalog too, and those carry their own cache.
			s.invalidateProviderCatalogs()
			s.pushProviderSnapshot(ctx, updated, nil, "")
		}

	case "daemon.config.reload.request":
		// Report what actually took effect. Three empty lists told the settings page nothing:
		// it could not distinguish "applied", "needs a restart" and "the environment owns
		// this setting, your edit is ignored".
		s.mu.Lock()
		previousSnapshot := s.lastConfigSnapshot
		s.mu.Unlock()
		next := s.daemonConfigSnapshot()
		changed := diffConfigPaths(previousSnapshot, next)
		s.mu.Lock()
		s.lastConfigSnapshot = next
		s.mu.Unlock()
		report := configReloadReport(previousSnapshot, next, changed)
		if s.passwords != nil {
			reloaded := s.passwords.reloadFromPersisted(s.store.DaemonPasswordHash())
			if reloaded.Changed {
				if reloaded.Configured {
					closeReason := "Password required"
					if reloaded.PreviousConfigured {
						closeReason = "Incorrect password"
					}
					_ = s.evictPasswordSessions(nil, closeReason)
					if s.access != nil {
						s.access.recordPasswordLogin()
					}
					s.mu.Lock()
					for pendingSink := range s.pendingChallenges {
						delete(s.pendingChallenges, pendingSink)
					}
					s.mu.Unlock()
				}
				s.ApplyRelayConfig(ctx)
				s.broadcastServerInfoToAdmitted()
				s.notifyConnectedClientsChanged()
			}
		}
		// A setting the daemon only reads at startup needs a new process. Schedule that restart for
		// the next idle moment instead of leaving the user to run a restart command by hand.
		if restartRequired, _ := report["restartRequiredPaths"].([]string); len(restartRequired) > 0 {
			s.update.markRestartPending()
		}
		// Settings that drive live behaviour are re-read from disk on each use, so a reload
		// only needs to drop the caches that memoise them.
		s.corsMu.Lock()
		s.corsCache = nil
		s.corsMu.Unlock()
		s.mu.Lock()
		s.allowedHostnames = resolveAllowedHostnames(s.store)
		s.mu.Unlock()
		// The relay is the one setting that must actually act on change: it holds a live
		// connection, and reporting "applied" without connecting would be a lie.
		s.ApplyRelayConfig(ctx)
		// Tunnels hold live listeners and reconnect loops for the same reason.
		// A reload may follow a hand edit of config.json: reconcile the switches, not only the
		// ones this process saw change.
		s.SyncTerminalAgentHooks()
		// The machine follows the start-at-login preference the daemon resolves from the file. A
		// registration that cannot be written is logged; the report still says what the daemon picked up.
		if err := s.ApplyStartAtLogin(); err != nil {
			log.Printf("byspace daemon: could not apply start at login: %v", err)
		}
		if s.chief != nil {
			s.chief.ApplyConfig()
		}
		_ = s.sendSessionMsg(ctx, sink, "daemon.config.reload.response", map[string]any{
			"requestId":               base.RequestID,
			"appliedPaths":            report["appliedPaths"],
			"restartRequiredPaths":    report["restartRequiredPaths"],
			"overrideControlledPaths": report["overrideControlledPaths"],
		})

	case "daemon.update.get_state.request":
		s.handleDaemonUpdateGetState(ctx, sink, raw)

	case "daemon.update.check.request":
		s.handleDaemonUpdateCheck(ctx, sink, raw)

	case "daemon.update.check_and_install.request":
		s.handleDaemonUpdateCheckAndInstall(ctx, sink, raw)

	case "daemon.update.install.request":
		s.handleDaemonUpdateInstall(ctx, sink, raw)

	case "restart_server_request", "shutdown_server_request":
		// The reason is what the daemon logs before exiting. It used to be dropped along with the
		// whole request: the client showed no reaction at all, so restarting from the app looked
		// broken.
		var controlReq struct {
			RequestID string `json:"requestId"`
			Reason    string `json:"reason"`
		}
		_ = json.Unmarshal(raw, &controlReq)
		reason := controlReq.Reason
		if reason == "" {
			reason = "requested by a client"
		}
		restart := msgType == "restart_server_request"
		status := "shutdown_requested"
		if restart {
			status = "restart_requested"
		}
		s.requestControlAfterAck(ControlRequest{Restart: restart, Reason: reason}, func() {
			_ = s.sendSessionMsg(ctx, sink, "status", map[string]any{
				"status":       status,
				"connectionId": "",
				"requestId":    controlReq.RequestID,
				"reason":       reason,
			})
			fmt.Fprintf(os.Stderr, "daemon control: %s\n", reason)
		})
		return

	}
}

func scanLocalSkills() ([]string, []string) {
	bundled := []string{
		"byspace",
		"byspace-advisor",
		"byspace-committee",
		"byspace-handoff",
		"byspace-help",
		"byspace-project-setup",
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return bundled, []string{}
	}
	agentsSkillsDir := filepath.Join(userHome, ".agents", "skills")
	installed := make([]string, 0, len(bundled))
	for _, name := range bundled {
		if _, err := os.Stat(filepath.Join(agentsSkillsDir, name, "SKILL.md")); err == nil {
			installed = append(installed, name)
		}
	}
	return bundled, installed
}

func rewindCapabilitiesForSession(provider string, session providers.ManagedSession) providers.RewindCapabilities {
	if session == nil {
		return providers.RewindCapabilitiesFor(provider)
	}
	declared := providers.RewindCapabilitiesFor(provider)
	if capable, ok := session.(interface {
		RewindCapabilities() providers.RewindCapabilities
	}); ok {
		declared = capable.RewindCapabilities()
	} else if capable, ok := session.(interface {
		RewindSupport() (conversation, files, both bool)
	}); ok {
		declared = providers.RewindCapabilities{}
		declared.Conversation, declared.Files, declared.Both = capable.RewindSupport()
	}
	_, conversation := session.(interface {
		RewindConversation(context.Context, string) error
		TreeEntryForMessage(string) (string, bool)
	})
	_, files := session.(interface {
		RewindFiles(context.Context, string) error
	})
	_, combined := session.(interface {
		RewindConversationAndFiles(context.Context, string) error
	})
	_, scoped := session.(interface {
		RewindConversationMode(context.Context, string, string) error
	})
	return providers.RewindCapabilities{
		Conversation: declared.Conversation && conversation,
		Files:        declared.Files && conversation && files,
		Both:         declared.SupportsRewindBoth() && conversation && (combined || scoped || files),
	}
}

// rewindConversation asks the provider to move its conversation branch back to a message.
//
// The client identifies the message by text or id; pi navigates by its own tree entry id, which
// the integration extension captured. Returns a clear error when the mapping is missing rather
// than silently doing nothing.
func (s *Server) rewindConversation(ctx context.Context, mp *managedPi, target, mode string) error {
	agentRecord := mp.recordSnapshot()
	if mode != "conversation" && mode != "files" && mode != "both" {
		return fmt.Errorf("unsupported rewind mode %q", mode)
	}
	if strings.HasPrefix(target, "byspace-history:") {
		return fmt.Errorf("cannot rewind a retired provider segment")
	}
	if h := agentRecord.ProviderHistory; h != nil {
		for _, row := range h.Prefix {
			if row.Item.Type == "user_message" && (row.Item.MessageID == target || row.Item.OptimisticMessageID == target) {
				return fmt.Errorf("cannot rewind before the latest provider switch")
			}
		}
	}
	rw, ok := mp.session.(interface {
		RewindConversation(context.Context, string) error
		TreeEntryForMessage(string) (string, bool)
	})
	if !ok {
		return fmt.Errorf("provider %s does not support conversation rewind", agentRecord.Provider)
	}
	capabilities := rewindCapabilitiesForSession(agentRecord.Provider, mp.session)
	if mode == "conversation" && !capabilities.Conversation {
		return fmt.Errorf("provider %s does not support conversation-only rewind", agentRecord.Provider)
	}
	if mode == "files" && !capabilities.Files {
		return fmt.Errorf("provider %s does not support files-only rewind", agentRecord.Provider)
	}
	if mode == "both" && !capabilities.SupportsRewindBoth() {
		return fmt.Errorf("provider %s does not support combined rewind", agentRecord.Provider)
	}
	retained, found := timelineBeforeUserMessage(mp.session.Timeline(), target)
	if !found {
		return fmt.Errorf("rewind message %s is not in the timeline", target)
	}
	entryID := target
	if resolved, found := rw.TreeEntryForMessage(target); found {
		entryID = resolved
	}
	nativeFiles, hasNativeFiles := mp.session.(interface {
		RewindFiles(context.Context, string) error
	})
	combined, hasCombined := mp.session.(interface {
		RewindConversationAndFiles(context.Context, string) error
	})
	scopedSession, scoped := mp.session.(interface {
		RewindConversationMode(context.Context, string, string) error
	})
	if mode == "both" && !hasCombined && !scoped && !hasNativeFiles {
		return fmt.Errorf("provider %s has no combined rewind operation", agentRecord.Provider)
	}
	if mode == "files" {
		if !hasNativeFiles {
			return fmt.Errorf("provider %s does not support files-only rewind", agentRecord.Provider)
		}
		if err := nativeFiles.RewindFiles(ctx, entryID); err != nil {
			return err
		}
		s.broadcastSessionMsg("agent.timeline.replacement", map[string]any{
			"agentId": agentRecord.ID, "epoch": s.epoch,
		})
		return nil
	}

	// Providers with a combined primitive keep the old session alive until native file rewind
	// succeeds, then commit the prepared conversation replacement.
	if mode == "both" {
		if hasCombined {
			if err := combined.RewindConversationAndFiles(ctx, entryID); err != nil {
				return err
			}
			mp.retainTimeline(retained)
			if s.store != nil {
				if err := s.syncPiPersistenceChecked(mp); err != nil {
					return fmt.Errorf("rewind succeeded but saving the replacement session failed: %w", err)
				}
			}
			s.broadcastSessionMsg("agent.timeline.replacement", map[string]any{
				"agentId": agentRecord.ID, "epoch": s.epoch,
			})
			return nil
		}
	}

	// OpenCode performs conversation and file rewind atomically. Other providers rewind the
	// conversation first so a failed fork cannot destroy files while leaving chat untouched.
	if scoped {
		if err := scopedSession.RewindConversationMode(ctx, entryID, mode); err != nil {
			return err
		}
	} else if err := rw.RewindConversation(ctx, entryID); err != nil {
		return err
	}
	mp.retainTimeline(retained)
	// A fork changes the native handle. Do not report success until the replacement handle is durable.
	if s.store != nil {
		if err := s.syncPiPersistenceChecked(mp); err != nil {
			return fmt.Errorf("rewind succeeded but saving the replacement session failed: %w", err)
		}
	}
	var fileErr error
	if mode == "both" && !scoped && hasNativeFiles {
		fileErr = nativeFiles.RewindFiles(ctx, entryID)
	}
	s.broadcastSessionMsg("agent.timeline.replacement", map[string]any{
		"agentId": agentRecord.ID, "epoch": s.epoch,
	})
	if fileErr != nil {
		return fmt.Errorf("conversation rewind succeeded but file rewind failed: %w", fileErr)
	}
	return nil
}

func timelineBeforeUserMessage(entries []sdk.TimelineEntry, messageID string) ([]sdk.TimelineEntry, bool) {
	for index, entry := range entries {
		if entry.Item.Type != "user_message" {
			continue
		}
		if entry.Item.MessageID == messageID || entry.Item.OptimisticMessageID == messageID {
			return append([]sdk.TimelineEntry(nil), entries[:index]...), true
		}
	}
	return nil, false
}

// validRepoSegment matches a GitHub owner or repository name.
var validRepoSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// cloneRepository is what a clone request's `repo` resolves to: the directory name, the name the
// response reports, and the URL git clones.
type cloneRepository struct {
	Name        string
	DisplayName string
	CloneURL    string
}

// normalizeCloneRepository is Node's normalizeCloneRepository. A complete git remote (what
// parseGitRemoteLocation accepts) is cloned as given and named after its last path segment; an
// `owner/repo` shorthand needs the chosen protocol to become a github.com URL. Validating the
// segments matters because they become a path and are interpolated into a URL passed to git.
func normalizeCloneRepository(rawRepo, protocol string) (cloneRepository, error) {
	trimmed := strings.TrimSpace(rawRepo)
	if trimmed == "" {
		return cloneRepository{}, errors.New("Repository is required")
	}
	if remote, ok := projectkey.ParseRemote(trimmed); ok {
		segments := strings.FieldsFunc(remote.Path, func(r rune) bool { return r == '/' })
		name := ""
		if len(segments) > 0 {
			name = segments[len(segments)-1]
		}
		if name == "" || !validRepoSegment.MatchString(name) {
			return cloneRepository{}, errors.New("Repository name contains invalid characters")
		}
		return cloneRepository{Name: name, DisplayName: remote.Path, CloneURL: trimmed}, nil
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return cloneRepository{}, errors.New("Repository must use owner/repo format or a git remote URL")
	}
	owner := parts[0]
	name := strings.TrimSuffix(parts[1], ".git")
	if !validRepoSegment.MatchString(owner) || !validRepoSegment.MatchString(name) {
		return cloneRepository{}, errors.New("Repository contains invalid characters")
	}
	var cloneURL string
	switch protocol {
	case "ssh":
		cloneURL = fmt.Sprintf("git@github.com:%s/%s.git", owner, name)
	case "https":
		cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", owner, name)
	default:
		return cloneRepository{}, errors.New("Clone protocol is required for owner/repo repository names")
	}
	return cloneRepository{Name: name, DisplayName: owner + "/" + name, CloneURL: cloneURL}, nil
}

// sinkOwnerToken identifies the connection that owns a terminal's size.
//
// The sink itself is the natural token: it is unique per connection and stable for its
// lifetime, so "the client that claimed this terminal" survives multiple resize updates from
// that same client.
func sinkOwnerToken(sink frameSink) string {
	return fmt.Sprintf("sink:%p", sink)
}

// listLocalBranches returns the repository's local branch names.
func listLocalBranches(ctx context.Context, cwd string) []string {
	branches := workspace.ListBranches(ctx, cwd)
	if branches == nil {
		return []string{}
	}
	return branches
}

// currentTimelineEpoch returns the process-level timeline epoch.
//
// The epoch changes on every daemon start, which is how a client knows its cached sequence numbers
// are stale: sequences restart at zero with the process. It is set once at construction and never
// mutated, so reading it needs no lock — which also makes this safe to call from a handler that
// already holds s.mu.
func (s *Server) currentTimelineEpoch() string {
	return s.epoch
}

// timelineHeadSeq reports the next sequence a timeline would assign.
//
// Zero for an unknown agent rather than a guess: a fabricated head would make the client believe it
// had a position it does not.
func (s *Server) timelineHeadSeq(agentID string) int {
	s.mu.Lock()
	mp := s.agents[agentID]
	s.mu.Unlock()
	if mp == nil || mp.session == nil {
		return 0
	}
	return len(mp.session.Timeline())
}

// findAgentRecord reads an agent record without loading its runtime.
func (s *Server) findAgentRecord(agentID string) *store.AgentRecord {
	record, err := s.store.GetAgent(agentID)
	if err != nil {
		return nil
	}
	return record
}

// filterBranches applies the picker's query and limit.
//
// Matching is case-insensitive substring on the branch name, which is what a user expects when
// typing "feat" or "log". An empty query keeps everything; a non-positive limit means no cap.
func filterBranches(branches []string, query string, limit int) []string {
	needle := strings.ToLower(strings.TrimSpace(query))
	out := make([]string, 0, len(branches))
	for _, branch := range branches {
		if needle != "" && !strings.Contains(strings.ToLower(branch), needle) {
			continue
		}
		out = append(out, branch)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// promptPreviewMaxLen mirrors node's PROMPT_PREVIEW_MAX_LENGTH.
const promptPreviewMaxLen = 120

// promptPreview collapses a prompt to one line for the chat outline rail, matching node's
// timeline-prompt-index: whitespace runs fold to a single space, the result trims, and anything over
// 120 characters is cut to 119 with an ellipsis. Counting runes rather than bytes keeps a multibyte
// character from being sliced in half at the boundary.
func promptPreview(text string) string {
	collapsed := strings.Join(strings.Fields(text), " ")
	runes := []rune(collapsed)
	if len(runes) <= promptPreviewMaxLen {
		return collapsed
	}
	return string(runes[:promptPreviewMaxLen-1]) + "…"
}

func (s *Server) loadDaemonConfigView() (map[string]any, error) {
	cfg := withLifecycleSettingsView(s.store.LoadDaemonConfig())
	cfg = withDaemonNetworkView(cfg, s.listenIntent(s.store.PersistedListenAddr()))
	return withDaemonRelayConfigView(cfg)
}

func (s *Server) sendSkillsFailure(ctx context.Context, sink frameSink, requestID, requestType, code string, err error) {
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId": requestID, "requestType": requestType,
		"error": err.Error(), "code": code,
	})
}

func (s *Server) sendSkillsSaveFailure(ctx context.Context, sink frameSink, requestID, requestType string, err error) {
	s.sendSkillsFailure(ctx, sink, requestID, requestType, "skills_save_failed", err)
}

// sendSetDaemonConfigFailure answers a rejected config write with the unchanged view. If that
// view itself cannot be loaded, the write fails explicitly instead of masking the broken config
// as an empty one.
func (s *Server) sendSetDaemonConfigFailure(ctx context.Context, sink frameSink, requestID, message string) {
	view, err := s.loadDaemonConfigView()
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": requestID, "requestType": "set_daemon_config_request",
			"error": fmt.Sprintf("%s (settings could not be loaded: %v)", message, err),
			"code":  "daemon_config_invalid",
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "set_daemon_config_response", map[string]any{
		"requestId": requestID,
		"config":    view,
		"error":     message,
	})
}

func withDaemonRelayConfigView(cfg map[string]any) (map[string]any, error) {
	endpoints, err := store.RelayEndpointsFromConfig(cfg)
	if err != nil {
		return nil, err
	}
	cfg["relayEndpoints"] = store.RelayEndpointsToAny(endpoints)
	cfg["app"] = map[string]any{"baseUrl": storedAppBaseURL(cfg)}
	return cfg, nil
}

// withDaemonNetworkView puts the network block into the shape the wire schema requires.
//
// Both fields are a view of the listen target, never stored state: `allowLanAccess` says whether
// that address is reachable beyond loopback, and `tcpPort` is the port it binds (null on a
// socket/pipe). A home that stores only `daemon.listen` therefore still produces a complete
// block, and a stale value written by an older build cannot disagree with the listener.
func withDaemonNetworkView(cfg map[string]any, listenAddr string) map[string]any {
	main := mainListenValue(listenAddr)
	cfg["network"] = map[string]any{
		"allowLanAccess": lanOpen(main),
		"tcpPort":        boundTCPPort(main),
	}
	return cfg
}

func mainListenValue(listenAddr string) string {
	parts, err := daemon.SplitListen(strings.TrimSpace(listenAddr))
	if err != nil || len(parts) == 0 {
		return strings.TrimSpace(listenAddr)
	}
	return parts[0]
}

// boundTCPPort is the port the listener took, or nil on a socket/pipe where LAN access does not apply.
func boundTCPPort(listenAddr string) any {
	target, err := daemon.ParseListenTarget(strings.TrimSpace(mainListenValue(listenAddr)))
	if err != nil || target.Kind != "tcp" {
		return nil
	}
	return target.Port
}

// githubRepositorySearchPayload is Node's handleWorkspaceGithubSearchRepositoriesRequest answer: a
// missing gh is `unavailable`, a signed-out gh `unauthenticated`, and any other failure `error` with
// what gh printed. The port reported every failure as an empty success.
func githubRepositorySearchPayload(requestID string, repos []workspace.GitHubRepositorySummary, err error) map[string]any {
	if err == nil {
		if repos == nil {
			repos = []workspace.GitHubRepositorySummary{}
		}
		return map[string]any{
			"status":       "success",
			"requestId":    requestID,
			"repositories": repos,
			"available":    true,
			"error":        nil,
		}
	}
	var cliErr *workspace.GitHubCLIError
	errors.As(err, &cliErr)
	if cliErr != nil && cliErr.Kind == workspace.GitHubCLIMissing {
		return map[string]any{
			"status":       "unavailable",
			"requestId":    requestID,
			"repositories": []any{},
			"reason":       "gh_missing",
			"available":    false,
			"error":        "GitHub CLI (gh) is not installed or not in PATH",
		}
	}
	if cliErr != nil && cliErr.Kind == workspace.GitHubCLIUnauthenticated {
		return map[string]any{
			"status":       "unauthenticated",
			"requestId":    requestID,
			"repositories": []any{},
			"available":    false,
			"error":        "GitHub CLI is not authenticated. Run gh auth login on the host.",
		}
	}
	message := err.Error()
	if cliErr != nil && strings.TrimSpace(cliErr.Stderr) != "" {
		message = strings.TrimSpace(cliErr.Stderr)
	}
	return map[string]any{
		"status":       "error",
		"requestId":    requestID,
		"repositories": []any{},
		"available":    true,
		"error":        message,
	}
}
