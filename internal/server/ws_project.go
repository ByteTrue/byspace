package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
	"github.com/ByteTrue/byspace/internal/workspace/dirstream"
)

func expandUserPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "~" || strings.HasPrefix(filepath.ToSlash(trimmed), "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			if trimmed == "~" {
				return h
			}
			return filepath.Join(h, trimmed[2:])
		}
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		return abs
	}
	return trimmed
}

func (s *Server) handleProjectAdd(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &req)
	cwd := expandUserPath(req.Cwd)
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		_ = s.sendSessionMsg(ctx, sink, "project.add.response", map[string]any{
			"requestId": req.RequestID,
			"project":   nil,
			"error":     "Directory not found: " + cwd,
			"errorCode": "directory_not_found",
		})
		return
	}
	if session, ok := requestSessionContextFrom(ctx); ok && !s.accessCurrent(session) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "project.add.request",
			"error": "Session access changed", "code": "access_denied",
		})
		return
	}
	// Add project creates a project, not a workspace (Node: findOrCreateProjectForDirectory).
	prj, err := s.store.FindOrCreateProjectForDirectory(cwd)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "project.add.response", map[string]any{
			"requestId": req.RequestID,
			"project":   nil,
			"error":     err.Error(),
			"errorCode": nil,
		})
		return
	}
	desc := s.projectDescriptor(prj)
	_ = s.sendSessionMsg(ctx, sink, "project.add.response", map[string]any{
		"requestId": req.RequestID,
		"project":   desc,
		"error":     nil,
		"errorCode": nil,
	})
	s.broadcastProjectUpsert(desc)
}

// announceProject sends the project descriptor to every client.
//
// The directory replica keys the sidebar by project: a workspace upsert only adds a row when its
// project is already known, so a project that a create request just minted stays invisible until
// the next full refetch. Node's project registry publishes the mutation for the same reason.
func (s *Server) announceProject(prj store.ProjectRecord) {
	if prj.ArchivedAt != nil {
		return
	}
	s.broadcastProjectUpsert(s.projectDescriptor(prj))
}

func (s *Server) handleProjectCreateDirectory(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID  string `json:"requestId"`
		ParentPath string `json:"parentPath"`
		Name       string `json:"name"`
	}
	_ = json.Unmarshal(raw, &req)
	parentPath := strings.TrimSpace(req.ParentPath)
	// Validate the name by the node rules before touching the filesystem: an absolute path, a
	// drive letter or `..` would otherwise create a directory outside the chosen parent.
	if err := ValidateProjectDirectoryName(req.Name); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "project.create_directory.response", map[string]any{
			"requestId":     req.RequestID,
			"directoryPath": nil,
			"project":       nil,
			"error":         err.Error(),
			"errorCode":     "invalid_name",
		})
		return
	}
	name := req.Name
	parent := expandUserPath(parentPath)
	// The parent must already exist: `MkdirAll` would silently create a whole tree for a typo.
	if info, statErr := os.Stat(parent); statErr != nil || !info.IsDir() {
		_ = s.sendSessionMsg(ctx, sink, "project.create_directory.response", map[string]any{
			"requestId":     req.RequestID,
			"directoryPath": nil,
			"project":       nil,
			"error":         "Parent directory does not exist",
			"errorCode":     "parent_directory_not_found",
		})
		return
	}
	target := filepath.Join(parent, name)
	if _, err := os.Stat(target); err == nil {
		_ = s.sendSessionMsg(ctx, sink, "project.create_directory.response", map[string]any{
			"requestId":     req.RequestID,
			"directoryPath": nil,
			"project":       nil,
			"error":         "Directory already exists",
			"errorCode":     "directory_exists",
		})
		return
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		code := "filesystem_error"
		if os.IsPermission(err) {
			code = "permission_denied"
		}
		_ = s.sendSessionMsg(ctx, sink, "project.create_directory.response", map[string]any{
			"requestId":     req.RequestID,
			"directoryPath": nil,
			"project":       nil,
			"error":         err.Error(),
			"errorCode":     code,
		})
		return
	}
	// Creating the directory registers a project; the workspace appears when the user opens it.
	prj, err := s.store.FindOrCreateProjectForDirectory(target)
	if err != nil {
		// Roll back: leaving an empty directory behind after a failed registration is a mess
		// the user has to clean up, and the response says the operation failed.
		rollbackErr := os.Remove(target)
		msg := fmt.Sprintf("Failed to register project: %v", err)
		if rollbackErr != nil {
			msg += fmt.Sprintf(" (and could not remove %s: %v)", target, rollbackErr)
		}
		_ = s.sendSessionMsg(ctx, sink, "project.create_directory.response", map[string]any{
			"requestId":     req.RequestID,
			"directoryPath": target,
			"project":       nil,
			"error":         msg,
			"errorCode":     "registration_failed",
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "project.create_directory.response", map[string]any{
		"requestId":     req.RequestID,
		"directoryPath": target,
		"project":       s.projectDescriptor(prj),
		"error":         nil,
		"errorCode":     nil,
	})
}

func (s *Server) handleProjectRename(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.ProjectRenameRequest
	_ = json.Unmarshal(raw, &req)
	if req.Type != "" && req.Type != "project.rename.request" {
		return
	}
	customName := req.CustomName.Value
	updated, err := s.store.UpdateProject(req.ProjectId, func(p *store.ProjectRecord) error {
		var next *string
		if customName != nil && strings.TrimSpace(*customName) != "" {
			trimmed := strings.TrimSpace(*customName)
			next = &trimmed
		}
		p.CustomName = next
		p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return nil
	})
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "project.rename.response", map[string]any{
			"requestId":  req.RequestId,
			"projectId":  req.ProjectId,
			"accepted":   false,
			"customName": nil,
			"error":      err.Error(),
		})
		return
	}
	if updated == nil {
		_ = s.sendSessionMsg(ctx, sink, "project.rename.response", map[string]any{
			"requestId":  req.RequestId,
			"projectId":  req.ProjectId,
			"accepted":   false,
			"customName": nil,
			"error":      "Project not found",
		})
		return
	}
	// The response only answers the caller. Without the broadcast the sidebar keeps the old name until a
	// full refetch, so renaming a project looked like it did nothing.
	s.broadcastProjectUpsert(s.projectDescriptor(*updated))
	_ = s.sendSessionMsg(ctx, sink, "project.rename.response", map[string]any{
		"requestId":  req.RequestId,
		"projectId":  req.ProjectId,
		"accepted":   true,
		"customName": updated.CustomName,
		"error":      nil,
	})
}

func (s *Server) planProjectRemoval(projectID string, scope *scopeChecker, raw json.RawMessage) (store.ArchivePlan, error) {
	// Project removal also requires access to every Workspace in the Project.
	if ok, reason := s.scopeAllowsChecker(scope, "project.remove.request", raw); !ok {
		return store.ArchivePlan{}, errors.New(reason)
	}
	// Read both registries before touching native or local state so a corrupt store is
	// reported without partially tearing down the project.
	projects, err := s.store.ListProjects()
	if err != nil {
		return store.ArchivePlan{}, fmt.Errorf("list projects: %w", err)
	}
	var project store.ProjectRecord
	found := false
	for _, p := range projects {
		if p.ProjectID == projectID {
			project = p
			found = true
			break
		}
	}
	if !found {
		return store.ArchivePlan{}, store.ErrProjectNotFound
	}
	workspaces, err := s.store.ListWorkspaces()
	if err != nil {
		return store.ArchivePlan{}, fmt.Errorf("list workspaces: %w", err)
	}
	removed := make([]store.WorkspaceRecord, 0)
	for _, w := range workspaces {
		if w.ProjectID == projectID && w.ArchivedAt == nil {
			w.ArchiveRequestID = ""
			removed = append(removed, w)
		}
	}

	return s.store.PlanWorkspaceArchive(removed, &project)
}

