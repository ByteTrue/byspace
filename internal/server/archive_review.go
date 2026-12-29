package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const archiveCommitOperation = "workspace.archive.commit.request"

var errReviewChanged = errors.New("Archive impact changed. Review it again before continuing.")

// An unknown revision or a missing field on a reviewed command must never
// fall through to the unconditional command used by noninteractive callers.
func parseArchiveReview(raw json.RawMessage, commit bool) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", err
	}
	for key := range fields {
		switch key {
		case "type", "requestId", "archiveRequestId", "workspaceId", "projectId", "force", "review":
		default:
			return "", errors.New("Unexpected archive request field")
		}
	}
	data, ok := fields["review"]
	if !commit && !ok {
		return "", nil
	}
	var review string
	if commit && json.Unmarshal(data, &review) == nil {
		if b, err := hex.DecodeString(review); err == nil && len(b) == sha256.Size {
			return review, nil
		}
	}
	return "", errors.New("Invalid archive review")
}

// Preview has no route into the mutation queue. Only its dedicated response
// can supply the revision required by a reviewed commit.
func (s *Server) handleArchivePreview(ctx context.Context, sink frameSink, kind string, raw json.RawMessage) {
	var req struct {
		Type        string `json:"type"`
		RequestID   string `json:"requestId"`
		WorkspaceID string `json:"workspaceId"`
		ProjectID   string `json:"projectId"`
	}
	var impact *archiveImpact
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(&req)
	isWorkspace := kind == "workspace.archive.preview.request"
	validTarget := req.ProjectID != "" && req.WorkspaceID == ""
	if isWorkspace {
		validTarget = req.WorkspaceID != "" && req.ProjectID == ""
	}
	if err == nil && (req.Type != kind || req.RequestID == "" || !validTarget) {
		err = errors.New("Invalid archive preview")
	}
	if err == nil {
		scope := s.scopeCheckerForRequest(ctx, sink)
		if isWorkspace {
			impact, err = s.previewWorkspaceArchive(ctx, req.WorkspaceID, scope)
		} else {
			var plan store.ArchivePlan
			plan, err = s.planProjectRemoval(req.ProjectID, scope, raw)
			if err == nil {
				impact, err = s.inspectArchive(ctx, plan, scope)
			}
		}
	}
	payload := map[string]any{"requestId": req.RequestID, "error": nil}
	if err != nil {
		payload["error"] = err.Error()
	} else {
		payload["impact"] = impact
	}
	if isWorkspace {
		_ = s.sendSessionMsg(ctx, sink, "workspace.archive.preview.response", payload)
	} else {
		_ = s.sendSessionMsg(ctx, sink, "project.remove.preview.response", payload)
	}
}

type archiveImpact struct {
	Revision   string            `json:"revision"`
	Workspaces []workspaceImpact `json:"workspaces"`
}

type workspaceImpact struct {
	WorkspaceID string `json:"workspaceId"`
	Name        string `json:"name"`
	Agents      int    `json:"agents"`
	Running     int    `json:"running"`
	Terminals   int    `json:"terminals"`
	Dirty       bool   `json:"dirty"`
	Shared      bool   `json:"shared"`
	Dispose     bool   `json:"dispose"`
	checkout    string
}

