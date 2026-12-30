package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func (s *Server) handleWorkspaceBase(ctx context.Context, sink frameSink, kind string, raw json.RawMessage) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var id, requestID string
	var selection *string
	var list bool
	var err error
	if kind == "workspace.base.set.request" {
		var req protocoldto.WorkspaceBaseSetRequest
		err = decoder.Decode(&req)
		id, requestID, selection = req.WorkspaceId, req.RequestId, &req.BaseRef
	} else {
		var req protocoldto.WorkspaceBaseGetRequest
		err = decoder.Decode(&req)
		id, requestID, list = req.WorkspaceId, req.RequestId, req.IncludeRefs
	}
	payload := map[string]any{"requestId": requestID, "error": nil}
	if err != nil || id == "" || requestID == "" {
		err = errors.New("invalid workspace base request")
	} else {
		err = s.workspaceBase(ctx, sink, kind, raw, id, selection, list, payload)
	}
	if err != nil {
		payload["error"] = err.Error()
	}
	if kind == "workspace.base.set.request" {
		_ = s.sendSessionMsg(ctx, sink, "workspace.base.set.response", payload)
	} else {
		_ = s.sendSessionMsg(ctx, sink, "workspace.base.get.response", payload)
	}
}

func (s *Server) workspaceBase(ctx context.Context, sink frameSink, kind string, raw json.RawMessage, id string, selection *string, list bool, payload map[string]any) error {
	denied := errors.New("an active managed Worktree is required")
	ws := s.findWorkspaceRecord(id)
	if ws == nil || ws.MainRepoRoot == nil {
		return denied
	}
	cwd, main := ws.Cwd, *ws.MainRepoRoot
	check := func() error {
		session := s.sessionContextForSink(sink)
		principal := session.Principal()
		if !principal.Authorization().AllowsRequest(kind, raw) {
			return errors.New("permission denied")
		}
		if scope := s.newScopeChecker(principal.Scope()); scope != nil && !scope.allowsWorkspaceLocation(id, cwd) {
			return errors.New("permission denied")
		}
		current := s.findWorkspaceRecord(id)
		if current == nil || !current.IsActiveOrdinary() || current.Kind != "worktree" || !current.IsBySpaceOwnedWorktree ||
			current.Cwd != cwd || current.MainRepoRoot == nil || *current.MainRepoRoot != main ||
			current.WorktreeRoot == nil || *current.WorktreeRoot != cwd {
			return denied
		}
		owner := workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), cwd)
		if !owner.Owned || !pathutil.AreEquivalent(owner.Path, cwd) {
			return denied
		}
		if !s.requestAccessCurrent(ctx) {
			return errors.New("permission denied")
		}
		return ctx.Err()
	}
	if err := check(); err != nil {
		return err
	}
	run := func() error {
		dir, err := workspace.LinkedMetadataDir(ctx, cwd, main)
		if err != nil {
			return err
		}
		var refs []string
		if list {
			refs, err = workspace.ComparisonRefs(ctx, cwd)
			if err != nil {
				return errors.New("cannot read comparison branches")
			}
		}
		base, err := workspace.ComparisonBase(ctx, cwd, dir, selection, func() error {
			current, err := workspace.LinkedMetadataDir(ctx, cwd, main)
			if err != nil || current != dir {
				return denied
			}
			return check()
		})
		if err != nil {
			return err
		}
		payload["baseRef"], payload["baseRefName"] = base.Ref, base.Name
		if list {
			payload["refs"] = refs
		}
		return nil
	}
	if selection == nil {
		return run()
	}
	err := s.withWorktreeLifecycle(cwd, func() error {
		return workspace.WithCheckoutMutation(ctx, cwd, run)
	})
	if err != nil {
		return err
	}
	s.diffEngine.InvalidateCwd(cwd)
	s.broadcastCheckoutStatusUpdate(context.WithoutCancel(ctx), cwd)
	s.checkoutTracker.refreshCheckoutDiffStat(context.WithoutCancel(ctx), cwd)
	s.notePRStatusCheckoutChanged(cwd)
	return nil
}