func (s *Server) handleProjectRemove(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var dto protocoldto.ProjectRemoveRequest
	decodeErr := json.Unmarshal(raw, &dto)
	review, reviewErr := parseArchiveReview(raw, dto.Type == "project.remove.commit.request")
	if decodeErr != nil || reviewErr != nil {
		s.rejectProjectRemove(ctx, sink, dto, errors.New("invalid project removal request"))
		return
	}
	if dto.Type != "" && dto.Type != "project.remove.request" && dto.Type != "project.remove.commit.request" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	scope := s.scopeCheckerForRequest(ctx, sink)
	plan, err := s.planProjectRemoval(dto.ProjectId, scope, raw)
	if err != nil {
		s.rejectProjectRemove(ctx, sink, dto, err)
		return
	}
	var guard *archiveReview
	if review != "" {
		release, err := s.reserveArchiveWriters(plan)
		if err != nil {
			s.rejectProjectRemove(ctx, sink, dto, err)
			return
		}
		defer release()
		guard = &archiveReview{revision: review, scope: scope}
	}
	saved, err := s.commitReviewedArchive(ctx, plan, now, guard)
	if err != nil {
		s.rejectProjectRemove(ctx, sink, dto, err)
		return
	}
	archivedWS := make([]string, 0, len(saved.Workspaces))
	for _, ws := range saved.Workspaces {
		archivedWS = append(archivedWS, ws.WorkspaceID)
	}
	// Node deletes the removed project's custom icon with it.
	if err := s.store.RemoveProjectCustomIcon(dto.ProjectId); err != nil {
		log.Printf("project remove: remove custom icon failed for project %s: %v", dto.ProjectId, err)
	}
	s.projectIcons.Delete(dto.ProjectId)

	// The response alone is not enough: a removal the client is not told about leaves the sidebar showing a project the
	// daemon has archived, which reads as the click doing nothing.
	// No `projectId` here: the client dispatches a workspace update on `"projectId" in delta`, and
	// a payload carrying it is read as a project removal, which then skips the per-workspace cleanup
	// the remove branch does (see internal/server/ws_archive_updates.go). `removedProjectId` is the
	// field the protocol declares for "the project went with it".
	for _, wsID := range archivedWS {
		wsID := wsID
		s.broadcastDirectoryUpdate("workspace_update", func(includeSequence bool) map[string]any {
			return s.directory.SequenceWorkspaceUpdate(map[string]any{
				"kind":             "remove",
				"id":               wsID,
				"removedProjectId": dto.ProjectId,
			}, nil, wsID, includeSequence)
		})
	}
	if len(archivedWS) == 0 {
		s.broadcastProjectRemoved(dto.ProjectId, nil)
	}

	s.sendProjectRemoval(ctx, sink, dto.Type, map[string]any{
		"requestId":           dto.RequestId,
		"projectId":           dto.ProjectId,
		"accepted":            true,
		"removedWorkspaceIds": archivedWS,
		"cleanupIncomplete":   saved.shutdownErr != nil,
		"error":               nil,
	})
}

func (s *Server) sendProjectRemoval(ctx context.Context, sink frameSink, kind string, payload map[string]any) {
	if kind == "project.remove.commit.request" {
		_ = s.sendSessionMsg(ctx, sink, "project.remove.commit.response", payload)
	} else {
		_ = s.sendSessionMsg(ctx, sink, "project.remove.response", payload)
	}
}

func (s *Server) rejectProjectRemove(ctx context.Context, sink frameSink, dto protocoldto.ProjectRemoveRequest, err error) {
	requestID, projectID := dto.RequestId, dto.ProjectId
	log.Printf("project remove: could not remove project %s: %v", projectID, err)
	s.sendProjectRemoval(ctx, sink, dto.Type, map[string]any{
		"requestId":           requestID,
		"projectId":           projectID,
		"accepted":            false,
		"removedWorkspaceIds": []string{},
		"error":               "Could not remove project",
	})
}

func (s *Server) handleProjectIcon(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	switch msgType {
	case "project.icon.set.request":
		// Ported from Node's handleProjectIconSetRequest: the bytes are validated and stored, the
		// project gets a new custom-icon revision, and the project and its workspaces are re-announced
		// so every client drops the icon it cached under the old revision.
		var req struct {
			RequestID string `json:"requestId"`
			ProjectID string `json:"projectId"`
			Source    struct {
				Type string `json:"type"`
				Data string `json:"data"`
			} `json:"source"`
		}
		_ = json.Unmarshal(raw, &req)
		updated, err := s.store.SetProjectCustomIcon(req.ProjectID, req.Source.Type == "automatic", req.Source.Data)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "project.icon.set.response", map[string]any{
				"requestId": req.RequestID,
				"projectId": req.ProjectID,
				"accepted":  false,
				"error":     err.Error(),
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "project.icon.set.response", map[string]any{
			"requestId": req.RequestID,
			"projectId": req.ProjectID,
			"accepted":  true,
			"error":     nil,
		})
		s.broadcastProjectUpsert(s.projectDescriptor(updated))
		workspaces, _ := s.store.ListWorkspaces()
		for _, workspace := range workspaces {
			if workspace.ProjectID == req.ProjectID && workspace.ArchivedAt == nil {
				s.broadcastWorkspaceUpsert(workspace, updated)
			}
		}
	case "project.icon.get.request":
		var req struct {
			RequestID string `json:"requestId"`
			ProjectID string `json:"projectId"`
		}
		_ = json.Unmarshal(raw, &req)
		project, ok := s.projectByID(req.ProjectID)
		if !ok {
			_ = s.sendSessionMsg(ctx, sink, "project.icon.get.response", map[string]any{
				"requestId": req.RequestID,
				"projectId": req.ProjectID,
				"icon":      nil,
				"error":     store.ErrProjectNotFound.Error(),
			})
			return
		}
		// The effective icon (custom, or the one the repository ships), as Node's ProjectIconReader.
		// Serving only custom icons left every project on its letter tile.
		var icon any
		if found := s.projectIcon(project); found != nil {
			icon = found
		}
		_ = s.sendSessionMsg(ctx, sink, "project.icon.get.response", map[string]any{
			"requestId": req.RequestID,
			"projectId": req.ProjectID,
			"icon":      icon,
			"error":     nil,
		})
	}
}

// projectByID returns the project record with this id, archived or not.
func (s *Server) projectByID(projectID string) (store.ProjectRecord, bool) {
	projects, _ := s.store.ListProjects()
	for _, project := range projects {
		if project.ProjectID == projectID {
			return project, true
		}
	}
	return store.ProjectRecord{}, false
}

func (s *Server) handleOpenProject(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Cwd       string `json:"cwd"`
	}
	_ = json.Unmarshal(raw, &req)
	cwd := expandUserPath(req.Cwd)
	info, err := os.Stat(cwd)
	if err != nil || !info.IsDir() {
		_ = s.sendSessionMsg(ctx, sink, "project.open.response", map[string]any{
			"requestId": req.RequestID,
			"workspace": nil,
			"error":     "Directory not found",
			"errorCode": "directory_not_found",
		})
		return
	}
	prj, ws, err := s.ensureWorkspaceForCwd(cwd)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "project.open.response", map[string]any{
			"requestId": req.RequestID,
			"workspace": nil,
			"error":     err.Error(),
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "project.open.response", map[string]any{
		"requestId": req.RequestID,
		"workspace": s.workspaceDescriptor(ws, prj),
		"error":     nil,
	})
}

// Browsing must not lose siblings to fuzzy ranking, ignore rules or a suggestion limit.
func (s *Server) handleProjectDirectoryList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		Path      string `json:"path"`
	}
	_ = json.Unmarshal(raw, &req)
	path := expandUserPath(req.Path)
	names := []string{}
	var problem *string
	entries, err := os.ReadDir(path)
	if err != nil {
		message := err.Error()
		problem = &message
	}
	checker := s.scopeCheckerForRequest(ctx, sink)
	for _, entry := range entries {
		if entry.IsDir() {
			if checker != nil && !checker.allowsPath(filepath.Join(path, entry.Name())) {
				continue
			}
			names = append(names, entry.Name())
		} else if entry.Type()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			if info, err := os.Stat(filepath.Join(path, entry.Name())); err == nil && info.IsDir() {
				if checker != nil && !checker.allowsPath(filepath.Join(path, entry.Name())) {
					continue
				}
				names = append(names, entry.Name())
			}
		}
	}
	_ = s.sendSessionMsg(ctx, sink, "project.directory.list.response", map[string]any{
		"requestId": req.RequestID, "path": path, "directories": names, "error": problem,
	})
}