// Only expose the selected Workspaces and aggregate counts. Writer identities
// and checkout details stay on the host and invalidate a stale confirmation.
func (s *Server) inspectArchive(ctx context.Context, plan store.ArchivePlan, scope *scopeChecker) (*archiveImpact, error) {
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return nil, err
	}
	impact := &archiveImpact{Workspaces: make([]workspaceImpact, 0, len(plan.Workspaces))}
	revision := sha256.New()
	encode := json.NewEncoder(revision)
	if plan.Project != nil {
		_ = encode.Encode([]string{plan.Project.ProjectID, plan.Project.RootPath, plan.Project.DisplayName, plan.Project.CreatedAt})
	}
	selected := make(map[string]bool, len(plan.Agents))
	for _, a := range plan.Agents {
		if scope != nil && !scope.allowsAgentRecord(a) {
			return nil, errors.New("Cannot inspect this Workspace")
		}
		selected[a.ID] = true
	}
	targets := slices.Clone(plan.Workspaces)
	slices.SortFunc(targets, func(a, b store.WorkspaceRecord) int { return strings.Compare(a.WorkspaceID, b.WorkspaceID) })
	for _, w := range targets {
		item := workspaceImpact{WorkspaceID: w.WorkspaceID, Name: w.DisplayName}
		owned := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), w.Cwd)
		root := w.Cwd
		if owned.Owned {
			root = owned.Path
		}
		if scope != nil && (!scope.allowsWorkspaceFields(w.WorkspaceID, w.ProjectID, w.Cwd) || !scope.allowsPath(root)) {
			return nil, errors.New("Cannot inspect this Workspace")
		}
		s.setupRunsMu.Lock()
		settingUp := s.setupRuns[w.WorkspaceID] != nil
		s.setupRunsMu.Unlock()
		if settingUp {
			return nil, errors.New("Workspace setup is running. Try again when it finishes.")
		}
		others := slices.DeleteFunc(slices.Clone(records), func(r store.WorkspaceRecord) bool { return r.WorkspaceID == w.WorkspaceID })
		item.Shared = worktreeStillReferenced(others, root)
		if owned.Owned && workspace.IsWorktreeCheckoutPresent(root) && !w.IsScheduledLocalRun() {
			item.Dispose = plan.Project == nil && !item.Shared
			if item.Dispose {
				if err := s.checkWritersExcept(checkoutReferences(root, removeWorktreeTarget), w.WorkspaceID, selected); err != nil {
					return nil, errReviewChanged
				}
			}
			item.checkout, item.Dirty, err = inspectArchiveCheckout(ctx, root, item.Dispose)
			if err != nil {
				return nil, errors.New("Cannot inspect Worktree changes. Check the checkout and retry.")
			}
		}
		var writers []string
		for _, a := range plan.Agents {
			if a.WorkspaceID != w.WorkspaceID {
				continue
			}
			item.Agents++
			s.mu.Lock()
			mp := s.agents[a.ID]
			busy := mp != nil && (mp.admittedPrompts > 0 || mp.transition.Load() != nil)
			s.mu.Unlock()
			runtimeID, turnID := "", ""
			if mp != nil {
				runtimeID = mp.runtimeID
				latest, _ := mp.turns.lookup("")
				if latest.state == turnRunning {
					busy = true
					turnID = latest.id
				}
			}
			if busy {
				item.Running++
			}
			writers = append(writers, fmt.Sprintf("agent:%s:%s:%t:%s", a.ID, runtimeID, busy, turnID))
		}
		type terminalLocation struct{ id, cwd string }
		var terminals []terminalLocation
		s.mu.Lock()
		for _, term := range s.terminals {
			if term.WorkspaceID == w.WorkspaceID {
				terminals = append(terminals, terminalLocation{term.ID, term.Cwd})
			}
		}
		s.mu.Unlock()
		for _, term := range terminals {
			if scope != nil && !scope.allowsTerminalFields(term.id, w.WorkspaceID, term.cwd) {
				return nil, errors.New("Cannot inspect this Workspace")
			}
			item.Terminals++
			writers = append(writers, "terminal:"+term.id)
		}
		slices.Sort(writers)
		_ = encode.Encode([]any{w.ProjectID, w.Cwd, w.CreatedAt, w.ScheduledRunID, w.UntrustedSource, w.ApprovedSource, root, item.checkout, item, writers})
		impact.Workspaces = append(impact.Workspaces, item)
	}
	impact.Revision = hex.EncodeToString(revision.Sum(nil))
	return impact, nil
}

// Porcelain v2 includes HEAD and index object IDs. A second edit to the
// same dirty file leaves its status unchanged, so include the worktree bytes.
func inspectArchiveCheckout(ctx context.Context, path string, dispose bool) (string, bool, error) {
	identity := ""
	if dispose {
		var err error
		identity, err = reviewedCheckoutIdentity(ctx, path)
		if err != nil {
			return "", false, err
		}
	}
	status, err := workspace.GitRawOutput(ctx, path, "-c", "core.fsmonitor=false", "status", "--porcelain=v2", "--branch", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return "", false, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return "", false, err
	}
	defer root.Close()
	digest := sha256.New()
	io.WriteString(digest, identity)
	io.WriteString(digest, status)
	dirty := false
	for line := range strings.SplitSeq(status, "\x00") {
		if line == "" || line[0] == '#' {
			continue
		}
		dirty = true
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		fields := strings.SplitN(line, " ", 9)
		var name string
		switch {
		case strings.HasPrefix(line, "? "):
			name = line[2:]
		case len(fields) == 9 && fields[0] == "1":
			name = fields[8]
		default:
			return "", false, errors.New("unresolved worktree changes")
		}
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) && fields[0] == "1" && strings.Contains(fields[1], "D") {
			continue
		}
		if err != nil {
			return "", false, err
		}
		if !info.Mode().IsRegular() {
			return "", false, errors.New("cannot verify changed file")
		}
		f, err := root.Open(name)
		if err != nil {
			return "", false, err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, f)
		f.Close()
		if err != nil {
			return "", false, err
		}
		digest.Write(sum.Sum(nil))
	}
	return hex.EncodeToString(digest.Sum(nil)), dirty, nil
}

