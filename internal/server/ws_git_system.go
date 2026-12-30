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
	"slices"
	"sort"

	"github.com/ByteTrue/byspace/internal/proc"
	"regexp"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/daemon"
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"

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
	if err := workspace.ValidateBranchName(ctx, cwd, targetBranch); err != nil {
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

func (s *Server) mergeLocalCheckout(ctx context.Context, sink frameSink, opts workspace.LocalMergeOptions) error {
	var attempted string
	withTarget := func(target string, apply func() error) error {
		unlock := s.lockWorktreeLifecycle(target)
		defer unlock()
		checker := s.scopeCheckerForRequest(ctx, sink)
		outOfScope := checker != nil && !checker.allowsPath(target)
		if outOfScope {
			return errors.New("merge target is outside the session scope")
		}
		if err := s.checkDirectoryWriters(target); err != nil {
			return err
		}
		attempted = target
		return apply()
	}
	err := workspace.MergeLocal(ctx, opts, withTarget)
	// A failed command can still leave Git recovery state in the target.
	if attempted != "" {
		s.diffEngine.InvalidateCwd(attempted)
		if opts.IntoBase {
			// The working branch now compares against a different base commit.
			s.diffEngine.InvalidateCwd(opts.Cwd)
		}
		s.broadcastCheckoutStatusUpdate(ctx, attempted)
		s.notePRStatusCheckoutChanged(attempted)
	}
	return err
}

func (s *Server) handleGitParityOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "checkout.diff.unsubscribe.request":
		var req struct {
			SubscriptionID string `json:"subscriptionId"`
			RequestID      string `json:"requestId"`
		}
		_ = json.Unmarshal(raw, &req)
		s.UnregisterDiffSubscriptionForSink(sink, req.SubscriptionID)
		_ = s.sendSessionMsg(ctx, sink, "checkout.diff.unsubscribe.response", map[string]any{
			"requestId":      base.RequestID,
			"subscriptionId": req.SubscriptionID,
		})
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

	case "checkout.validate_branch.request":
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
		_ = s.sendSessionMsg(ctx, sink, "checkout.validate_branch.response", map[string]any{
			"exists":      exists,
			"resolvedRef": resRef,
			"isRemote":    isRemote,
			"error":       nil,
			"requestId":   req.RequestID,
		})

	case "checkout.suggest_branches.request":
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
		_ = s.sendSessionMsg(ctx, sink, "checkout.suggest_branches.response", map[string]any{
			"branches": branches,
			// The picker labels each row "Local", "Remote" or "Local • Remote" from these two flags, and shows how
			// far the two sides have diverged. Sending an empty list dropped every annotation and, worse, hid any
			// branch that existed only on origin — it was not in `branches` either.
			"branchDetails":    suggestions,
			"occupiedBranches": occupiedBranches,
			"error":            nil,
			"requestId":        base.RequestID,
		})

	case "checkout.switch_branch.request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Branch    string `json:"branch"`
			Create    bool   `json:"create"`
			BaseRef   string `json:"baseRef"`
		}
		decodeErr := json.Unmarshal(raw, &req)
		err := workspace.WithCheckoutMutation(ctx, req.Cwd, func() error {
			if decodeErr != nil {
				return decodeErr
			}
			admit := func() error {
				root, err := workspace.Git(ctx, req.Cwd, "rev-parse", "--show-toplevel")
				if err != nil {
					return err
				}
				occupied := s.occupiedBranchesForCwd(ctx, root)
				session := s.sessionContextForSink(sink)
				principal := session.Principal()
				if !s.requestAccessCurrent(ctx) || !principal.Authorization().AllowsRequest(msgType, raw) {
					return errors.New("permission denied")
				}
				if checker := s.newScopeChecker(principal.Scope()); checker != nil && !checker.allowsPath(root) {
					return errors.New("checkout is outside the session scope")
				}
				for _, name := range occupied {
					if name == req.Branch {
						return fmt.Errorf("branch %q is already checked out. Open its existing workspace or worktree", req.Branch)
					}
				}
				return nil
			}
			if err := workspace.SwitchBranch(ctx, req.Cwd, req.Branch, req.Create, req.BaseRef, admit); err != nil {
				return err
			}
			if err := s.store.ClearWorkspaceBranchAutoNameEligibilityAtCwd(req.Cwd); err != nil {
				log.Printf("clear branch auto-name eligibility at %s: %v", req.Cwd, err)
			}
			return nil
		})
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "checkout.switch_branch.response", map[string]any{
				"cwd":       req.Cwd,
				"success":   false,
				"branch":    req.Branch,
				"dirty":     errors.Is(err, workspace.ErrDirtySwitch),
				"error":     checkoutErr(err.Error()),
				"requestId": req.RequestID,
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.switch_branch.response", map[string]any{
			"cwd":       req.Cwd,
			"success":   true,
			"branch":    req.Branch,
			"source":    "local",
			"error":     nil,
			"requestId": req.RequestID,
		})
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
		var cur string
		err := workspace.WithCheckoutMutation(ctx, req.Cwd, func() error {
			renamed, err := s.renameCheckoutBranch(ctx, req.Cwd, req.Branch)
			cur = renamed
			return err
		})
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

	case "checkout.push.request":
		err := workspace.Push(ctx, base.Cwd)
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.push.response", map[string]any{
			"cwd":       base.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": base.RequestID,
		})
		if err == nil {
			s.broadcastCheckoutStatusUpdate(ctx, base.Cwd)
		}

	case "checkout.pull.request":
		var refreshBranches bool
		err := workspace.WithCheckoutMutation(ctx, base.Cwd, func() error {
			release, err := s.reserveWorkspaceWriterStart("", base.Cwd)
			if err != nil {
				return errors.New("Cannot pull while the checkout is being archived.")
			}
			defer release()
			if err := workspace.Pull(ctx, base.Cwd); err != nil {
				return err
			}
			refs, nonRemote, fetchErr := workspace.FetchRemote(ctx, base.Cwd)
			changed := len(refs) > 0 || nonRemote
			refreshBranches = fetchErr == nil && changed
			return nil
		})
		// A pull can move remote-tracking branches. Push the new set so an open branch picker
		// does not keep offering a branch that was pruned. `checkout.pull.response` has no
		// field for it, so it travels as a separate update the client already understands.
		if refreshBranches {
			_ = s.sendSessionMsg(ctx, sink, "checkout.suggest_branches.response", map[string]any{
				"requestId":        base.RequestID,
				"branches":         listLocalBranches(ctx, base.Cwd),
				"branchDetails":    []any{},
				"occupiedBranches": s.occupiedBranchesForCwd(ctx, base.Cwd),
				"error":            nil,
			})
		}
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.pull.response", map[string]any{
			"cwd":       base.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": base.RequestID,
		})
		if err == nil {
			s.broadcastCheckoutStatusUpdate(ctx, base.Cwd)
		}

	case "checkout.merge.request", "checkout.merge_from_base.request":
		var req struct {
			BaseRef            string `json:"baseRef"`
			Strategy           string `json:"strategy"`
			RequireCleanTarget *bool  `json:"requireCleanTarget"`
		}
		_ = json.Unmarshal(raw, &req)
		intoBase := msgType == "checkout.merge.request"
		respType := strings.TrimSuffix(msgType, ".request") + ".response"
		strategy := ""
		if intoBase {
			strategy = req.Strategy
		}
		var err error
		allowDirty := req.RequireCleanTarget != nil && !*req.RequireCleanTarget
		if allowDirty {
			err = errors.New("local merge requires a clean target")
		} else {
			err = s.mergeLocalCheckout(ctx, sink, workspace.LocalMergeOptions{
				Cwd: base.Cwd, BaseRef: req.BaseRef, Strategy: strategy, IntoBase: intoBase,
			})
		}
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, respType, map[string]any{
			"cwd": base.Cwd, "success": err == nil, "error": errObj, "requestId": base.RequestID,
		})

	case "checkout.stash.list.request":
		var stashListReq struct {
			RequestID   string `json:"requestId"`
			Cwd         string `json:"cwd"`
			BySpaceOnly bool   `json:"byspaceOnly"`
		}
		_ = json.Unmarshal(raw, &stashListReq)
		entries, err := workspace.StashList(ctx, base.Cwd)
		var errObj any
		if err != nil {
			errObj = map[string]any{
				"code":    CheckoutErrUnknown,
				"message": "Could not list stashes. Check the repository's Git configuration and access, then retry.",
			}
		}
		if stashListReq.BySpaceOnly {
			filtered := entries[:0]
			for _, e := range entries {
				if e.IsBySpace {
					filtered = append(filtered, e)
				}
			}
			entries = filtered
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.stash.list.response", map[string]any{
			"cwd":       base.Cwd,
			"entries":   entries,
			"error":     errObj,
			"requestId": base.RequestID,
		})

	case "checkout.stash.save.request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			// `branch` is the label the picker shows when restoring; `message` is my own
			// invention and does not exist on the wire.
			Branch  string `json:"branch"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &req)
		label := req.Message
		if branch := strings.TrimSpace(req.Branch); branch != "" {
			label = workspace.BySpaceAutoStashPrefix + branch
		}
		err := workspace.WithCheckoutMutation(ctx, req.Cwd, func() error {
			return workspace.StashSave(ctx, req.Cwd, label)
		})
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.stash.save.response", map[string]any{
			"cwd":       req.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "checkout.stash.pop.request":
		var stashPopReq struct {
			RequestID  string `json:"requestId"`
			Cwd        string `json:"cwd"`
			StashIndex int    `json:"stashIndex"`
		}
		_ = json.Unmarshal(raw, &stashPopReq)
		err := workspace.WithCheckoutMutation(ctx, base.Cwd, func() error {
			return workspace.StashPopIndex(ctx, base.Cwd, stashPopReq.StashIndex)
		})
		var errObj any
		switch {
		case errors.Is(err, workspace.ErrStashPopConflict):
			errObj = map[string]any{
				"code":    CheckoutErrMergeConflict,
				"message": "Stash pop conflicted. Git kept the stash. Resolve the conflicts in the checkout before restoring any remaining changes.",
			}
		case errors.Is(err, workspace.ErrStashPopRefused):
			errObj = map[string]any{
				"code":    CheckoutErrNotAllowed,
				"message": "Git refused to pop the stash. Review the existing changes and resolve any outstanding conflicts before retrying.",
			}
		case errors.Is(err, workspace.ErrCheckoutMutationBusy):
			errObj = checkoutErr(err.Error())
		case err != nil:
			code := CheckoutErrUnknown
			if classifyCheckoutError(err.Error()) == CheckoutErrNotGitRepo {
				code = CheckoutErrNotGitRepo
			}
			errObj = map[string]any{
				"code":    code,
				"message": "Could not pop the stash. Check the checkout and stash before retrying.",
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.stash.pop.response", map[string]any{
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
	case "checkout.pr.get_status.request":
		prStatus, _ := workspace.GetPRStatus(ctx, base.Cwd)
		forge := workspace.DetectForge(ctx, base.Cwd)
		prAuthState := workspace.ProbeForgeAuth(base.Cwd, forge)
		_ = s.sendSessionMsg(ctx, sink, "checkout.pr.get_status.response", map[string]any{
			"cwd":       base.Cwd,
			"status":    prStatus,
			"authState": string(prAuthState),
			"forge":     forge,
			"error":     nil,
			"requestId": base.RequestID,
		})

	case "checkout.pr.create.request":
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

		prURL, prNum, err := workspace.CreatePR(ctx, req.Cwd, workspace.CreatePROptions{
			Title: strings.TrimSpace(req.Title), Body: strings.TrimSpace(req.Body), BaseRef: baseRef, Draft: req.Draft,
			Generate: func(ctx context.Context, material string) (string, string, error) {
				genCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				defer cancel()
				pr, err := s.generatePRText(genCtx, req.Cwd, material)
				return pr.Title, pr.Body, err
			},
		})
		var urlVal any
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		} else if prURL != "" {
			urlVal = prURL
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.pr.create.response", map[string]any{
			"cwd":       req.Cwd,
			"url":       urlVal,
			"number":    prNum,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "checkout.pr.merge.request":
		var req struct {
			RequestID   string `json:"requestId"`
			Cwd         string `json:"cwd"`
			Method      string `json:"method"`
			MergeMethod string `json:"mergeMethod"`
		}
		parseErr := json.Unmarshal(raw, &req)
		if req.Method == "" {
			req.Method = req.MergeMethod
		}
		err := parseErr
		if err == nil {
			if req.MergeMethod != "" && req.Method != req.MergeMethod {
				err = fmt.Errorf("conflicting merge methods")
			} else {
				err = workspace.MergePR(ctx, req.Cwd, req.Method)
			}
		}
		var errObj any
		if err != nil {
			errObj = checkoutErr(err.Error())
		}
		_ = s.sendSessionMsg(ctx, sink, "checkout.pr.merge.response", map[string]any{
			"cwd":       req.Cwd,
			"success":   err == nil,
			"error":     errObj,
			"requestId": req.RequestID,
		})

	case "checkout.pr.timeline.get.request":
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
		_ = s.sendSessionMsg(ctx, sink, "checkout.pr.timeline.get.response", map[string]any{
			"cwd":       cwd,
			"prNumber":  prNumberPayload,
			"items":     items,
			"truncated": truncated,
			"error":     timelineErrObj,
			"requestId": base.RequestID,
			"authState": string(prAuthState),
		})

	case "checkout.forge.set_auto_merge.request":
		var autoMergeReq struct {
			Enabled     *bool  `json:"enabled"`
			MergeMethod string `json:"mergeMethod"`
		}
		err := json.Unmarshal(raw, &autoMergeReq)
		if err == nil && autoMergeReq.Enabled == nil {
			err = fmt.Errorf("auto-merge requires an explicit enabled value")
		}
		if err == nil {
			err = workspace.SetAutoMerge(ctx, base.Cwd, *autoMergeReq.Enabled, autoMergeReq.MergeMethod)
		}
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
	case "terminal.list.subscribe.request":
		var req struct {
			Cwd         string `json:"cwd"`
			WorkspaceID string `json:"workspaceId"`
		}
		_ = json.Unmarshal(raw, &req)
		s.subscribeTerminalDirectory(sink, req.Cwd, req.WorkspaceID)
		s.handleListTerminals(ctx, sink, raw)

	case "terminal.list.unsubscribe.request", "terminal.unsubscribe.request":
		// `terminal.list.unsubscribe.request` (plural) drops every subscription for this socket;
		// `terminal.unsubscribe.request` names one terminal.
		var unsubReq struct {
			TerminalID string `json:"terminalId"`
			// The plural form drops every subscription for a workspace or directory, which is what
			// a closing panel needs — it does not track individual terminal ids.
			Cwd         string `json:"cwd"`
			WorkspaceID string `json:"workspaceId"`
		}
		_ = json.Unmarshal(raw, &unsubReq)
		if msgType == "terminal.list.unsubscribe.request" {
			// Scoped when the client names a workspace or directory: a panel closing should not
			// unsubscribe terminals in a panel that is still open.
			if unsubReq.WorkspaceID != "" || unsubReq.Cwd != "" {
				s.releaseTerminalSubscriptionsForScope(sink, unsubReq.WorkspaceID, unsubReq.Cwd)
				s.releaseTerminalDirectorySubscriptions(sink, unsubReq.Cwd, unsubReq.WorkspaceID)
			} else {
				s.releaseTerminalSubscriptions(sink, "")
				s.releaseTerminalDirectorySubscriptions(sink, "", "")
			}
			payload := map[string]any{
				"requestId": base.RequestID,
				"cwd":       unsubReq.Cwd,
			}
			if unsubReq.WorkspaceID != "" {
				payload["workspaceId"] = unsubReq.WorkspaceID
			}
			_ = s.sendSessionMsg(ctx, sink, "terminal.list.unsubscribe.response", payload)
		} else {
			s.releaseTerminalSubscriptions(sink, unsubReq.TerminalID)
			_ = s.sendSessionMsg(ctx, sink, "terminal.unsubscribe.response", map[string]any{
				"requestId":  base.RequestID,
				"terminalId": unsubReq.TerminalID,
			})
		}
		return

	case "terminal.input.request":
		var req struct {
			TerminalID string `json:"terminalId"`
			RequestID  string `json:"requestId"`
			Message    *struct {
				DefaultColors *terminal.DefaultColors `json:"defaultColors"`
				Type          string                  `json:"type"`
				Data          string                  `json:"data"`
				Rows          int                     `json:"rows"`
				Cols          int                     `json:"cols"`
				Row           int                     `json:"row"`
				Col           int                     `json:"col"`
				Button        int                     `json:"button"`
				Action        string                  `json:"action"`
				Intent        string                  `json:"intent"`
			} `json:"message"`
		}
		_ = json.Unmarshal(raw, &req)
		var message *terminalInput
		if req.Message != nil {
			message = &terminalInput{
				DefaultColors: req.Message.DefaultColors,
				Type:          req.Message.Type,
				Data:          req.Message.Data,
				Rows:          req.Message.Rows,
				Cols:          req.Message.Cols,
				Row:           req.Message.Row,
				Col:           req.Message.Col,
				Button:        req.Message.Button,
				Action:        req.Message.Action,
				Intent:        req.Message.Intent,
			}
		}
		if err := s.commands().sendTerminalInput(req.TerminalID, message, sink); err != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestId": req.RequestID, "requestType": "terminal.input.request", "error": err.Error(), "code": "handler_error"})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "terminal.input.response", map[string]any{
			"requestId":  req.RequestID,
			"terminalId": req.TerminalID,
		})

	case "terminal.kill.request":
		var req protocoldto.KillTerminalRequest
		_ = json.Unmarshal(raw, &req)
		if req.Type != "" && req.Type != "terminal.kill.request" {
			return
		}
		success := s.commands().killTerminal(req.TerminalId) == nil
		_ = s.sendSessionMsg(ctx, sink, "terminal.kill.response", map[string]any{
			"terminalId": req.TerminalId,
			"success":    success,
			"requestId":  req.RequestId,
		})

	case "terminal.capture.request":
		var capReq protocoldto.CaptureTerminalRequest
		_ = json.Unmarshal(raw, &capReq)
		if capReq.Type != "" && capReq.Type != "terminal.capture.request" {
			return
		}
		stripAnsi := true
		if capReq.StripAnsi != nil {
			stripAnsi = *capReq.StripAnsi
		}
		captured, found := s.queries().captureTerminal(capReq.TerminalId, terminalCaptureQuery{
			Start:     capReq.Start,
			End:       capReq.End,
			StripANSI: stripAnsi,
		})
		if !found {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId":   capReq.RequestId,
				"requestType": "terminal.capture.request",
				"code":        "handler_error",
				"error":       "Terminal not found",
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "terminal.capture.response", map[string]any{
			"terminalId": capReq.TerminalId,
			"lines":      captured.Lines,
			"totalLines": captured.TotalLines,
			"requestId":  capReq.RequestId,
		})

	case "terminal.rename.request":
		// Without reading the name there is nothing to rename to; the response claimed success
		// while the title stayed as it was.
		var renameReq protocoldto.RenameTerminalRequest
		_ = json.Unmarshal(raw, &renameReq)
		if renameReq.Type != "" && renameReq.Type != "terminal.rename.request" {
			return
		}
		name := strings.TrimSpace(renameReq.Title)
		found := false
		cwd, workspaceID := "", ""
		if name != "" {
			var session *terminal.Session
			s.mu.Lock()
			if slot, ok := s.terminalSlotsByID[renameReq.TerminalId]; ok {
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
			"requestId": renameReq.RequestId,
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
	case "agent.clear_attention.request":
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
			_, err := s.clearClientAttention(ctx, sink, id)
			var rec *store.AgentRecord
			if err == nil {
				rec, err = s.store.GetAgent(id)
			}
			if err != nil {
				_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestId": req.RequestID, "requestType": "agent.clear_attention.request", "error": err.Error(), "code": "handler_error"})
				return
			}
			if rec != nil && s.authorizationForSink(sink).Has("workspace.read") {
				agentsPayload = append(agentsPayload, s.buildAgentSnapshotPayload(*rec))
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.clear_attention.response", map[string]any{
			"requestId": req.RequestID,
			"agentId":   req.AgentID,
			"agents":    agentsPayload,
		})

	case "agent.refresh.request":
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
				"requestType": "agent.refresh.request",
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
				"requestType": "agent.refresh.request",
				"error":       err.Error(),
				"code":        "agent_refresh_failed",
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.refresh.response", map[string]any{
			"status":       "agent_refreshed",
			"agentId":      base.AgentID,
			"requestId":    base.RequestID,
			"timelineSize": len(mp.session.Timeline()),
		})

	case "agent.close_items.request":
		var req struct {
			RequestID   string   `json:"requestId"`
			AgentIDs    []string `json:"agentIds"`
			TerminalIDs []string `json:"terminalIds"`
		}
		_ = json.Unmarshal(raw, &req)
		agentResults := make([]map[string]any, 0, len(req.AgentIDs))
		for _, id := range req.AgentIDs {
			committed, archiveErr := s.archiveAgentLifecycle(ctx, id, req.RequestID)
			if archiveErr != nil {
				slog.Warn("could not archive closed agent tab", "agentId", id, "error", archiveErr)
				continue
			}
			agentResults = append(agentResults, map[string]any{
				"agentId":    id,
				"archivedAt": *committed.Root.ArchivedAt,
			})
		}
		termResults := make([]map[string]any, 0, len(req.TerminalIDs))
		for _, tid := range req.TerminalIDs {
			termResults = append(termResults, map[string]any{
				"terminalId": tid,
				"success":    true,
			})
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.close_items.response", map[string]any{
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
		var recovery any
		if prior, err := s.store.GetAgent(req.AgentID); err != nil || prior == nil {
			rewindErr = errors.New("agent unavailable")
		} else if prior.Rewind != nil {
			rewindErr = store.ErrRewindPending
			recovery = rewindView(prior.Rewind)
		} else if slices.Contains(prior.RewindReceipts, rewindDigest(req.RequestID)) {
			rewindErr = errors.New("rewind already reconciled")
		} else if mp, err := s.ensureAgentLoaded(req.AgentID); err != nil {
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
			} else {
				recovery, rewindErr = s.runRewind(ctx, sink, mp, req.RequestID, target, req.Mode)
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
			"recovery":  recovery,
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
		// The boundary the client sends came from agent.timeline.get.response, which stamps cursors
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

	case "agent.feature.set.request":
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
			owner := mp.recordSnapshot()
			values := map[string]any{featReq.FeatureID: featReq.Value}
			_, nativeFeatures := mp.session.(providers.FeatureValueApplier)
			_, nativeOptions := mp.session.(agentOptionApplier)
			if !nativeFeatures && !nativeOptions {
				for key, value := range featureValuesOf(owner) {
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
				projection := agentControlProjection{
					FeaturesApplied: true, FeatureValues: map[string]any{featReq.FeatureID: featReq.Value},
					UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
				}
				projection.EffectiveFeatures, projection.FeatureUpdates, projection.SyncFeatures = effectiveFeatureSnapshot(mp.session)
				updated, _, saveErr := s.persistAgentControlProjection(mp, owner, projection, false)
				featureErr = saveErr
				if saveErr == nil {
					s.broadcastAgentUpdate(updated)
				}
			}
		}
		accepted := featureErr == nil
		var featureErrValue any
		if featureErr != nil {
			featureErrValue = featureErr.Error()
		}
		_ = s.sendSessionMsg(ctx, sink, "agent.feature.set.response", map[string]any{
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
	case "agent.skills.get_status.request":
		s.handleSkillsGetStatus(ctx, sink, raw)
	case "agent.skills.reconcile.request":
		s.handleSkillsReconcile(ctx, sink, raw)
	case "agent.skills.uninstall.request":
		s.handleSkillsUninstall(ctx, sink, raw)
	case "agent.skills.save_selection.request":
		s.handleSkillsSaveSelection(ctx, sink, raw)

	case "provider.diagnostic.get.request":
		prov := strings.TrimSpace(base.Provider)
		if _, declared := s.providerCredentials[prov]; declared {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{"requestId": base.RequestID, "requestType": "provider.diagnostic.get.request", "error": errCredentialDenied.Error(), "code": "provider_unavailable"})
			return
		}
		// Bound the probe: resolving a command runs `--version` for each PATH candidate, and the
		// response must still arrive when a CLI hangs. The answer is the daemon's own view — a
		// hardcoded "healthy" is what hid an install the daemon could not see.
		diagCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_ = s.sendSessionMsg(ctx, sink, "provider.diagnostic.get.response", map[string]any{
			"requestId":  base.RequestID,
			"provider":   prov,
			"diagnostic": providers.BuildProviderDiagnostic(diagCtx, prov, s.piCommand, s.providerConfigFor(prov)),
		})

	case "daemon.config.set.request":
		var req configWrite
		if json.Unmarshal(raw, &req) != nil || req.Config == nil || s.protectedProviderPatch(req.Config) {
			s.sendSetDaemonConfigFailure(ctx, sink, base.RequestID, errInvalidEdit)
			return
		}
		if req.Credential != nil {
			provider, err := s.changeProviderCredential(ctx, sink, raw)
			if err != nil {
				s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, errCredentialDenied)
				return
			}
			s.sendConfigChange(ctx, sink, req.RequestID)
			if cfg, err := s.store.LoadDaemonConfigChecked(); err == nil {
				s.pushProviderSnapshot(ctx, cfg, []string{provider}, "")
			}
			return
		}
		if (req.Edit != nil || req.Profiles != nil) && (len(req.Config) != 1 || req.Config["startAtLogin"] != nil) {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, errInvalidEdit)
			return
		}
		// Password changes have their own RPC with current-password verification and session
		// eviction. A config patch that still carries an auth block must never write a password
		// or restore an auth view.
		delete(req.Config, "auth")
		// LAN access is stored as `daemon.listen`, not as the derived `network` view. Translating
		// here is what makes the toggle take effect: the next start binds the saved address.
		lanAccess, hasLANPatch := takeDaemonNetworkPatch(req.Config)
		persistedListen := s.store.PersistedListenAddr()
		if hasLANPatch {
			listen, listenErr := s.daemonListenForLAN(*lanAccess)
			if listenErr != nil {
				s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, listenErr)
				return
			}
			req.Config["listen"] = listen
			persistedListen = listen
		}
		// Relay endpoints attach without a password: relay sockets start with no authority and must
		// prove a password, device credential, invitation, or agent credential in the encrypted
		// hello. Opening LAN without a password still admits unprotected direct sessions.
		resultingListen := persistedListen
		if rawListen, ok := req.Config["listen"].(string); ok && strings.TrimSpace(rawListen) != "" {
			resultingListen = strings.TrimSpace(rawListen)
		}
		if lanOpen(mainListenValue(s.listenIntent(resultingListen))) && s.daemonPasswordHash() == "" {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, errors.New("set a password before allowing LAN access"))
			return
		}
		previousConfig, readErr := s.store.LoadDaemonConfigChecked()
		if readErr != nil {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, readErr)
			return
		}
		if raw, touched := req.Config["trustedProxies"]; touched {
			if _, err := parsePasswordProxies(raw); err != nil {
				s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, err)
				return
			}
		}
		if rawEndpoints, touched := req.Config["relayEndpoints"]; touched {
			if _, parseErr := store.ParseRelayEndpoints(rawEndpoints); parseErr != nil {
				s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, parseErr)
				return
			}
		}
		resultingConfig := store.EffectiveDaemonConfig(previousConfig, req.Config)
		if err := validateDaemonSettings(resultingConfig); err != nil {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, err)
			return
		}
		if failure := s.validateChiefSelection(resultingConfig); failure != nil {
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, failure)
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
					s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, fmt.Errorf("start at login: %w", err))
					return
				}
			}
		}
		// Hook switches are files on disk, not a live setting: snapshot the previous switches so
		// only the providers the user just toggled are written.
		if err := s.saveCheckedConfig(req, previousConfig); err != nil {
			if _, applied := req.Config["startAtLogin"].(bool); applied {
				if restoreErr := s.ApplyStartAtLogin(); restoreErr != nil {
					err = fmt.Errorf("%w; restore start at login: %v", err, restoreErr)
				}
			}
			s.sendSetDaemonConfigFailure(ctx, sink, req.RequestID, err)
			return
		}
		// Re-read instead of trusting the merge: the view has to carry the port this daemon
		// actually bound, and the password and lifecycle fields are always a fresh view.
		updated, updatedErr := s.configForSession(ctx, sink)
		if updatedErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId": req.RequestID, "requestType": "daemon.config.set.request",
				"error": updatedErr.Error(), "code": "daemon_config_invalid",
			})
			return
		}
		s.applyTerminalAgentHookChange(previousConfig, updated)
		s.ApplyRelayConfig(ctx)
		if s.chief != nil {
			if err := s.chief.ApplyConfig(); err != nil {
				log.Printf("chief config apply failed: %v", err)
			}
		}
		s.publishConfigChange(ctx, sink, req.RequestID, updated)
		// A providers edit changes the catalog every open settings sheet renders. Node pushes the
		// rebuilt snapshot from its config-apply listeners; without it the removed provider stays
		// on screen until the next manual refresh.
		if patchTouchesProviders(req.Config) {
			// A providers edit invalidates every scope, not just the host catalog: the same entry
			// decides availability in each workspace catalog too, and those carry their own cache.
			s.refreshProviderConfig(ctx, req, previousConfig)
		}

	case "daemon.config.reload.request":
		// Report what actually took effect. Three empty lists told the settings page nothing:
		// it could not distinguish "applied", "needs a restart" and "the environment owns
		// this setting, your edit is ignored".
		report, reloaded, err := s.reloadConfigReport()
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId": base.RequestID, "requestType": "daemon.config.reload.request",
				"code": "daemon_config_invalid", "error": err.Error(),
			})
			return
		}
		if reloaded.Changed {
			if reloaded.Configured {
				closeReason := "Password required"
				if reloaded.PreviousConfigured {
					closeReason = "Incorrect password"
				}
				_ = s.evictPasswordSessionsSerialized(nil, closeReason)
				if s.networkTunnel != nil {
					s.networkTunnel.revokeUnprotected(struct {
						relayOnly       bool
						exceptSessionID string
					}{relayOnly: false, exceptSessionID: ""})
				}
				if s.access != nil {
					_, change := s.access.recordPasswordLoginChange()
					if change != nil {
						s.accessControl.apply(change)
					}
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
		report["requestId"] = base.RequestID
		_ = s.sendSessionMsg(ctx, sink, "daemon.config.reload.response", report)

	case "daemon.update.get_state.request":
		s.handleDaemonUpdateGetState(ctx, sink, raw)

	case "daemon.update.check.request":
		s.handleDaemonUpdateCheck(ctx, sink, raw)

	case "daemon.update.check_and_install.request":
		s.handleDaemonUpdateCheckAndInstall(ctx, sink, raw)

	case "daemon.update.install.request":
		s.handleDaemonUpdateInstall(ctx, sink, raw)

	case "daemon.restart.request", "daemon.shutdown.request":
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
		restart := msgType == "daemon.restart.request"
		status := "shutdown_requested"
		responseType := "daemon.shutdown.response"
		if restart {
			status = "restart_requested"
			responseType = "daemon.restart.response"
		}
		s.requestControlAfterAck(ControlRequest{Restart: restart, Reason: reason}, func() {
			_ = s.sendSessionMsg(ctx, sink, responseType, map[string]any{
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

func rewindCapabilitiesForSession(session providers.ManagedSession) providers.RewindCapabilities {
	var declared providers.RewindCapabilities
	if capable, ok := session.(interface {
		RewindCapabilities() providers.RewindCapabilities
	}); ok {
		declared = capable.RewindCapabilities()
	} else if capable, ok := session.(interface {
		RewindSupport() (conversation, files, both bool)
	}); ok {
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
func (s *Server) rewindConversation(ctx context.Context, mp *managedAgent, target, mode string) error {
	return s.applyRewind(ctx, mp, target, mode, nil)
}

func (s *Server) applyRewind(ctx context.Context, mp *managedAgent, target, mode string, op *rewindOperation) error {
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
	capabilities := rewindCapabilitiesForSession(mp.session)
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
		if err := op.begin(retained); err != nil {
			return err
		}
		if err := nativeFiles.RewindFiles(ctx, entryID); err != nil {
			return err
		}
		return nil
	}

	if op != nil && mode == "both" && !hasCombined && !scoped {
		op.result.Files = "unchanged"
	}
	if err := op.begin(retained); err != nil {
		return err
	}
	// Providers with a combined primitive keep the old session alive until native file rewind
	// succeeds, then commit the prepared conversation replacement.
	if mode == "both" {
		if hasCombined {
			if err := combined.RewindConversationAndFiles(ctx, entryID); err != nil {
				return err
			}
			op.applied(true)
			mp.retainTimeline(retained)
			if s.store != nil {
				if err := s.syncPiPersistenceChecked(mp); err != nil {
					return fmt.Errorf("rewind succeeded but saving the replacement session failed: %w", err)
				}
			}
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
	op.applied(scoped && mode == "both")
	mp.retainTimeline(retained)
	// A fork changes the native handle. Do not report success until the replacement handle is durable.
	if s.store != nil {
		if err := s.syncPiPersistenceChecked(mp); err != nil {
			return fmt.Errorf("rewind succeeded but saving the replacement session failed: %w", err)
		}
	}
	var fileErr error
	if mode == "both" && !scoped && hasNativeFiles {
		if op != nil {
			if err := op.beforeFiles(); err != nil {
				return err
			}
		}
		fileErr = nativeFiles.RewindFiles(ctx, entryID)
	}
	if fileErr != nil {
		if op != nil && !errors.Is(fileErr, context.DeadlineExceeded) && !errors.Is(fileErr, context.Canceled) {
			op.result.Files = "failed"
		}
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
	config, revision, err := s.store.LoadProviderEditConfig()
	if err != nil {
		return nil, err
	}
	cfg := withLifecycleSettingsView(config)
	delete(cfg, "providerCredentials")
	cfg["providerRevision"] = revision
	cfg["providerBases"] = providers.RegisteredProviderIDs()
	for _, field := range s.providerCredentials {
		cfg, _ = field.publicConfig(cfg)
	}
	// Hand edits can leave an invalid value on disk even under a valid environment override.
	if raw, present := cfg["trustedProxies"]; present {
		if _, err := parsePasswordProxies(raw); err != nil {
			delete(cfg, "trustedProxies")
		}
	}
	listen, _ := cfg["listen"].(string)
	cfg = withDaemonNetworkView(cfg, s.listenIntent(strings.TrimSpace(listen)))
	return withDaemonRelayConfigView(cfg)
}

// sendSetDaemonConfigFailure answers a rejected config write with the unchanged view. If that
// view itself cannot be loaded, the write fails explicitly instead of masking the broken config
// as an empty one.
func (s *Server) sendSetDaemonConfigFailure(ctx context.Context, sink frameSink, requestID string, failure error) {
	view, err := s.configForSession(ctx, sink)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": requestID, "requestType": "daemon.config.set.request",
			"error": fmt.Sprintf("%s (settings could not be loaded: %v)", failure, err),
			"code":  "daemon_config_invalid",
		})
		return
	}
	payload := map[string]any{
		"requestId": requestID,
		"config":    view,
		"error":     failure.Error(),
	}
	if details := providerValidationDetails(failure); details != nil {
		payload["providerError"] = details
	}
	_ = s.sendSessionMsg(ctx, sink, "daemon.config.set.response", payload)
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