// handleDirectorySuggestions ports DirectorySuggestionsRequest handling from
// archive/packages/server/src/server/session.ts:4260. Everything that decides *what* to show
// lives in internal/workspace/dirstream, a translation of utils/directory-suggestions.ts.
func (s *Server) handleDirectorySuggestions(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID    string `json:"requestId"`
		Query        string `json:"query"`
		Cwd          string `json:"cwd"`
		Limit        int    `json:"limit"`
		IncludeFiles *bool  `json:"includeFiles"`
		IncludeDirs  *bool  `json:"includeDirectories"`
		MatchMode    string `json:"matchMode"`
	}
	_ = json.Unmarshal(raw, &req)

	// With a cwd the search is workspace-scoped: relative paths, slash means path query, an
	// empty query lists children, hidden dot-directories stay traversable, gitignore applies.
	// Without one it browses the home directory in absolute form and only ranks shallowly.
	workspaceCwd := strings.TrimSpace(req.Cwd)
	searchesWorkspace := workspaceCwd != ""

	opts := dirstream.Options{
		Query: req.Query,
		Limit: req.Limit,
	}
	opts.IncludeDirectories = req.IncludeDirs == nil || *req.IncludeDirs
	opts.IncludeFiles = req.IncludeFiles != nil && *req.IncludeFiles
	switch strings.ToLower(strings.TrimSpace(req.MatchMode)) {
	case "suffix":
		opts.MatchMode = dirstream.ModeSuffix
	case "fuzzy":
		opts.MatchMode = dirstream.ModeFuzzy
	}

	if searchesWorkspace {
		opts.Root = expandUserPath(workspaceCwd)
		if opts.IncludeFiles && filepath.IsAbs(req.Cwd) {
			opts.Root = req.Cwd
		}
		opts.PathFormat = dirstream.FormatRelative
		opts.PathQueryPolicy = dirstream.PolicySlashes
		opts.BlankQueryBehavior = dirstream.BlankChildren
		opts.TraversableHiddenDirectoryNames = dirstream.WorkspaceSearchHiddenDirectories
		opts.RespectGitIgnore = true
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "project.directory.suggest.response", map[string]any{
				"requestId":   req.RequestID,
				"directories": []string{},
				"entries":     []any{},
				"error":       err.Error(),
			})
			return
		}
		opts.Root = home
		opts.PathFormat = dirstream.FormatAbsolute
		opts.PathQueryPolicy = dirstream.PolicyRooted
		opts.BlankQueryBehavior = dirstream.BlankNone
		opts.RootAliases = []string{"~"}
		opts.ConfidentResultScanThreshold = 5000
	}

	entries := dirstream.Search(opts)
	checker := s.scopeCheckerForRequest(ctx, sink)
	dirs := make([]string, 0, len(entries))
	rows := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if !utf8.ValidString(entry.Path) {
			continue
		}
		if checker != nil {
			candidate := entry.Path
			if searchesWorkspace && !filepath.IsAbs(candidate) {
				candidate = filepath.Join(opts.Root, candidate)
			}
			if !checker.allowsPath(candidate) {
				continue
			}
		}
		if entry.Kind == dirstream.KindDirectory {
			dirs = append(dirs, entry.Path)
		}
		rows = append(rows, map[string]any{"path": entry.Path, "kind": string(entry.Kind)})
	}

	_ = s.sendSessionMsg(ctx, sink, "project.directory.suggest.response", map[string]any{
		"requestId":   req.RequestID,
		"directories": dirs,
		"entries":     rows,
		"error":       nil,
	})
}

// Register the intent synchronously. Only the returned worker waits on prior
// operations, does teardown/recovery, or sends a response.
func (s *Server) handleWorkspaceMutation(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) func() {
	var req struct {
		ExpectedAction   string `json:"expectedAction"`
		ArchiveRequestID string `json:"archiveRequestId"`
		Force            bool   `json:"force"`
		RequestID        string `json:"requestId"`
		WorkspaceID      string `json:"workspaceId"`
		WorktreePath     string `json:"worktreePath"`
		Scope            string `json:"scope"`
		RepoRoot         string `json:"repoRoot"`
		BranchName       string `json:"branchName"`
	}
	decodeErr := json.Unmarshal(raw, &req)
	ids := make([]string, 1)
	ids[0] = req.WorkspaceID
	if msgType == "workspace.worktree.archive.request" {
		ids = s.worktreeArchiveTargets(req.WorktreePath, req.RepoRoot, req.BranchName, req.WorkspaceID, req.Scope)
	}
	archiveID := req.ArchiveRequestID
	if msgType != undoOperation {
		archiveID = req.RequestID
	}
	var run func() workspaceOperationResult
	if msgType == archiveOperation || msgType == archiveCommitOperation {
		review, err := parseArchiveReview(raw, msgType == archiveCommitOperation)
		if decodeErr != nil {
			err = errors.New("Invalid archive request")
		}
		if err != nil {
			run = func() workspaceOperationResult { return workspaceOperationResult{err: err} }
		} else {
			run = s.commands().reserveWorkspaceArchive(ctx, workspaceArchiveRequest{
				Review:      review,
				Scope:       s.sinkScopeForRequest(ctx, sink),
				WorkspaceID: req.WorkspaceID,
				Force:       req.Force,
				ArchiveID:   archiveID,
			})
		}
	} else if msgType == restoreOperation {
		op := s.newWorkspaceOperation(restoreOperation, ids, false)
		op.expectedAction = req.ExpectedAction
		run = s.queueWorkspaceOperation(ctx, op, "")
	} else {
		run = s.reserveWorkspaceOperation(ctx, workspaceOperationKind(msgType), ids, req.Force, "", archiveID)
	}
	return func() {
		result := run()
		var failure *string
		if result.err != nil {
			message := result.err.Error()
			failure = &message
		}
		switch msgType {
		case "workspace.worktree.archive.request":
			var checkoutErr any
			if failure != nil {
				checkoutErr = map[string]any{"code": "UNKNOWN", "message": *failure}
			}
			_ = s.sendSessionMsg(ctx, sink, "workspace.worktree.archive.response", map[string]any{
				"requestId": req.RequestID, "success": result.err == nil, "removedAgents": make([]string, 0), "error": checkoutErr, "directoryLeftBehind": result.left,
			})
		case archiveOperation, archiveCommitOperation:
			payload := map[string]any{
				"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "archivedAt": result.archivedAt, "canceled": result.canceled,
				"cleanupIncomplete": result.shutdownErr != nil, "requiresConfirmation": errors.Is(result.err, errArchiveNeedsConfirmation), "directoryLeftBehind": result.left, "error": failure,
			}
			if msgType == archiveCommitOperation {
				_ = s.sendSessionMsg(ctx, sink, "workspace.archive.commit.response", payload)
			} else {
				_ = s.sendSessionMsg(ctx, sink, "workspace.archive.response", payload)
			}
		default:
			resp := map[string]any{"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "accepted": result.err == nil, "error": failure}
			var conflict *store.WorkspaceConflictError
			if errors.As(result.err, &conflict) && conflict.ExistingWorkspaceID != "" {
				resp["conflictingWorkspaceId"] = conflict.ExistingWorkspaceID
			}
			if msgType == undoOperation {
				_ = s.sendSessionMsg(ctx, sink, "workspace.archive.undo.response", resp)
			} else {
				if errors.Is(result.err, errRecoveryActionChanged) {
					resp["actionChanged"] = true
				}
				_ = s.sendSessionMsg(ctx, sink, "workspace.recovery.restore.response", resp)
			}
		}
	}
}

// findWorkspaceRecord looks a workspace up by id.
func (s *Server) findWorkspaceRecord(workspaceID string) *store.WorkspaceRecord {
	records, err := s.store.ListWorkspaces()
	if err != nil {
		return nil
	}
	for index := range records {
		if records[index].WorkspaceID == workspaceID {
			return &records[index]
		}
	}
	return nil
}

func (s *Server) handleWorkspaceMetadataPatch(ctx context.Context, sink frameSink, requestID string, raw json.RawMessage) {
	req, err := protocoldto.DecodeProtocolRequest[protocoldto.WorkspaceMetadataPatchRequest]("workspace.metadata.patch.request", raw)
	if err != nil || strings.TrimSpace(req.WorkspaceId) != req.WorkspaceId {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": requestID, "requestType": "workspace.metadata.patch.request",
			"code": "invalid_request", "error": "Provide an exact workspace ID and a metadata patch object",
		})
		return
	}
	reply := func(metadata map[string]any, message *string) {
		_ = s.sendSessionMsg(ctx, sink, "workspace.metadata.patch.response", map[string]any{
			"requestId": req.RequestId, "workspaceId": req.WorkspaceId,
			"metadata": metadata, "error": message,
		})
	}
	updated, err := s.commands().updateWorkspace(workspaceUpdateInput{
		WorkspaceID: req.WorkspaceId, HasMetadata: true, Metadata: req.Patch,
		accessCurrent: func() bool { return s.requestAccessCurrent(ctx) },
	})
	if err != nil {
		message := err.Error()
		reply(nil, &message)
		return
	}
	reply(cloneWorkspaceMetadata(updated.Metadata), nil)
}