func (s *Server) previewWorkspaceArchive(ctx context.Context, id string, scope *scopeChecker) (*archiveImpact, error) {
	w, ok, err := s.queries().workspaceRecord(id)
	if err != nil {
		return nil, err
	}
	if !ok || w.ArchivedAt != nil {
		return nil, errors.New("Workspace unavailable")
	}
	plan, err := s.store.PlanWorkspaceArchive([]store.WorkspaceRecord{w}, nil)
	if err != nil {
		return nil, err
	}
	return s.inspectArchive(ctx, plan, scope)
}

// Set the cleanup decision only after the selected Agents are reserved. A
// retained shared checkout cannot become disposable while shutdown runs.
type archiveReview struct {
	scope    *scopeChecker
	revision string
	discard  bool
	dispose  bool
	checkout string
}

func (s *Server) checkArchiveReview(ctx context.Context, plan store.ArchivePlan, review *archiveReview) error {
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return err
	}
	var current []store.WorkspaceRecord
	for _, w := range records {
		if w.ArchivedAt != nil {
			continue
		}
		if plan.Project != nil {
			if w.ProjectID == plan.Project.ProjectID {
				current = append(current, w)
			}
		} else if w.WorkspaceID == plan.Workspaces[0].WorkspaceID {
			current = append(current, w)
		}
	}
	fresh, err := s.store.PlanWorkspaceArchive(current, plan.Project)
	if err != nil {
		return err
	}
	impact, err := s.inspectArchive(ctx, fresh, review.scope)
	if err != nil {
		return err
	}
	if impact.Revision != review.revision {
		return errReviewChanged
	}
	if plan.Project == nil {
		if len(impact.Workspaces) != 1 {
			return errReviewChanged
		}
		item := impact.Workspaces[0]
		if review.discard != (item.Dispose && item.Dirty) {
			return errReviewChanged
		}
		review.dispose = item.Dispose
		review.checkout = item.checkout
	}
	return nil
}

func (target worktreeCleanupTarget) checkRevision(ctx context.Context) error {
	if _, err := os.Stat(target.path); os.IsNotExist(err) {
		return nil
	}
	if target.head.commit != "" {
		head, err := readArchiveHead(ctx, target.path)
		if err != nil || head != target.head {
			return errReviewChanged
		}
	}
	if target.checkout == "" {
		return nil
	}
	current, _, err := inspectArchiveCheckout(ctx, target.path, true)
	if err != nil || current != target.checkout {
		return errReviewChanged
	}
	return nil
}

// A reviewed discard may remove dirty files, never a Git lock or a
// directory that is no longer a registered linked Worktree.
func reviewedCheckoutIdentity(ctx context.Context, path string) (string, error) {
	listing, err := workspace.GitRawOutput(ctx, path, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return "", err
	}
	for index, entry := range strings.Split(listing, "\x00\x00") {
		fields := strings.Split(entry, "\x00")
		registered, ok := strings.CutPrefix(fields[0], "worktree ")
		if index == 0 || !ok || !pathutil.AreEquivalent(registered, path) {
			continue
		}
		for _, field := range fields {
			if field == "locked" || strings.HasPrefix(field, "locked ") || strings.HasPrefix(field, "prunable") {
				return "", errReviewChanged
			}
		}
		root, err := archiveFileID(path)
		if err != nil {
			return "", err
		}
		gitFile, err := archiveFileID(filepath.Join(path, ".git"))
		if err != nil {
			return "", err
		}
		return fmt.Sprint(root, gitFile, entry), nil
	}
	return "", errReviewChanged
}