func (s *Server) handleWorkspacePinSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.WorkspacePinSetRequest
	_ = json.Unmarshal(raw, &req)
	if req.Type != "" && req.Type != "workspace.pin.set.request" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var pinnedAt *string
	if req.Pinned {
		pinnedAt = &now
	}
	updated, err := s.store.UpdateWorkspace(req.WorkspaceId, func(w *store.WorkspaceRecord) error {
		w.PinnedAt = pinnedAt
		w.UpdatedAt = now
		return nil
	})
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.pin.set.response", map[string]any{
			"requestId":   req.RequestId,
			"workspaceId": req.WorkspaceId,
			"accepted":    false,
			"pinnedAt":    nil,
			"error":       err.Error(),
		})
		return
	}
	if updated == nil {
		_ = s.sendSessionMsg(ctx, sink, "workspace.pin.set.response", map[string]any{
			"requestId":   req.RequestId,
			"workspaceId": req.WorkspaceId,
			"accepted":    false,
			"pinnedAt":    nil,
			"error":       "Workspace not found",
		})
		return
	}
	s.broadcastWorkspaceRecord(context.Background(), *updated)
	_ = s.sendSessionMsg(ctx, sink, "workspace.pin.set.response", map[string]any{
		"requestId":   req.RequestId,
		"workspaceId": req.WorkspaceId,
		"accepted":    true,
		"pinnedAt":    updated.PinnedAt,
		"error":       nil,
	})
}

func (s *Server) handleWorkspaceAttention(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	if msgType == "workspace.mark_unread.request" {
		var req protocoldto.WorkspaceMarkUnreadRequest
		_ = json.Unmarshal(raw, &req)
		if req.Type != "" && req.Type != "workspace.mark_unread.request" {
			return
		}

		// Flag the most recently active finished agent in this workspace. The precondition is
		// what stops a running agent (or one already flagged) from being marked: marking either
		// would move the timestamp forward and re-notify the user about nothing new.
		var markedID any
		var errText any
		if rec, ok, err := s.firstMarkableAgent(req.WorkspaceId); err != nil {
			errText = err.Error()
		} else if ok {
			if changed, err := s.markAgentUnread(rec.ID); err != nil {
				errText = err.Error()
			} else if changed {
				markedID = rec.ID
			} else {
				errText = "Agent is no longer finished and read: " + rec.ID
			}
		} else {
			errText = "Workspace has no finished agent to mark unread: " + req.WorkspaceId
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.mark_unread.response", map[string]any{
			"requestId":     req.RequestId,
			"workspaceId":   req.WorkspaceId,
			"markedAgentId": markedID,
			"success":       markedID != nil,
			"error":         errText,
		})
		return
	}

	var req struct {
		RequestID   string `json:"requestId"`
		WorkspaceID any    `json:"workspaceId"`
	}
	_ = json.Unmarshal(raw, &req)

	// Both a single id and a list are accepted by the protocol; normalize to one list.
	var workspaceIDs []string
	switch v := req.WorkspaceID.(type) {
	case string:
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			workspaceIDs = []string{trimmed}
		}
	case []any:
		for _, item := range v {
			if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
				workspaceIDs = append(workspaceIDs, strings.TrimSpace(str))
			}
		}
	}

	var failure error
	cleared := make([]string, 0, 4)
	results := make([]any, 0, len(workspaceIDs))
	for _, wsID := range workspaceIDs {
		clearedHere := make([]string, 0, 4)
		candidates, wsErr := s.workspaceAttentionCandidates(wsID)
		for _, rec := range candidates {
			changed, err := s.clearClientAttention(ctx, sink, rec.ID)
			if err != nil {
				wsErr = errors.Join(wsErr, err)
			}
			if changed {
				clearedHere = append(clearedHere, rec.ID)
			}
		}
		failure = errors.Join(failure, wsErr)
		cleared = append(cleared, clearedHere...)
		results = append(results, map[string]any{
			"workspaceId":     wsID,
			"clearedAgentIds": clearedHere,
			"success":         wsErr == nil,
			"error":           errorText(wsErr),
		})
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.clear_attention.response", map[string]any{
		"requestId":       req.RequestID,
		"workspaceId":     req.WorkspaceID,
		"clearedAgentIds": cleared,
		"results":         results,
		"success":         failure == nil,
		"error":           errorText(failure),
	})
}

func (s *Server) handleWorkspaceRecoveryInspect(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		WorkspaceID string `json:"workspaceId"`
	}
	_ = json.Unmarshal(raw, &req)
	payload := map[string]any{"requestId": req.RequestID}
	if state, refusal := s.resolveWorkspaceRecovery(req.WorkspaceID); refusal != nil {
		unavail := map[string]any{
			"kind":        "unavailable",
			"workspaceId": req.WorkspaceID,
			"reason":      refusal.Reason,
			"message":     refusal.Message,
		}
		if refusal.ConflictingWorkspaceID != "" {
			unavail["conflictingWorkspaceId"] = refusal.ConflictingWorkspaceID
		}
		payload["state"] = unavail
	} else {
		payload["state"] = state
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.recovery.inspect.response", payload)
}

type projectConfigRevision struct {
	MtimeMs int64 `json:"mtimeMs"`
	Size    int64 `json:"size"`
}

func configRevision(info os.FileInfo) *projectConfigRevision {
	return &projectConfigRevision{MtimeMs: info.ModTime().UnixMilli(), Size: info.Size()}
}

// Read the revision from the same open file as the bytes. An atomic replacement
// during the read must not give old contents the new file's revision.
func readProjectConfig(path string) (map[string]any, *projectConfigRevision, error) {
	file, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, err
	}
	var config map[string]any
	// Windows editors may write a single leading UTF-8 BOM. Keep the on-disk
	// bytes (including the BOM) in the revision, but parse the JSON itself.
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &config); err != nil {
		return nil, nil, err
	}
	if config == nil {
		return nil, nil, errors.New("expected a project config object")
	}
	return config, configRevision(info), normalizeEditorConfig(config)
}

// The editor needs to round-trip incomplete script objects so the user can
// finish them. A missing, empty or non-string command is not executable by
// either runtime script reader. Omit such entries only from runtime-shape
// validation, not from the saved editor data. Keep validation of all other
// fields and complete scripts unchanged; shorthand strings stay unsupported by
// the raw editor wire schema even though the script runner accepts them.
func normalizeEditorConfig(config map[string]any) error {
	validationConfig := config
	if raw, present := config["scripts"]; present {
		scripts, ok := raw.(map[string]any)
		if !ok {
			return errors.New("scripts must be an object")
		}
		completeScripts := make(map[string]any, len(scripts))
		for name, entry := range scripts {
			object, ok := entry.(map[string]any)
			if !ok {
				return fmt.Errorf("scripts.%s must be an object", name)
			}
			if command, ok := object["command"].(string); ok && strings.TrimSpace(command) != "" {
				completeScripts[name] = object
			}
		}
		validationConfig = maps.Clone(config)
		validationConfig["scripts"] = completeScripts
	}
	if err := workspace.ValidateProjectConfig(validationConfig); err != nil {
		return err
	}

	// Paseo's editor schema catches malformed metadata containers and known
	// malformed entries as empty objects. Preserve unrelated and unknown data
	// so an ordinary edit does not discard additional configuration.
	if raw, present := config["metadataGeneration"]; present {
		generation, ok := raw.(map[string]any)
		if !ok {
			config["metadataGeneration"] = map[string]any{}
			return nil
		}
		for _, key := range []string{"title", "branchName", "commitMessage", "pullRequest"} {
			rawEntry, present := generation[key]
			if !present {
				continue
			}
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				generation[key] = map[string]any{}
				continue
			}
			if instructions, present := entry["instructions"]; present {
				if _, ok := instructions.(string); !ok {
					generation[key] = map[string]any{}
				}
			}
		}
	}
	return nil
}

// Compare and replace as one operation across daemon editors. Keep Git probes
// and response delivery outside this file transaction.
func (s *Server) saveProjectConfig(path string, expected *projectConfigRevision, data []byte) (*projectConfigRevision, error) {
	unlock := s.lockWorktreeLifecycle(filepath.Dir(path))
	defer unlock()
	info, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var current *projectConfigRevision
	if err == nil {
		current = configRevision(info)
	}
	existenceChanged := (current == nil) != (expected == nil)
	if existenceChanged || (current != nil && *current != *expected) {
		return current, errStaleProjectConfig
	}
	if err := home.WriteAtomic(path, append(data, '\n'), 0644); err != nil {
		return nil, err
	}
	info, err = os.Stat(path)
	if err != nil {
		return nil, err
	}
	return configRevision(info), nil
}

var errStaleProjectConfig = errors.New("project config changed")

func (s *Server) handleProjectConfig(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var req struct {
		RequestID        string                 `json:"requestId"`
		RepoRoot         string                 `json:"repoRoot"`
		Config           map[string]any         `json:"config"`
		ExpectedRevision *projectConfigRevision `json:"expectedRevision"`
	}
	decodeErr := json.Unmarshal(raw, &req)
	path := filepath.Join(req.RepoRoot, "byspace.json")
	payload := map[string]any{"requestId": req.RequestID, "repoRoot": req.RepoRoot, "ok": false}
	send := func() {
		if msgType == "project.config.read.request" {
			_ = s.sendSessionMsg(ctx, sink, "project.config.read.response", payload)
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "project.config.write.response", payload)
	}
	fail := func(code string, current *projectConfigRevision) {
		detail := map[string]any{"code": code}
		if code == workspace.ConfigErrRevisionConflict {
			detail["currentRevision"] = current
		}
		payload["error"] = detail
		send()
	}
	if decodeErr != nil {
		fail(workspace.ConfigErrInvalidConfig, nil)
		return
	}
	var revision *projectConfigRevision
	var err error
	if msgType == "project.config.read.request" {
		req.Config, revision, err = readProjectConfig(path)
		if err != nil {
			fail(workspace.ConfigErrInvalidConfig, nil)
			return
		}
	} else {
		if req.Config == nil || normalizeEditorConfig(req.Config) != nil {
			fail(workspace.ConfigErrInvalidConfig, nil)
			return
		}
		data, marshalErr := json.MarshalIndent(req.Config, "", "  ")
		if marshalErr != nil {
			fail(workspace.ConfigErrInvalidConfig, nil)
			return
		}
		revision, err = s.saveProjectConfig(path, req.ExpectedRevision, data)
		if errors.Is(err, errStaleProjectConfig) {
			fail(workspace.ConfigErrRevisionConflict, revision)
			return
		}
		if err != nil {
			fail(workspace.ConfigErrWriteFailed, nil)
			return
		}
	}
	payload["ok"] = true
	payload["config"] = req.Config
	payload["revision"] = revision
	addUncommittedSetupFlag(payload, ctx, req.RepoRoot)
	send()
}

func (s *Server) handleWorkspaceScripts(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		WorkspaceID string `json:"workspaceId"`
		ScriptName  string `json:"scriptName"`
		ProviderID  string `json:"providerId"`
	}
	_ = json.Unmarshal(raw, &req)

	switch msgType {
	case "workspace.script.list.request":
		result, err := s.queries().workspaceScripts(req.WorkspaceID)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
				"requestId":   req.RequestID,
				"requestType": msgType,
				"error":       err.Error(),
				"code":        "workspace_script_list_failed",
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.list.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scripts":     result.Scripts,
			"error":       nil,
		})
	case "workspace.script.start.request":
		script, err := s.commands().startWorkspaceScript(ctx, req.WorkspaceID, req.ScriptName)
		var errText any
		if err != nil {
			errText = err.Error()
		}
		var terminalID any
		if script != nil {
			terminalID = script["terminalId"]
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.start.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"terminalId":  terminalID,
			"script":      script,
			"error":       errText,
		})
	case "workspace.script.stop.request":
		script := s.commands().stopWorkspaceScript(req.WorkspaceID, req.ScriptName)
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.stop.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"script":      script,
			"error":       nil,
		})
	case "workspace.script.tunnel.open.request":
		script, err := s.openWorkspaceScriptTunnel(ctx, req.WorkspaceID, req.ScriptName, req.ProviderID)
		var errText any
		if err != nil {
			errText = err.Error()
			script = s.workspaceScriptSnapshot(req.WorkspaceID, req.ScriptName)
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.tunnel.open.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"script":      script,
			"error":       errText,
		})
	case "workspace.script.tunnel.close.request":
		s.closeWorkspaceScriptTunnel(req.WorkspaceID, req.ScriptName)
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.tunnel.close.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"script":      s.workspaceScriptSnapshot(req.WorkspaceID, req.ScriptName),
			"error":       nil,
		})
		s.broadcastScriptStatus(req.WorkspaceID)
	}
}

func (s *Server) handleFileExtraOps(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	switch msgType {
	case "fs.entry.duplicate.request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(raw, &req)
		dup, err := workspace.DuplicateEntry(req.Cwd, req.Path)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "fs.entry.duplicate.response", map[string]any{
				"cwd":            req.Cwd,
				"path":           req.Path,
				"duplicatedPath": nil,
				"success":        false,
				"error":          err.Error(),
				"requestId":      req.RequestID,
			})
			return
		}
		_ = s.sendSessionMsg(ctx, sink, "fs.entry.duplicate.response", map[string]any{
			"cwd":            req.Cwd,
			"path":           req.Path,
			"duplicatedPath": dup,
			"success":        true,
			"error":          nil,
			"requestId":      req.RequestID,
		})

	case "file.download_token.request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(raw, &req)
		entry := downloadTokenEntry{
			session: s.requestSessionContext(ctx, sink),
			cwd:     req.Cwd, path: req.Path, fileName: filepath.Base(req.Path),
		}
		target, err := workspace.StatDownload(req.Cwd, req.Path)
		if err != nil || !s.downloadAllowed(entry) {
			_ = s.sendSessionMsg(ctx, sink, "file.download_token.response", map[string]any{
				"cwd":       req.Cwd,
				"path":      req.Path,
				"token":     nil,
				"fileName":  nil,
				"mimeType":  nil,
				"size":      nil,
				"error":     "Download unavailable",
				"requestId": req.RequestID,
			})
			return
		}
		var b [12]byte
		_, _ = rand.Read(b[:])
		tok := "dl_" + hex.EncodeToString(b[:])
		entry.target = target
		entry.mimeType = mime.TypeByExtension(filepath.Ext(entry.fileName))
		if entry.mimeType == "" {
			entry.mimeType = "application/octet-stream"
		}
		entry.expiresAt = time.Now().Add(5 * time.Minute)
		s.mu.Lock()
		entry.timer = time.AfterFunc(time.Until(entry.expiresAt), func() {
			s.mu.Lock()
			delete(s.downloadTokens, tok)
			s.mu.Unlock()
		})
		s.downloadTokens[tok] = entry
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "file.download_token.response", map[string]any{
			"cwd":       req.Cwd,
			"path":      req.Path,
			"token":     tok,
			"fileName":  entry.fileName,
			"mimeType":  entry.mimeType,
			"size":      target.Size(),
			"error":     nil,
			"requestId": req.RequestID,
		})

	case "file.upload.request":
		// The protocol sends only metadata here; the bytes follow as binary
		// FileBegin/FileChunk/FileEnd frames on the same socket. Reading a `data` field (which
		// the schema does not have) produced an empty file every time.
		var req struct {
			RequestID  string  `json:"requestId"`
			FileName   string  `json:"fileName"`
			MimeType   string  `json:"mimeType"`
			Size       *int64  `json:"size"`
			ModifiedAt *string `json:"modifiedAt"`
		}
		// Pointers distinguish omitted/null fields from valid empty timestamps
		// and zero-byte files. Never accept a fractional size by truncation.
		decodeErr := json.Unmarshal(raw, &req)
		var invalid string
		switch {
		case req.FileName == "":
			invalid = "fileName"
		case req.MimeType == "":
			invalid = "mimeType"
		case req.Size == nil || *req.Size < 0:
			invalid = "size"
		case req.ModifiedAt == nil:
			invalid = "modifiedAt"
		case decodeErr != nil:
			invalid = "requestId"
		}
		if decodeErr != nil {
			var fieldErr *json.UnmarshalTypeError
			if errors.As(decodeErr, &fieldErr) && fieldErr.Field != "" {
				invalid = fieldErr.Field
			}
		}
		if invalid != "" {
			s.cancelPendingUpload(uploadKey{sink, req.RequestID})
			_ = s.sendSessionMsg(ctx, sink, "file.upload.response", map[string]any{
				"requestId": req.RequestID, "file": nil, "error": "invalid file upload field: " + invalid,
			})
			return
		}
		upload, uploadErr := s.beginUpload(sink, req.RequestID, req.FileName, req.MimeType, *req.Size, *req.ModifiedAt)
		if uploadErr != nil {
			_ = s.sendSessionMsg(ctx, sink, "file.upload.response", map[string]any{
				"requestId": req.RequestID,
				"file":      nil,
				"error":     uploadErr.Error(),
			})
			return
		}
		// Acknowledge so the client starts streaming chunks; the completed file is reported
		// when the FileEnd frame arrives.
		if err := s.sendSessionMsg(ctx, sink, "file.upload.accepted", map[string]any{
			"requestId": req.RequestID,
			"uploadId":  upload.id,
		}); err != nil {
			s.abandonUpload(upload)
		}
	}
}

func (s *Server) downloadAllowed(entry downloadTokenEntry) bool {
	// Registry updates and detach invalidate this exact grant. Never adopt a replacement session.
	p := entry.session.principal
	checker := s.newScopeChecker(p.Scope())
	return p.Authorization().AllowsInbound("file.download_token.request") &&
		(checker == nil || checker.allowsFile(entry.cwd, entry.path)) &&
		s.accessCurrent(entry.session)
}

func (s *Server) handleHTTPFileDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	tokens := r.URL.Query()["token"]
	if len(tokens) == 0 || tokens[0] == "" {
		http.Error(w, `{"error":"Missing download token"}`, http.StatusBadRequest)
		return
	}
	if len(tokens) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	tok := tokens[0]
	s.mu.Lock()
	entry, ok := s.downloadTokens[tok]
	if ok {
		entry.timer.Stop()
		delete(s.downloadTokens, tok)
	}
	s.mu.Unlock()

	if !ok || !time.Now().Before(entry.expiresAt) || !s.downloadAllowed(entry) {
		http.Error(w, `{"error":"Invalid or expired token"}`, http.StatusForbidden)
		return
	}
	file, err := entry.target.Open(entry.cwd, entry.path)
	if err != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	defer file.Close()
	if !s.downloadAllowed(entry) || !time.Now().Before(entry.expiresAt) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", entry.mimeType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": entry.fileName}))
	w.Header().Set("Content-Length", fmt.Sprint(entry.target.Size()))
	w.WriteHeader(http.StatusOK)
	// Keep the advertised length on interruption so clients detect a short transfer.
	dst := downloadWriter{w, func() bool { return r.Context().Err() == nil && s.accessCurrent(entry.session) }}
	_, _ = io.CopyN(dst, file, entry.target.Size())
}

type downloadWriter struct {
	writer  io.Writer
	current func() bool
}

func (w downloadWriter) Write(data []byte) (int, error) {
	if !w.current() {
		return 0, context.Canceled
	}
	return w.writer.Write(data)
}

// ValidateProjectDirectoryName applies the node rules for a new directory name.
//
// Ported from validateDirectoryName. An absolute path, a Windows drive prefix or `..` would
// place the directory outside the parent the user selected, so they are rejected here rather
// than surviving as a surprising path.
func ValidateProjectDirectoryName(name string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("directory name cannot be empty")
	}
	if name != strings.TrimSpace(name) {
		return fmt.Errorf("directory name cannot start or end with whitespace")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("directory name cannot be . or ..")
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return fmt.Errorf("directory name must be a single name without path separators")
	}
	if filepath.IsAbs(name) || (len(name) >= 2 && name[1] == ':') {
		return fmt.Errorf("directory name must not be an absolute path")
	}
	return nil
}

// worktreeMatches decides whether a workspace record is the worktree the caller named.
//
// Three ways to name one, tried in order of specificity: an exact path, a path this workspace
// encloses, or a (repo root, branch) pair. The last one exists because the sidebar addresses a
// worktree by branch, and matching only on path left the request archiving nothing.
// worktreeArchiveTargets resolves which workspace records a workspace.worktree.archive.request
// names.
//
// scope "worktree" takes every active workspace checked out at the target directory, because the
// caller is closing the worktree rather than one row. scope "workspace" (the default) takes
// exactly one record: the named workspaceId, otherwise the record that
// resolves from the path, preferring the worktree-kind record on a cwd tie.
func (s *Server) worktreeArchiveTargets(worktreePath, repoRoot, branchName, workspaceID, scope string) []string {
	trimmedPath := strings.TrimSpace(worktreePath)
	if strings.TrimSpace(workspaceID) != "" {
		return []string{strings.TrimSpace(workspaceID)}
	}
	resolvedID := ""
	if trimmedPath != "" {
		// A caller may pass a subdirectory of the worktree, so the path is resolved to its owning
		// workspace first.
		resolvedID = s.store.ResolveWorkspaceIDForPath(trimmedPath)
	}
	workspaces, _ := s.store.ListWorkspaces()

	matches := make([]store.WorkspaceRecord, 0, 1)
	for _, w := range workspaces {
		if w.ArchivedAt != nil {
			continue
		}
		if worktreeMatches(w, trimmedPath, resolvedID, repoRoot, branchName) {
			matches = append(matches, w)
		}
	}
	if len(matches) == 0 {
		return nil
	}
	if strings.TrimSpace(scope) == "worktree" {
		ids := make([]string, 0, len(matches))
		for _, w := range matches {
			ids = append(ids, w.WorkspaceID)
		}
		return ids
	}
	preferred := matches[0]
	for _, w := range matches {
		if w.Kind == "worktree" {
			preferred = w
			break
		}
	}
	return []string{preferred.WorkspaceID}
}

func worktreeMatches(record store.WorkspaceRecord, worktreePath, resolvedID, repoRoot, branchName string) bool {
	if strings.TrimSpace(worktreePath) != "" {
		// Exact match first, then the workspace that encloses the given path — a caller may pass
		// a subdirectory of the worktree.
		if pathutil.AreEquivalent(record.Cwd, worktreePath) || (resolvedID != "" && record.WorkspaceID == resolvedID) {
			return true
		}
	}
	if strings.TrimSpace(repoRoot) != "" && strings.TrimSpace(branchName) != "" {
		recordRoot := ""
		if record.WorktreeRoot != nil {
			recordRoot = *record.WorktreeRoot
		}
		recordBranch := ""
		if record.Branch != nil {
			recordBranch = *record.Branch
		}
		return recordRoot == repoRoot && recordBranch == branchName
	}
	return false
}

// A blocked subscriber or PTY reader must not stall archive indefinitely.
// On timeout the directory is retained. A later attempt joins the same close
// instead of dispatching a second one while the first is still running.
type workspaceShutdown struct {
	attempt *shutdownAttempt
}

type shutdownAttempt struct {
	done chan struct{}
	err  error
}

func startShutdownAttempt(closeRuntime func() error) *shutdownAttempt {
	attempt := &shutdownAttempt{done: make(chan struct{})}
	go func() {
		defer close(attempt.done)
		defer func() {
			if failure := recover(); failure != nil {
				attempt.err = fmt.Errorf("workspace process shutdown failed: %v", failure)
			}
		}()
		attempt.err = closeRuntime()
	}()
	return attempt
}

func (a *shutdownAttempt) wait() (bool, error) {
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	select {
	case <-a.done:
		return true, a.err
	case <-timer.C:
		return false, errors.New("timed out waiting for workspace process shutdown")
	}
}

func (shutdown *workspaceShutdown) wait(closeRuntime func() error) error {
	if shutdown.attempt == nil {
		shutdown.attempt = startShutdownAttempt(closeRuntime)
	}
	done, err := shutdown.attempt.wait()
	if done {
		shutdown.attempt = nil
	}
	return err
}

// Terminal.Close is a one-shot operation. Retries and server shutdown share
// its completion signal without holding a lock while the PTY drains.
type terminalClose struct {
	session *terminal.Session
	start   sync.Once
	attempt *shutdownAttempt
}

func (s *Server) detachTerminalLocked(slot uint8, sess *terminal.Session) *terminalClose {
	delete(s.terminals, slot)
	delete(s.terminalSlotsByID, sess.ID)
	if s.pendingTerminalCloses == nil {
		s.pendingTerminalCloses = make(map[string]*terminalClose)
	}
	p := &terminalClose{session: sess}
	s.pendingTerminalCloses[sess.ID] = p
	return p
}

func (s *Server) waitTerminalClose(p *terminalClose) error {
	p.start.Do(func() {
		p.attempt = startShutdownAttempt(func() error {
			if err := p.session.Close(); err != nil {
				return err
			}
			s.finishTerminal(p.session)
			return nil
		})
	})
	_, err := p.attempt.wait()
	if err == nil {
		s.mu.Lock()
		if s.pendingTerminalCloses[p.session.ID] == p {
			delete(s.pendingTerminalCloses, p.session.ID)
		}
		s.mu.Unlock()
	}
	return err
}

func (s *Server) stopWorkspaceTerminals(workspaceID string) error {
	s.mu.Lock()
	for slot, session := range s.terminals {
		if session.WorkspaceID == workspaceID {
			s.detachTerminalLocked(slot, session)
		}
	}
	var pending []*terminalClose
	for _, p := range s.pendingTerminalCloses {
		if p.session.WorkspaceID == workspaceID {
			pending = append(pending, p)
		}
	}
	s.mu.Unlock()
	var shutdownErr error
	for _, p := range pending {
		shutdownErr = errors.Join(shutdownErr, s.waitTerminalClose(p))
	}
	return shutdownErr
}

var setupRunCompletionTimeout = 2 * time.Second

// stopWorkspaceSetup prevents later commands, terminates the active process tree, and waits for
// the run to finish before archive proceeds to filesystem deletion.
func (s *Server) stopWorkspaceSetup(workspaceID string) error {
	s.setupRunsMu.Lock()
	run := s.setupRuns[workspaceID]
	var cmd *exec.Cmd
	var identity string
	if run != nil {
		run.stopping = true
		cmd = run.cmd
		identity = run.identity
	}
	s.setupRunsMu.Unlock()

	s.mu.Lock()
	snap := s.setupSnapshots[workspaceID]
	s.mu.Unlock()
	if snap != nil {
		snap.mu.Lock()
		if snap.Status == "running" {
			// "stopped" is not on the wire: WorkspaceSetupSnapshotSchema accepts only
			// running/completed/failed/blocked, and an unknown status makes the client drop the whole
			// message — leaving the setup tab claiming it is still running.
			reason := "workspace archived"
			snap.Status = "failed"
			snap.Error = &reason
		}
		snap.mu.Unlock()
		s.broadcastSetupProgress(snap)
	}

	if run == nil {
		return nil
	}
	var shutdownErr error
	if cmd != nil && cmd.Process != nil {
		shutdownErr = proc.ShutdownProcessTree(cmd.Process.Pid, run.done, identity)
	}
	if run.done != nil {
		timer := time.NewTimer(setupRunCompletionTimeout)
		defer timer.Stop()
		select {
		case <-run.done:
		case <-timer.C:
			return errors.Join(shutdownErr, errors.New("workspace setup did not stop"))
		}
	}
	return shutdownErr
}

// normalizeOptimisticMessageID trims an optimistic message id, returning "" when it carries nothing.
//
// Ported from client-message-id.ts. The id is what lets the app match its optimistic bubble to the
// confirmed user_message, so a whitespace-only id must be treated as absent rather than used — two
// messages with id " " would collide and one would be silently dropped as a duplicate.
func normalizeOptimisticMessageID(raw string) string {
	return strings.TrimSpace(raw)
}

// resolveOptimisticMessageID returns the id the user_message should carry.
//
// Ported from resolveClientMessageId: the id the app sent when it sent one, a generated one otherwise. A
// user_message without an id cannot be matched to the optimistic bubble, which is what made a sent
// message render twice.
func resolveOptimisticMessageID(raw, fallback string) string {
	if trimmed := normalizeOptimisticMessageID(raw); trimmed != "" {
		return trimmed
	}
	return fallback
}

// addUncommittedSetupFlag sets `hasUncommittedWorktreeSetupChanges` only when it is true.
//
// The field is optional but NOT nullable, so writing `nil` into the payload makes the whole response fail validation —
// the client then discards it and the project config panel shows nothing at all. A key that is absent means "not
// checked", which is the honest answer when there is no config file to compare against; `false` would assert the setup
// is committed, which the daemon has not established.
func addUncommittedSetupFlag(payload map[string]any, ctx context.Context, repoRoot string) {
	if strings.TrimSpace(repoRoot) == "" {
		return
	}
	if workspace.HasUncommittedSetupChanges(ctx, repoRoot) {
		payload["hasUncommittedWorktreeSetupChanges"] = true
	}
}

// projectRootByID returns a project's root path, or "" when the id is unknown.
func (s *Server) projectRootByID(projectID string) string {
	trimmed := strings.TrimSpace(projectID)
	if trimmed == "" {
		return ""
	}
	projects, err := s.store.ListProjects()
	if err != nil {
		return ""
	}
	for _, project := range projects {
		if project.ProjectID == trimmed {
			return project.RootPath
		}
	}
	return ""
}

// sourceCheckoutSource is the wire shape of `source.checkoutSource` on workspace.create.
type sourceCheckoutSource struct {
	Number      int    `json:"number"`
	Forge       string `json:"forge"`
	ProjectPath string `json:"projectPath"`
}

// worktreeSourceIntentInput maps a workspace.create worktree source onto the shared resolver input.
//
// baseBranch is the client's override for the repository's default branch: the resolver asks
// DefaultBranch only when no ref was named, and workspace.create carries the resolved base
// separately from the picked ref.
func worktreeSourceIntentInput(
	action, refName, baseBranch, branchName, worktreeSlug string,
	checkoutSource *sourceCheckoutSource,
) workspace.WorktreeIntentInput {
	input := workspace.WorktreeIntentInput{
		WorktreeSlug: strings.TrimSpace(worktreeSlug),
		BranchName:   branchName,
		RefName:      refName,
		Action:       strings.TrimSpace(action),
	}
	// A branch-off with no explicit ref starts from the base the client resolved; without this the
	// resolver would ask git for the default branch and ignore a base the user had already pinned.
	if input.RefName == "" && input.Action == "branch-off" {
		input.RefName = baseBranch
	}
	if checkoutSource != nil {
		input.CheckoutSource = &workspace.CheckoutSource{
			Number:      checkoutSource.Number,
			Forge:       checkoutSource.Forge,
			ProjectPath: checkoutSource.ProjectPath,
		}
	}
	return input
}

func (s *Server) ensureProjectForWorktreeSource(projectRoot, projectID string) (store.ProjectRecord, error) {
	if workspace.ResolveWorktreeOwnership(s.worktreesBaseDir(), projectRoot).Owned {
		prj, _, err := s.ensureWorkspaceForCwd(projectRoot)
		return prj, err
	}
	prj, err := s.store.EnsureProjectForWorktree(projectRoot, projectID)
	if err != nil {
		return store.ProjectRecord{}, err
	}
	s.announceProject(prj)
	return prj, nil
}

func worktreeTargetBranch(intent workspace.WorktreeIntent, slug string) string {
	switch intent.Kind {
	case workspace.IntentCheckoutChangeRequest:
		return strings.TrimSpace(intent.HeadRef)
	default:
		if b := strings.TrimSpace(intent.BranchName); b != "" {
			return b
		}
		return strings.TrimSpace(slug)
	}
}

// createWorktreeWorkspace cuts a BySpace worktree from projectRoot and registers a workspace on it:
// the record, its broadcast, the base metadata inside the worktree, and the setup run.
//
// The workspace.create handler and the schedule runner (a run with worktree isolation) both create
// worktree workspaces; sharing this keeps the untrusted-source guard and setup scheduling in one place.
func (s *Server) createWorktreeWorkspace(
	ctx context.Context,
	projectRoot string,
	intentInput workspace.WorktreeIntentInput,
	firstAgentContext *workspaceFirstAgent,
) (store.WorkspaceRecord, store.ProjectRecord, error) {
	return s.createWorktreeWorkspaceWithProject(ctx, projectRoot, "", intentInput, firstAgentContext, true)
}

func (s *Server) createWorktreeWorkspaceWithSetup(
	ctx context.Context,
	projectRoot string,
	intentInput workspace.WorktreeIntentInput,
	firstAgentContext *workspaceFirstAgent,
	startSetup bool,
) (store.WorkspaceRecord, store.ProjectRecord, error) {
	return s.createWorktreeWorkspaceWithProject(ctx, projectRoot, "", intentInput, firstAgentContext, startSetup)
}

func (s *Server) createWorktreeWorkspaceWithProject(
	ctx context.Context,
	projectRoot string,
	projectID string,
	intentInput workspace.WorktreeIntentInput,
	firstAgentContext *workspaceFirstAgent,
	startSetup bool,
) (store.WorkspaceRecord, store.ProjectRecord, error) {
	prj, err := s.ensureProjectForWorktreeSource(projectRoot, projectID)
	if err != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, err
	}
	if prj.Kind == "non_git" {
		if conflict, cErr := s.store.FindActiveWorkspaceConflict("", prj.ProjectID, prj.Kind, "", prj.RootPath, ""); cErr != nil {
			return store.WorkspaceRecord{}, store.ProjectRecord{}, cErr
		} else if conflict != nil {
			return store.WorkspaceRecord{}, store.ProjectRecord{}, conflict
		}
	}
	// Resolve through the same resolver the worktree RPCs use: the client speaks action + refName +
	// checkoutSource, and reading only some of those fields silently dropped the branch the user
	// picked in the starting-ref picker.
	intent, err := workspace.ResolveWorktreeIntent(ctx, intentInput, projectRoot, workspace.WorktreeIntentDeps{
		Forge:         workspace.DetectForge(ctx, projectRoot),
		DefaultBranch: workspace.ResolveDefaultBranch,
	})
	if err != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, err
	}

	wtBase := filepath.Join(s.homeDir, "worktrees")
	wtPath, slug, err := workspace.WorktreePath(ctx, projectRoot, wtBase, intentInput.WorktreeSlug)
	if err != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, err
	}
	targetBranch := worktreeTargetBranch(intent, slug)
	if conflict, cErr := s.store.FindActiveWorkspaceConflict(wtPath, prj.ProjectID, prj.Kind, targetBranch, prj.RootPath, ""); cErr != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, cErr
	} else if conflict != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, conflict
	}
	if (intent.Kind == workspace.IntentCheckoutBranch || intent.Kind == workspace.IntentCheckoutChangeRequest) && strings.TrimSpace(targetBranch) != "" {
		for _, occupied := range s.occupiedBranchesForCwd(ctx, projectRoot) {
			if occupied == strings.TrimSpace(targetBranch) {
				return store.WorkspaceRecord{}, store.ProjectRecord{}, &store.WorkspaceConflictError{
					Code:    store.WorkspaceConflictBranchOccupied,
					Cwd:     projectRoot,
					Branch:  strings.TrimSpace(targetBranch),
					Message: fmt.Sprintf("Branch %q is already checked out in another workspace or worktree.", strings.TrimSpace(targetBranch)),
				}
			}
		}
	}
	unlock := s.lockWorktreeLifecycle(wtPath)
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	wtPath, branch, err := intent.Create(ctx, projectRoot, wtBase, slug)
	if err != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, err
	}
	rollback := func() error {
		if intent.Kind != workspace.IntentCheckoutBranch && intent.ChangeRequestNumber == 0 {
			return workspace.RemoveWorktreeFromDisk(ctx, wtPath)
		}
		// The lifecycle lock is held through registration. Roll back a clean,
		// unreferenced checkout through the same guard as ordinary archive.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		target := worktreeCleanupTarget{repoRoot: projectRoot, path: wtPath}
		guard := func() error {
			if err := s.checkWorktreeCleanupTarget(target); err != nil {
				return err
			}
			_, err := workspace.VerifyWorktreeBranch(cleanupCtx, wtPath, branch)
			return err
		}
		return workspace.WithCheckoutMutation(cleanupCtx, projectRoot, func() error {
			return workspace.RemoveCleanWorktree(cleanupCtx, projectRoot, wtPath, guard)
		})
	}
	conflict, conflictErr := s.store.FindActiveWorkspaceConflict(wtPath, prj.ProjectID, prj.Kind, branch, prj.RootPath, "")
	if conflictErr == nil && conflict != nil {
		conflictErr = conflict
	}
	if conflictErr != nil {
		if cleanupErr := rollback(); cleanupErr != nil && intent.Kind == workspace.IntentCheckoutBranch {
			conflictErr = errors.Join(conflictErr, cleanupErr)
		}
		return store.WorkspaceRecord{}, store.ProjectRecord{}, conflictErr
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	repoRoot := prj.RootPath
	displayName := branch
	if displayName == "" {
		displayName = store.DeriveWorkspaceDisplayName(wtPath)
	}
	branchAutoNameEligible := intent.Kind == workspace.IntentBranchOff && strings.TrimSpace(intentInput.BranchName) == ""
	var initialAutoBranch *string
	if branchAutoNameEligible && strings.TrimSpace(branch) != "" {
		b := strings.TrimSpace(branch)
		initialAutoBranch = &b
	}
	wsRec := store.WorkspaceRecord{
		WorkspaceID:            store.NewWorkspaceID(),
		ProjectID:              prj.ProjectID,
		Cwd:                    wtPath,
		Kind:                   "worktree",
		DisplayName:            displayName,
		Branch:                 &branch,
		BranchAutoNameEligible: branchAutoNameEligible,
		InitialAutoBranch:      initialAutoBranch,
		WorktreeRoot:           &wtPath,
		MainRepoRoot:           &repoRoot,
		IsBySpaceOwnedWorktree: true,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	wsRec.UntrustedSource = changeRequestSource(intent, wsRec.WorkspaceID)
	// Publish the gate before registration so another opener cannot see a trusted checkout.
	if err := s.writeCreatedWorktreeMetadata(wtPath, intent, branch, wsRec.WorkspaceID); err != nil && wsRec.UntrustedSource != nil {
		return store.WorkspaceRecord{}, prj, errors.Join(err, rollback())
	}
	if s.beforeWorktreeWorkspaceRegister != nil {
		s.beforeWorktreeWorkspaceRegister(wtPath)
	}
	statusOverride := createdWorkspaceStatusOverride(firstAgentContext)
	if statusOverride == bucketRunning {
		// Arm the pending-initial-agent guard before persisting wsRec so concurrent git/diffstat
		// observers (like broadcastCheckoutStatusUpdate below) cannot announce "done" first.
		s.markPendingInitialAgent(wsRec.WorkspaceID)
	}
	if intent.Kind == workspace.IntentCheckoutBranch {
		err = workspace.WithCheckoutMutation(ctx, projectRoot, func() error {
			if _, err := workspace.VerifyWorktreeBranch(ctx, wtPath, branch); err != nil {
				return err
			}
			return s.store.UpsertWorkspace(wsRec)
		})
	} else {
		err = s.store.UpsertWorkspace(wsRec)
	}
	if err != nil {
		if statusOverride == bucketRunning {
			s.clearPendingInitialAgent(wsRec.WorkspaceID)
		}
		cleanupErr := rollback()
		if cleanupErr != nil {
			cleanupErr = fmt.Errorf("remove unregistered worktree %s: %w", wtPath, cleanupErr)
		}
		return store.WorkspaceRecord{}, prj, errors.Join(fmt.Errorf("register worktree workspace: %w", err), cleanupErr)
	}
	unlock()
	locked = false
	s.broadcastCheckoutStatusUpdate(ctx, wsRec.Cwd)
	s.broadcastWorkspaceUpsertStatus(wsRec, prj, statusOverride)
	if firstAgentContext != nil {
		s.scheduleWorktreeBranchAutoName(wsRec, *firstAgentContext)
	}

	// Setup must not block the caller: a worktree whose setup is slow is still openable, and the
	// timeline carries the progress.
	//
	// Run even when there is nothing to run: a project with no setup still needs a "completed"
	// snapshot, otherwise a client waiting for progress waits forever. Node emits the empty
	// completed progress for exactly this case.
	if startSetup {
		s.startWorkspaceSetup(wsRec)
	}
	return wsRec, prj, nil
}

func (s *Server) startWorkspaceSetup(wsRec store.WorkspaceRecord) {
	branch := ""
	if wsRec.Branch != nil {
		branch = *wsRec.Branch
	}
	go s.runWorkspaceSetup(wsRec.WorkspaceID, wsRec.Cwd, branch, workspace.ReadSetupCommands(wsRec.Cwd))
}

// writeCreatedWorktreeMetadata records what a fresh worktree was cut from.
//
// Both create paths (workspace.create and create_byspace_worktree) have to write it. It lives
// inside the worktree, so it survives the registry being lost or rebuilt, and it is how the
// client shows the base and the daemon picks a diff base without asking the forge on every
// request.
//
// A checkout-branch worktree has no distinct base — Node records null there — so only the
// change-request hint is written.
func (s *Server) writeCreatedWorktreeMetadata(worktreePath string, intent workspace.WorktreeIntent, branch, checkoutID string) error {
	baseRefName := workspace.NormalizeBaseRefName(intent.BaseBranch)
	switch intent.Kind {
	case workspace.IntentCheckoutBranch:
		baseRefName = workspace.NormalizeBaseRefName(intent.BranchName)
	case workspace.IntentCheckoutChangeRequest:
		// A change request's base is the PR's base branch. Reading BaseBranch, which only
		// branch-off sets, left every PR worktree without metadata, so its PR could not be found
		// again once the branch was renamed or the head was a fork's.
		baseRefName = workspace.NormalizeBaseRefName(intent.BaseRefName)
	}
	if baseRefName == "" {
		return errors.New("missing worktree base")
	}
	meta := workspace.WorktreeMetadata{
		UntrustedSource: changeRequestSource(intent, checkoutID),
		Version:         2,
		BaseRefName:     baseRefName,
		BaseRef:         intent.BaseRef,
	}
	if intent.Kind == workspace.IntentCheckoutChangeRequest {
		// The head's owner login, and only for a fork's PR: HeadRepository is "owner/name", and a
		// same-repository PR has no owner to match.
		headOwner := ""
		if intent.IsCrossRepository {
			headOwner, _, _ = strings.Cut(intent.HeadRepository, "/")
		}
		meta.ChangeRequestLookupTarget = &workspace.ChangeRequestLookupTarget{
			HeadRef:             intent.HeadRef,
			HeadRepositoryOwner: headOwner,
			ChangeRequestNumber: intent.ChangeRequestNumber,
			LocalBranchName:     branch,
		}
	}
	return workspace.WriteWorktreeMetadata(worktreePath, meta)
}
