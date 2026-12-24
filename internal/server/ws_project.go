package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/proc"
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
	var req struct {
		RequestID  string  `json:"requestId"`
		ProjectID  string  `json:"projectId"`
		CustomName *string `json:"customName"`
	}
	_ = json.Unmarshal(raw, &req)
	projects, _ := s.store.ListProjects()
	for _, p := range projects {
		if p.ProjectID == req.ProjectID {
			var next *string
			if req.CustomName != nil && strings.TrimSpace(*req.CustomName) != "" {
				trimmed := strings.TrimSpace(*req.CustomName)
				next = &trimmed
			}
			p.CustomName = next
			p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
			_ = s.store.UpsertProject(p)
			// The response only answers the caller. Without the broadcast the sidebar keeps the old name until a
			// full refetch, so renaming a project looked like it did nothing.
			s.broadcastProjectUpsert(s.projectDescriptor(p))
			_ = s.sendSessionMsg(ctx, sink, "project.rename.response", map[string]any{
				"requestId":  req.RequestID,
				"projectId":  req.ProjectID,
				"accepted":   true,
				"customName": next,
				"error":      nil,
			})
			return
		}
	}
	_ = s.sendSessionMsg(ctx, sink, "project.rename.response", map[string]any{
		"requestId":  req.RequestID,
		"projectId":  req.ProjectID,
		"accepted":   false,
		"customName": nil,
		"error":      "Project not found",
	})
}

func (s *Server) handleProjectRemove(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		ProjectID string `json:"projectId"`
	}
	_ = json.Unmarshal(raw, &req)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// Read both registries before touching native or local state so a corrupt store is
	// reported without partially tearing down the project.
	projects, err := s.store.ListProjects()
	if err != nil {
		s.rejectProjectRemove(ctx, sink, req.RequestID, req.ProjectID, fmt.Errorf("list projects: %w", err))
		return
	}
	var project store.ProjectRecord
	found := false
	for _, p := range projects {
		if p.ProjectID == req.ProjectID {
			project = p
			found = true
			break
		}
	}
	if !found {
		s.rejectProjectRemove(ctx, sink, req.RequestID, req.ProjectID, store.ErrProjectNotFound)
		return
	}
	workspaces, err := s.store.ListWorkspaces()
	if err != nil {
		s.rejectProjectRemove(ctx, sink, req.RequestID, req.ProjectID, fmt.Errorf("list workspaces: %w", err))
		return
	}
	removed := make([]store.WorkspaceRecord, 0)
	for _, w := range workspaces {
		if w.ProjectID == req.ProjectID && w.ArchivedAt == nil {
			removed = append(removed, w)
		}
	}

	// The native archive is best-effort on removal. A provider that cannot archive natively
	// (CLI missing, older version, offline) used to abort the whole removal, which left the
	// project active with no way to retry: the agent's thread is what failed. Removing the
	// project locally is what the user asked for, so the teardown always runs and the native
	// failure is logged instead.
	native := s.newNativeArchiveBatch()
	var localErr error
	for _, workspace := range removed {
		if err := s.archiveWorkspaceAgentsNative(ctx, workspace.WorkspaceID, native); err != nil {
			log.Printf("project remove: native archive failed for workspace %s: %v", workspace.WorkspaceID, err)
		}
		if err := s.teardownArchivedWorkspaceLocal(workspace.WorkspaceID, now); err != nil {
			log.Printf("project remove: local teardown failed for workspace %s: %v", workspace.WorkspaceID, err)
			localErr = errors.Join(localErr, err)
		}
		if err := native.restoreActive(ctx); err != nil {
			log.Printf("project remove: native restore failed for workspace %s: %v", workspace.WorkspaceID, err)
			localErr = errors.Join(localErr, err)
		}
		if localErr != nil {
			break
		}
	}
	if localErr != nil {
		s.rejectProjectRemove(ctx, sink, req.RequestID, req.ProjectID, localErr)
		return
	}

	// Archive the local records only after every local teardown succeeded. Persist the
	// workspaces before the project and roll them back if the project write fails, so a
	// partial write never hides an active project or workspace.
	archivedWS := make([]string, 0, len(removed))
	rollbackRecords := make([]store.WorkspaceRecord, 0, len(removed))
	rollback := func() error {
		var rollbackErr error
		for _, original := range rollbackRecords {
			if err := s.store.UpsertWorkspace(original); err != nil {
				rollbackErr = errors.Join(rollbackErr, err)
			}
		}
		return rollbackErr
	}
	for _, workspace := range removed {
		saved, err := s.store.ArchiveWorkspace(workspace.WorkspaceID, now)
		if err != nil {
			s.rejectProjectRemove(ctx, sink, req.RequestID, req.ProjectID, errors.Join(err, rollback()))
			return
		}
		if saved == nil {
			continue
		}
		archivedWS = append(archivedWS, saved.WorkspaceID)
		rollbackRecords = append(rollbackRecords, workspace)
	}
	project.ArchivedAt = &now
	project.UpdatedAt = now
	if err := s.store.UpsertProject(project); err != nil {
		s.rejectProjectRemove(ctx, sink, req.RequestID, req.ProjectID, errors.Join(err, rollback()))
		return
	}
	// Node deletes the removed project's custom icon with it.
	if err := s.store.RemoveProjectCustomIcon(req.ProjectID); err != nil {
		log.Printf("project remove: remove custom icon failed for project %s: %v", req.ProjectID, err)
	}
	s.projectIcons.Delete(req.ProjectID)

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
				"removedProjectId": req.ProjectID,
			}, nil, wsID, includeSequence)
		})
	}
	if len(archivedWS) == 0 {
		s.broadcastProjectRemoved(req.ProjectID, nil)
	}

	_ = s.sendSessionMsg(ctx, sink, "project.remove.response", map[string]any{
		"requestId":           req.RequestID,
		"projectId":           req.ProjectID,
		"accepted":            true,
		"removedWorkspaceIds": archivedWS,
		"error":               nil,
	})
}

func (s *Server) rejectProjectRemove(ctx context.Context, sink frameSink, requestID, projectID string, err error) {
	_ = s.sendSessionMsg(ctx, sink, "project.remove.response", map[string]any{
		"requestId":           requestID,
		"projectId":           projectID,
		"accepted":            false,
		"removedWorkspaceIds": []string{},
		"error":               err.Error(),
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
		_ = s.sendSessionMsg(ctx, sink, "open_project_response", map[string]any{
			"requestId": req.RequestID,
			"workspace": nil,
			"error":     "Directory not found",
			"errorCode": "directory_not_found",
		})
		return
	}
	prj, ws, err := s.ensureWorkspaceForCwd(cwd)
	if err != nil {
		_ = s.sendSessionMsg(ctx, sink, "open_project_response", map[string]any{
			"requestId": req.RequestID,
			"workspace": nil,
			"error":     err.Error(),
		})
		return
	}
	_ = s.sendSessionMsg(ctx, sink, "open_project_response", map[string]any{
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
	checker := s.scopeCheckerForSink(sink)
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
		opts.PathFormat = dirstream.FormatRelative
		opts.PathQueryPolicy = dirstream.PolicySlashes
		opts.BlankQueryBehavior = dirstream.BlankChildren
		opts.TraversableHiddenDirectoryNames = dirstream.WorkspaceSearchHiddenDirectories
		opts.RespectGitIgnore = true
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "directory_suggestions_response", map[string]any{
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
	checker := s.scopeCheckerForSink(sink)
	dirs := make([]string, 0, len(entries))
	rows := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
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

	_ = s.sendSessionMsg(ctx, sink, "directory_suggestions_response", map[string]any{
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
		ArchiveRequestID string `json:"archiveRequestId"`
		Force            bool   `json:"force"`
		RequestID        string `json:"requestId"`
		WorkspaceID      string `json:"workspaceId"`
		WorktreePath     string `json:"worktreePath"`
		Scope            string `json:"scope"`
		RepoRoot         string `json:"repoRoot"`
		BranchName       string `json:"branchName"`
	}
	_ = json.Unmarshal(raw, &req)
	if msgType == "archive_workspace_request" && req.WorkspaceID != "" {
		s.closeWorkspaceServiceTunnels(req.WorkspaceID)
	}
	ids := make([]string, 1)
	ids[0] = req.WorkspaceID
	if msgType == "byspace_worktree_archive_request" {
		ids = s.worktreeArchiveTargets(req.WorktreePath, req.RepoRoot, req.BranchName, req.WorkspaceID, req.Scope)
	}
	archiveID := req.ArchiveRequestID
	if msgType != undoOperation {
		archiveID = req.RequestID
	}
	run := s.reserveWorkspaceOperation(ctx, workspaceOperationKind(msgType), ids, req.Force, "", archiveID)
	return func() {
		result := run()
		var failure *string
		if result.err != nil {
			message := result.err.Error()
			failure = &message
		}
		switch msgType {
		case "byspace_worktree_archive_request":
			var checkoutErr any
			if failure != nil {
				checkoutErr = map[string]any{"code": "UNKNOWN", "message": *failure}
			}
			_ = s.sendSessionMsg(ctx, sink, "byspace_worktree_archive_response", map[string]any{
				"requestId": req.RequestID, "success": result.err == nil, "removedAgents": make([]string, 0), "error": checkoutErr, "directoryLeftBehind": result.left,
			})
		case archiveOperation:
			_ = s.sendSessionMsg(ctx, sink, "archive_workspace_response", map[string]any{
				"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "archivedAt": result.archivedAt, "canceled": result.canceled,
				"requiresConfirmation": errors.Is(result.err, errArchiveNeedsConfirmation), "directoryLeftBehind": result.left, "error": failure,
			})
		default:
			resp := map[string]any{"requestId": req.RequestID, "workspaceId": req.WorkspaceID, "accepted": result.err == nil, "error": failure}
			var conflict *store.WorkspaceConflictError
			if errors.As(result.err, &conflict) && conflict.ExistingWorkspaceID != "" {
				resp["conflictingWorkspaceId"] = conflict.ExistingWorkspaceID
			}
			if msgType == undoOperation {
				_ = s.sendSessionMsg(ctx, sink, "workspace.archive.undo.response", resp)
			} else {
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

func (s *Server) handleWorkspacePinSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		WorkspaceID string `json:"workspaceId"`
		Pinned      bool   `json:"pinned"`
	}
	_ = json.Unmarshal(raw, &req)
	workspaces, _ := s.store.ListWorkspaces()
	for _, w := range workspaces {
		if w.WorkspaceID == req.WorkspaceID {
			now := time.Now().UTC().Format(time.RFC3339Nano)
			var pinnedAt *string
			if req.Pinned {
				pinnedAt = &now
			}
			w.PinnedAt = pinnedAt
			w.UpdatedAt = now
			_ = s.store.UpsertWorkspace(w)
			if prj, ok := s.projectForWorkspace(w.ProjectID); ok {
				s.broadcastWorkspaceUpsert(w, prj)
			}
			_ = s.sendSessionMsg(ctx, sink, "workspace.pin.set.response", map[string]any{
				"requestId":   req.RequestID,
				"workspaceId": req.WorkspaceID,
				"accepted":    true,
				"pinnedAt":    pinnedAt,
				"error":       nil,
			})
			return
		}
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.pin.set.response", map[string]any{
		"requestId":   req.RequestID,
		"workspaceId": req.WorkspaceID,
		"accepted":    false,
		"pinnedAt":    nil,
		"error":       "Workspace not found",
	})
}

func (s *Server) handleWorkspaceAttention(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	if msgType == "workspace.mark_unread.request" {
		var req struct {
			RequestID   string `json:"requestId"`
			WorkspaceID string `json:"workspaceId"`
		}
		_ = json.Unmarshal(raw, &req)

		// Flag the most recently active finished agent in this workspace. The precondition is
		// what stops a running agent (or one already flagged) from being marked: marking either
		// would move the timestamp forward and re-notify the user about nothing new.
		var markedID any
		var errText any
		if rec, ok := s.firstMarkableAgent(req.WorkspaceID); ok {
			if s.markAgentUnread(rec.ID) {
				markedID = rec.ID
			} else {
				errText = "Agent is no longer finished and read: " + rec.ID
			}
		} else {
			errText = "Workspace has no finished agent to mark unread: " + req.WorkspaceID
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.mark_unread.response", map[string]any{
			"requestId":     req.RequestID,
			"workspaceId":   req.WorkspaceID,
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

	cleared := make([]string, 0, 4)
	results := make([]any, 0, len(workspaceIDs))
	for _, wsID := range workspaceIDs {
		clearedHere := make([]string, 0, 4)
		for _, rec := range s.workspaceAttentionCandidates(wsID) {
			if s.clearAgentAttention(rec.ID) {
				clearedHere = append(clearedHere, rec.ID)
			}
		}
		cleared = append(cleared, clearedHere...)
		results = append(results, map[string]any{
			"workspaceId":     wsID,
			"clearedAgentIds": clearedHere,
			"success":         true,
			"error":           nil,
		})
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.clear_attention.response", map[string]any{
		"requestId":       req.RequestID,
		"workspaceId":     req.WorkspaceID,
		"clearedAgentIds": cleared,
		"results":         results,
		"success":         true,
		"error":           nil,
	})
}

func (s *Server) handleWorkspaceLabels(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var base struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &base)

	switch msgType {
	case "workspace.label.list.request":
		// The request both reads the catalog and, when `subscribe` is present, owns the live
		// `workspace.label.update` stream for this session. `sync` carries the replica's cursor;
		// a current cursor answers with an empty changes response and a stale or incompatible one
		// falls back to a coherent snapshot.
		var req struct {
			Subscribe json.RawMessage `json:"subscribe"`
			Sync      *struct {
				Generation string `json:"generation"`
				AfterSeq   *int   `json:"afterSeq"`
			} `json:"sync"`
		}
		_ = json.Unmarshal(raw, &req)
		subscribed := workspaceLabelSubscribes(req.Subscribe)
		var cursor *workspaceLabelSyncCursor
		if req.Sync != nil && req.Sync.AfterSeq != nil {
			cursor = &workspaceLabelSyncCursor{Generation: req.Sync.Generation, AfterSeq: *req.Sync.AfterSeq}
		}

		labels := &s.workspaceLabels
		labels.ops.Lock()
		// A connection that already owns a label stream may have received updates, an older list
		// response, or both before this request is answered. Those frames can advance its replica
		// past the cursor sent with this request, so a compressed delta computed from that older
		// cursor cannot be layered on top safely. Reset it with a snapshot instead. A fresh
		// connection has received no label traffic yet and can still replay its persisted cursor
		// incrementally from the journal.
		hadStream := s.hasLabelSubscriber(sink) || labels.hasSink(sink)
		if hadStream {
			cursor = nil
		}
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			// A failed read leaves the existing stream and any already-queued frames untouched;
			// this request only answers with its own error, queued at its position under ops.
			reply := s.queueLabelError(sink, base.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		if subscribed {
			// A new list request supersedes the previous live stream for this session after the
			// catalog read succeeds. The snapshot below carries the net effect of queued updates
			// that are dropped here.
			s.removeLabelSubscriber(sink)
			labels.clearSinkUpdates(sink)
		}
		labels.reconcileLocked(catalog)
		changeLabels, removals, mode := labels.synchronizeLocked(catalog, cursor)
		response := map[string]any{
			"requestId": base.RequestID,
			"labels":    changeLabels,
			"sync": map[string]any{
				"mode":       mode,
				"generation": catalog.Generation,
				"headSeq":    catalog.HeadSeq,
				"removals":   removals,
			},
		}
		var reply workspaceLabelReply
		if !subscribed {
			reply = labels.queueLabelReply(sink, "workspace.label.list.response", response)
		} else {
			s.addLabelSubscriber(sink)
			active := s.activeLabelSubscribers()
			activeSet := make(map[frameSink]bool, len(active))
			for _, activeSink := range active {
				activeSet[activeSink] = true
			}
			labels.mu.Lock()
			labels.retainSinksLocked(activeSet)
			labels.ensureSinkLocked(s, sink, ctx)
			reply = labels.enqueueReplyLocked(sink, "workspace.label.list.response", response)
			labels.mu.Unlock()
		}
		labels.ops.Unlock()
		if subscribed && !reply.queued {
			s.removeLabelSubscriber(sink)
		}
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.assignment.set.request":
		var req struct {
			RequestID   string                `json:"requestId"`
			WorkspaceID string                `json:"workspaceId"`
			Label       store.LabelDefinition `json:"label"`
			Assigned    bool                  `json:"assigned"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		result, err := s.store.SetWorkspaceLabelAssignment(req.WorkspaceID, req.Label, req.Assigned)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		// Assigning an unknown label creates it, which is how the picker's "create" page
		// commits (one RPC, not two). The catalog must advance so other clients see the row.
		var deliveries []workspaceLabelDelivery
		if result.CatalogChanged {
			deliveries = s.pushLabelUpdate(result.Revision, "", result.Label, "upsert")
		}
		reply := s.queueLabelMutationReply(sink, "workspace.label.assignment.set.response", map[string]any{
			"requestId":       req.RequestID,
			"label":           result.Label,
			"workspaceLabels": result.WorkspaceLabels,
		}, deliveries)
		labels.ops.Unlock()
		s.flushWorkspaceLabelDeliveries(deliveries)
		// The workspace now carries a different label set. Emitting the workspace is what makes the picker's
		// checkbox and the sidebar's label chips change: the response only answers this caller, and the picker
		// re-derives its checked state from the workspace record.
		if result.Workspace != nil {
			s.broadcastWorkspaceRecords([]store.WorkspaceRecord{*result.Workspace})
		}
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.update.request":
		// Both fields are optional and an omitted one is left alone, so they are pointers: an empty
		// string is a name the daemon must refuse, not "unchanged".
		var req struct {
			RequestID string  `json:"requestId"`
			Name      string  `json:"name"`
			NewName   *string `json:"newName"`
			Color     *string `json:"color"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		result, err := s.store.UpdateLabel(req.Name, req.NewName, req.Color)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		var deliveries []workspaceLabelDelivery
		if result.Changed {
			deliveries = s.pushLabelUpdate(result.Revision, result.PreviousName, result.Label, "upsert")
		}
		reply := s.queueLabelMutationReply(sink, "workspace.label.update.response", map[string]any{
			"requestId":              req.RequestID,
			"label":                  result.Label,
			"affectedWorkspaceCount": len(result.Workspaces),
		}, deliveries)
		labels.ops.Unlock()
		s.flushWorkspaceLabelDeliveries(deliveries)
		// A rename rewrote the assignments; without the workspace frames every client kept showing
		// the old chip (and then none, once the catalog frame removed the old name) until a reload.
		s.broadcastWorkspaceRecords(result.Workspaces)
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.delete.request":
		var req struct {
			RequestID string `json:"requestId"`
			Name      string `json:"name"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		catalog, err := s.store.LoadLabelCatalog()
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		labels.reconcileLocked(catalog)
		result, err := s.store.DeleteLabel(req.Name)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		var deliveries []workspaceLabelDelivery
		if result.DeletedName != "" {
			deliveries = s.pushLabelUpdate(result.Revision, result.DeletedName, store.LabelDefinition{}, "remove")
		}
		reply := s.queueLabelMutationReply(sink, "workspace.label.delete.response", map[string]any{
			"requestId":              req.RequestID,
			"affectedWorkspaceCount": len(result.Workspaces),
		}, deliveries)
		labels.ops.Unlock()
		s.flushWorkspaceLabelDeliveries(deliveries)
		s.broadcastWorkspaceRecords(result.Workspaces)
		s.deliverLabelReply(ctx, sink, reply)
	case "workspace.label.delete.inspect.request":
		var req struct {
			RequestID string `json:"requestId"`
			Name      string `json:"name"`
		}
		_ = json.Unmarshal(raw, &req)
		labels := &s.workspaceLabels
		labels.ops.Lock()
		affected, err := s.store.InspectLabelUsage(req.Name)
		if err != nil {
			reply := s.queueLabelError(sink, req.RequestID, msgType, err)
			labels.ops.Unlock()
			s.deliverLabelReply(ctx, sink, reply)
			return
		}
		reply := labels.queueLabelReply(sink, "workspace.label.delete.inspect.response", map[string]any{
			"requestId":              req.RequestID,
			"affectedWorkspaceCount": affected,
		})
		labels.ops.Unlock()
		s.deliverLabelReply(ctx, sink, reply)
	}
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

func (s *Server) handleProjectConfig(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var req struct {
		RequestID string         `json:"requestId"`
		RepoRoot  string         `json:"repoRoot"`
		Config    map[string]any `json:"config"`
		// expectedRevision is the optimistic lock the editor holds. Comparing it before the
		// write is what stops two open editors from silently overwriting each other — the
		// second save would otherwise discard the first with no indication.
		ExpectedRevision *struct {
			MtimeMs int64 `json:"mtimeMs"`
			Size    int   `json:"size"`
		} `json:"expectedRevision"`
	}
	_ = json.Unmarshal(raw, &req)
	cfgPath := filepath.Join(req.RepoRoot, "byspace.json")

	if msgType == "read_project_config_request" {
		b, err := os.ReadFile(cfgPath)
		if err != nil {
			missing := map[string]any{
				"requestId": req.RequestID,
				"repoRoot":  req.RepoRoot,
				"ok":        true,
				"config":    nil,
				"revision":  nil,
			}
			addUncommittedSetupFlag(missing, ctx, req.RepoRoot)
			_ = s.sendSessionMsg(ctx, sink, "read_project_config_response", missing)
			return
		}
		var parsed map[string]any
		if unmarshalErr := json.Unmarshal(b, &parsed); unmarshalErr != nil {
			// A broken byspace.json is a state the editor has to show, not one to paper over: answering `ok: true` with
			// a null config told the client the project simply had no config, so the form opened empty and the user's
			// next save overwrote the file they were trying to fix. The error union is keyed on `code`, and
			// `invalid_project_config` is what renders the read-error callout.
			_ = s.sendSessionMsg(ctx, sink, "read_project_config_response", map[string]any{
				"requestId": req.RequestID,
				"repoRoot":  req.RepoRoot,
				"ok":        false,
				"error": map[string]any{
					"code":    "invalid_project_config",
					"message": unmarshalErr.Error(),
				},
			})
			return
		}
		info, _ := os.Stat(cfgPath)
		var mtimeMs int64
		if info != nil {
			mtimeMs = info.ModTime().UnixMilli()
		}
		present := map[string]any{
			"requestId": req.RequestID,
			"repoRoot":  req.RepoRoot,
			"ok":        true,
			"config":    parsed,
			"revision": map[string]any{
				"mtimeMs": mtimeMs,
				"size":    len(b),
			},
		}
		addUncommittedSetupFlag(present, ctx, req.RepoRoot)
		_ = s.sendSessionMsg(ctx, sink, "read_project_config_response", present)
		return
	}

	// Optimistic lock: refuse the write when the file moved since the client read it.
	if req.ExpectedRevision != nil {
		if info, statErr := os.Stat(cfgPath); statErr == nil {
			if info.ModTime().UnixMilli() != req.ExpectedRevision.MtimeMs || int(info.Size()) != req.ExpectedRevision.Size {
				// The error shape is a discriminated union keyed on `code`, and the client uses
				// `currentRevision` to offer "reload and retry" without a second fetch.
				_ = s.sendSessionMsg(ctx, sink, "write_project_config_response", map[string]any{
					"requestId": req.RequestID,
					"repoRoot":  req.RepoRoot,
					"ok":        false,
					"error": map[string]any{
						"code": "stale_project_config",
						"currentRevision": map[string]any{
							"mtimeMs": info.ModTime().UnixMilli(),
							"size":    int(info.Size()),
						},
					},
				})
				return
			}
		} else if !os.IsNotExist(statErr) {
			// A stat failure other than "no file yet" means we cannot verify the lock.
			_ = s.sendSessionMsg(ctx, sink, "write_project_config_response", map[string]any{
				"requestId": req.RequestID,
				"repoRoot":  req.RepoRoot,
				"ok":        false,
				"error":     map[string]any{"code": "write_failed"},
			})
			return
		}
	}

	// Validate before writing: the daemon reads this file to run setup and scripts, so a wrong
	// shape silently disables them long after the edit that caused it.
	if validationErr := workspace.ValidateProjectConfig(req.Config); validationErr != nil {
		fmt.Fprintf(os.Stderr, "project config rejected for %s: %v\n", req.RepoRoot, validationErr)
		_ = s.sendSessionMsg(ctx, sink, "write_project_config_response", map[string]any{
			"requestId": req.RequestID,
			"repoRoot":  req.RepoRoot,
			"ok":        false,
			// The protocol's error union has no message field for this code, so the detail is
			// logged rather than invented on the wire.
			"error": map[string]any{"code": workspace.ConfigErrInvalidConfig},
		})
		return
	}

	b, _ := json.MarshalIndent(req.Config, "", "  ")
	if err := home.WriteAtomic(cfgPath, append(b, '\n'), 0o644); err != nil {
		_ = s.sendSessionMsg(ctx, sink, "write_project_config_response", map[string]any{
			"requestId": req.RequestID,
			"repoRoot":  req.RepoRoot,
			"ok":        false,
			"error":     map[string]any{"code": "write_failed"},
		})
		return
	}
	// Report the revision the file actually has now, so the editor's next save is locked to
	// the content it just wrote.
	var mtimeMs int64
	var size int
	if info, statErr := os.Stat(cfgPath); statErr == nil {
		mtimeMs = info.ModTime().UnixMilli()
		size = int(info.Size())
	} else {
		mtimeMs = time.Now().UnixMilli()
		size = len(b) + 1
	}
	written := map[string]any{
		"requestId": req.RequestID,
		"repoRoot":  req.RepoRoot,
		"ok":        true,
		"config":    req.Config,
		"revision": map[string]any{
			"mtimeMs": mtimeMs,
			"size":    size,
		},
	}
	// Reported after the write, so the warning clears the moment the user commits rather than needing a reload.
	addUncommittedSetupFlag(written, ctx, req.RepoRoot)
	_ = s.sendSessionMsg(ctx, sink, "write_project_config_response", written)
}

func (s *Server) handleWorkspaceScripts(ctx context.Context, sink frameSink, msgType string, raw json.RawMessage) {
	var req struct {
		RequestID   string `json:"requestId"`
		WorkspaceID string `json:"workspaceId"`
		ScriptName  string `json:"scriptName"`
		ProviderID  string `json:"providerId"`
	}
	_ = json.Unmarshal(raw, &req)

	var wsCwd string
	workspaces, _ := s.store.ListWorkspaces()
	for _, w := range workspaces {
		if w.WorkspaceID == req.WorkspaceID {
			wsCwd = w.Cwd
			break
		}
	}

	readScripts := func() []map[string]any {
		return s.workspaceScriptsPayload(req.WorkspaceID, wsCwd)
	}

	switch msgType {
	// The flat name is what the client's startWorkspaceScript method sends; the response type is
	// chosen by the request's own type so each caller gets the shape it asked for.
	case "start_workspace_script_request":
		script, err := s.startWorkspaceScript(ctx, req.WorkspaceID, req.ScriptName)
		var errText any
		if err != nil {
			errText = err.Error()
		}
		// terminalId is what the flat response has always carried, and the protocol still requires it: a script
		// started through the old path was shown in a terminal, and the caller attaches to that terminal by id.
		var terminalID any
		if script != nil {
			terminalID = script["terminalId"]
		}
		_ = s.sendSessionMsg(ctx, sink, "start_workspace_script_response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"terminalId":  terminalID,
			"script":      script,
			"error":       errText,
		})
		s.broadcastScriptStatus(req.WorkspaceID)

	case "workspace.script.list.request":
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.list.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scripts":     readScripts(),
			"error":       nil,
		})
	case "workspace.script.start.request":
		script, err := s.startWorkspaceScript(ctx, req.WorkspaceID, req.ScriptName)
		var errText any
		if err != nil {
			errText = err.Error()
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.start.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"script":      script,
			"error":       errText,
		})
		s.broadcastScriptStatus(req.WorkspaceID)
	case "workspace.script.stop.request":
		s.stopWorkspaceScript(req.WorkspaceID, req.ScriptName)
		script := s.workspaceScriptSnapshot(req.WorkspaceID, req.ScriptName)
		_ = s.sendSessionMsg(ctx, sink, "workspace.script.stop.response", map[string]any{
			"requestId":   req.RequestID,
			"workspaceId": req.WorkspaceID,
			"scriptName":  req.ScriptName,
			"script":      script,
			"error":       nil,
		})
		s.broadcastScriptStatus(req.WorkspaceID)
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

	case "file_download_token_request":
		var req struct {
			RequestID string `json:"requestId"`
			Cwd       string `json:"cwd"`
			Path      string `json:"path"`
		}
		_ = json.Unmarshal(raw, &req)
		fc, err := workspace.ReadFile(req.Cwd, req.Path)
		if err != nil {
			_ = s.sendSessionMsg(ctx, sink, "file_download_token_response", map[string]any{
				"cwd":       req.Cwd,
				"path":      req.Path,
				"token":     nil,
				"fileName":  nil,
				"mimeType":  nil,
				"size":      nil,
				"error":     err.Error(),
				"requestId": req.RequestID,
			})
			return
		}
		var b [12]byte
		_, _ = rand.Read(b[:])
		tok := "dl_" + hex.EncodeToString(b[:])
		fileName := filepath.Base(req.Path)
		s.mu.Lock()
		// Expired tokens are only *checked* on use, so without this they accumulate for the
		// life of the daemon: every file preview the user ever opened leaves an entry. Pruning
		// on issue is cheap because the map is tiny at any moment.
		s.pruneDownloadTokensLocked()
		s.downloadTokens[tok] = downloadTokenEntry{
			absPath:   filepath.Join(req.Cwd, req.Path),
			fileName:  fileName,
			mimeType:  fc.MimeType,
			size:      fc.Size,
			expiresAt: time.Now().Add(5 * time.Minute),
		}
		s.mu.Unlock()
		_ = s.sendSessionMsg(ctx, sink, "file_download_token_response", map[string]any{
			"cwd":       req.Cwd,
			"path":      req.Path,
			"token":     tok,
			"fileName":  fileName,
			"mimeType":  fc.MimeType,
			"size":      fc.Size,
			"error":     nil,
			"requestId": req.RequestID,
		})

	case "file.upload.request":
		// The protocol sends only metadata here; the bytes follow as binary
		// FileBegin/FileChunk/FileEnd frames on the same socket. Reading a `data` field (which
		// the schema does not have) produced an empty file every time.
		var base struct {
			RequestID string `json:"requestId"`
		}
		_ = json.Unmarshal(raw, &base)
		var req struct {
			RequestID  string          `json:"requestId"`
			FileName   string          `json:"fileName"`
			MimeType   string          `json:"mimeType"`
			Size       float64         `json:"size"`
			ModifiedAt json.RawMessage `json:"modifiedAt"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			s.cancelPendingUpload(base.RequestID)
			_ = s.sendSessionMsg(ctx, sink, "file.upload.response", map[string]any{
				"requestId": base.RequestID,
				"file":      nil,
				"error":     "invalid file upload request: " + err.Error(),
			})
			return
		}
		modifiedAt := ""
		if len(req.ModifiedAt) > 0 {
			validModifiedAt := false
			if strings.TrimSpace(string(req.ModifiedAt)) != "null" {
				validModifiedAt = json.Unmarshal(req.ModifiedAt, &modifiedAt) == nil
			}
			if !validModifiedAt {
				s.cancelPendingUpload(req.RequestID)
				_ = s.sendSessionMsg(ctx, sink, "file.upload.response", map[string]any{
					"requestId": req.RequestID,
					"file":      nil,
					"error":     "invalid modifiedAt: expected a string",
				})
				return
			}
		}

		upload, uploadErr := s.beginUpload(req.RequestID, req.FileName, req.MimeType, int64(req.Size), modifiedAt)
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
		_ = s.sendSessionMsg(ctx, sink, "file.upload.accepted", map[string]any{
			"requestId": req.RequestID,
			"uploadId":  upload.id,
		})
	}
}

func (s *Server) handleHTTPFileDownload(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimSpace(r.URL.Query().Get("token"))
	if tok == "" {
		http.Error(w, `{"error":"Missing download token"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	entry, ok := s.downloadTokens[tok]
	if ok {
		delete(s.downloadTokens, tok)
	}
	s.mu.Unlock()

	if !ok || time.Now().After(entry.expiresAt) {
		http.Error(w, `{"error":"Invalid or expired token"}`, http.StatusForbidden)
		return
	}
	data, err := os.ReadFile(entry.absPath)
	if err != nil {
		http.Error(w, `{"error":"File not found"}`, http.StatusNotFound)
		return
	}
	safeName := strings.NewReplacer(`"`, "_", "\r", "_", "\n", "_").Replace(entry.fileName)
	w.Header().Set("Content-Type", entry.mimeType)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, safeName))
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// workspaceLabelJournalLimit bounds how far behind a client cursor may be for an incremental
// catch-up. Older cursors fall back to a snapshot instead of a delta missing removals.
const workspaceLabelJournalLimit = 256

// workspaceLabelQueueLimit bounds the frames waiting for one subscribed sink.
const workspaceLabelQueueLimit = 64

// workspaceLabelSyncCursor is the replica cursor parsed from `workspace.label.list.request.sync`.
type workspaceLabelSyncCursor struct {
	Generation string
	AfterSeq   int
}

// workspaceLabelChange is one catalog mutation in the in-memory journal.
type workspaceLabelChange struct {
	kind         string
	label        store.LabelDefinition
	name         string
	previousName string
}

type workspaceLabelJournalEntry struct {
	generation string
	seq        int
	change     workspaceLabelChange
}

// workspaceLabelOutbound is one frame queued for a subscribed sink. Frames are queued in order
// under workspaceLabelService.mu and drained by that sink's single writer.
type workspaceLabelOutbound struct {
	payload  map[string]any
	msgType  string
	response bool
	done     chan struct{}
}

type workspaceLabelReply struct {
	msgType    string
	payload    map[string]any
	done       chan struct{}
	queued     bool
	overflowed bool
}

type workspaceLabelSink struct {
	sink   frameSink
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	done   chan struct{}
	queue  []workspaceLabelOutbound
	closed bool
	// overflow records that this sink's bounded queue filled, so its writer closes the
	// connection instead of silently losing an update.
	overflow bool
}

// workspaceLabelService owns the label catalog journal and the ordered per-sink delivery queue.
//
// The store persists the generation, headSeq and current definitions, and this service records
// the changes this daemon publishes so a cursor behind the head can be caught up incrementally.
// A cursor older than the retained journal, from another generation, or ahead of the head gets a
// snapshot: a delta cannot repair a replica whose removals it no longer remembers.
type workspaceLabelService struct {
	// ops serializes every label operation: catalog reads/mutations, journal recording and the
	// replies they enqueue. Holding it across those steps keeps updates, lists, responses and
	// errors in commit order on each sink's single writer.
	ops sync.Mutex
	// mu guards queue state and sink lifecycle only; it is never held across store or network I/O.
	mu          sync.Mutex
	initialized bool
	generation  string
	headSeq     int
	journal     []workspaceLabelJournalEntry
	// baseline is the catalog state immediately before the retained journal starts.
	// Replaying from it gives the exact delta for any cursor still inside the journal.
	baselineKnown bool
	baselineSeq   int
	baseline      map[string]store.LabelDefinition
	closed        bool
	wg            sync.WaitGroup
	sinks         map[frameSink]*workspaceLabelSink
}

func workspaceLabelStateMap(labels []store.LabelDefinition) map[string]store.LabelDefinition {
	state := make(map[string]store.LabelDefinition, len(labels))
	for _, label := range labels {
		state[store.LabelKey(label.Name)] = label
	}
	return state
}

func cloneWorkspaceLabelState(state map[string]store.LabelDefinition) map[string]store.LabelDefinition {
	cloned := make(map[string]store.LabelDefinition, len(state))
	for key, label := range state {
		cloned[key] = label
	}
	return cloned
}

func applyWorkspaceLabelChange(state map[string]store.LabelDefinition, change workspaceLabelChange) {
	switch change.kind {
	case "remove":
		delete(state, store.LabelKey(change.name))
	case "upsert":
		if change.previousName != "" {
			delete(state, store.LabelKey(change.previousName))
		}
		state[store.LabelKey(change.label.Name)] = change.label
	}
}

func workspaceLabelSubscribes(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed[0] != '{' {
		return false
	}
	var subscribe struct {
		SubscriptionID string `json:"subscriptionId"`
	}
	if err := json.Unmarshal(raw, &subscribe); err != nil {
		return false
	}
	return strings.TrimSpace(subscribe.SubscriptionID) != ""
}

// reconcileLocked aligns the journal with the catalog read from the store. Assumes ops is held.
func (l *workspaceLabelService) reconcileLocked(catalog store.LabelCatalog) {
	if !l.initialized || l.generation != catalog.Generation || catalog.HeadSeq < l.headSeq {
		l.initialized = true
		l.generation = catalog.Generation
		l.headSeq = catalog.HeadSeq
		l.journal = nil
		l.baseline = workspaceLabelStateMap(catalog.Labels)
		l.baselineSeq = catalog.HeadSeq
		l.baselineKnown = true
		return
	}
	if catalog.HeadSeq > l.headSeq {
		// The catalog advanced without a recorded journal entry (for example a restored file).
		// No incremental history can cover that gap, so start a fresh baseline at the head.
		l.generation = catalog.Generation
		l.headSeq = catalog.HeadSeq
		l.journal = nil
		l.baseline = workspaceLabelStateMap(catalog.Labels)
		l.baselineSeq = catalog.HeadSeq
		l.baselineKnown = true
		return
	}
	if len(l.journal) == 0 || !l.baselineKnown {
		l.generation = catalog.Generation
		l.headSeq = catalog.HeadSeq
		l.journal = nil
		l.baseline = workspaceLabelStateMap(catalog.Labels)
		l.baselineSeq = catalog.HeadSeq
		l.baselineKnown = true
	}
}

// recordLocked appends one committed catalog change. Assumes ops is held.
func (l *workspaceLabelService) recordLocked(entry workspaceLabelJournalEntry) {
	if !l.initialized || l.generation != entry.generation || entry.seq != l.headSeq+1 {
		l.initialized = true
		l.generation = entry.generation
		l.headSeq = entry.seq - 1
		l.journal = nil
		l.baseline = nil
		l.baselineSeq = entry.seq - 1
		l.baselineKnown = false
	}
	l.headSeq = entry.seq
	l.journal = append(l.journal, entry)
	if len(l.journal) > workspaceLabelJournalLimit {
		trim := len(l.journal) - workspaceLabelJournalLimit
		if l.baselineKnown {
			for _, dropped := range l.journal[:trim] {
				applyWorkspaceLabelChange(l.baseline, dropped.change)
			}
			l.baselineSeq = l.journal[trim-1].seq
		} else {
			l.baselineSeq = l.journal[trim].seq - 1
		}
		l.journal = append([]workspaceLabelJournalEntry(nil), l.journal[trim:]...)
	}
}

// synchronizeLocked answers a list read for cursor. Assumes ops is held and the journal has been
// reconciled with catalog.
func (l *workspaceLabelService) synchronizeLocked(catalog store.LabelCatalog, cursor *workspaceLabelSyncCursor) ([]store.LabelDefinition, []map[string]any, string) {
	snapshotLabels := make([]store.LabelDefinition, 0, len(catalog.Labels))
	snapshotLabels = append(snapshotLabels, catalog.Labels...)
	removals := make([]map[string]any, 0)
	canCatchUp := cursor != nil &&
		cursor.Generation != "" &&
		cursor.Generation == l.generation &&
		cursor.AfterSeq >= 0 &&
		cursor.AfterSeq <= l.headSeq &&
		l.baselineKnown &&
		cursor.AfterSeq >= l.baselineSeq
	if !canCatchUp {
		return snapshotLabels, removals, "snapshot"
	}
	afterSeq := cursor.AfterSeq
	if afterSeq == l.headSeq {
		return []store.LabelDefinition{}, removals, "changes"
	}
	if len(l.journal) == 0 ||
		l.journal[0].seq != l.baselineSeq+1 ||
		l.journal[len(l.journal)-1].seq != l.headSeq {
		return snapshotLabels, removals, "snapshot"
	}

	cursorState := cloneWorkspaceLabelState(l.baseline)
	for _, entry := range l.journal {
		if entry.seq > afterSeq {
			break
		}
		applyWorkspaceLabelChange(cursorState, entry.change)
	}
	finalState := workspaceLabelStateMap(catalog.Labels)
	touched := make(map[string]bool)
	presentAtCursor := make(map[string]bool, len(cursorState))
	for key := range cursorState {
		presentAtCursor[key] = true
	}
	lastAbsentSeq := make(map[string]int)
	state := cloneWorkspaceLabelState(cursorState)
	for _, entry := range l.journal {
		if entry.seq <= afterSeq {
			continue
		}
		switch entry.change.kind {
		case "remove":
			touched[store.LabelKey(entry.change.name)] = true
		case "upsert":
			if entry.change.previousName != "" {
				touched[store.LabelKey(entry.change.previousName)] = true
			}
			touched[store.LabelKey(entry.change.label.Name)] = true
		}
		applyWorkspaceLabelChange(state, entry.change)
		for key := range presentAtCursor {
			_, present := state[key]
			if presentAtCursor[key] && !present {
				lastAbsentSeq[key] = entry.seq
			}
			presentAtCursor[key] = present
		}
	}

	labelsOut := make([]store.LabelDefinition, 0, len(catalog.Labels))
	for _, label := range catalog.Labels {
		key := store.LabelKey(label.Name)
		previous, existed := cursorState[key]
		if !existed || touched[key] || previous != label {
			labelsOut = append(labelsOut, label)
		}
	}
	type labelRemoval struct {
		name string
		seq  int
	}
	removalList := make([]labelRemoval, 0)
	for key, label := range cursorState {
		if _, present := finalState[key]; present {
			continue
		}
		seq := lastAbsentSeq[key]
		if seq <= afterSeq {
			return snapshotLabels, make([]map[string]any, 0), "snapshot"
		}
		removalList = append(removalList, labelRemoval{name: label.Name, seq: seq})
	}
	sort.Slice(removalList, func(i, j int) bool {
		if removalList[i].seq != removalList[j].seq {
			return removalList[i].seq < removalList[j].seq
		}
		return removalList[i].name < removalList[j].name
	})
	for _, removal := range removalList {
		removals = append(removals, map[string]any{"name": removal.name, "seq": removal.seq})
	}
	return labelsOut, removals, "changes"
}

func closeWorkspaceLabelOutbound(item workspaceLabelOutbound) {
	if item.done != nil {
		close(item.done)
	}
}

// ensureSinkLocked returns the live delivery state for sink, creating its single writer if the
// sink has no subscription yet. The writer is added to the service WaitGroup under mu so Close
// cannot race its start. Assumes mu is held.
func (l *workspaceLabelService) ensureSinkLocked(s *Server, sink frameSink, parent context.Context) *workspaceLabelSink {
	if l.closed || sink == nil {
		return nil
	}
	if l.sinks == nil {
		l.sinks = make(map[frameSink]*workspaceLabelSink)
	}
	if state := l.sinks[sink]; state != nil && !state.closed && state.ctx.Err() == nil {
		return state
	} else if state != nil {
		state.closed = true
		state.cancel()
		delete(l.sinks, sink)
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	state := &workspaceLabelSink{
		sink:   sink,
		ctx:    ctx,
		cancel: cancel,
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	l.sinks[sink] = state
	l.wg.Add(1)
	go s.runWorkspaceLabelWriter(state)
	return state
}

// retainSinksLocked cancels delivery state for sinks that no longer own a subscription, clearing
// queued frames so a disconnected or superseded session receives no further label traffic.
// Assumes mu is held.
func (l *workspaceLabelService) retainSinksLocked(activeSet map[frameSink]bool) {
	for sink, state := range l.sinks {
		if !activeSet[sink] {
			state.closed = true
			state.cancel()
			delete(l.sinks, sink)
		}
	}
}

// enqueueLocked appends one frame for a sink or, when its bounded queue is full, cancels that
// subscription and marks it for connection close so the loss is observable and recoverable via a
// fresh list cursor. Assumes mu is held.
func (l *workspaceLabelService) enqueueLocked(state *workspaceLabelSink, item workspaceLabelOutbound) (enqueued, overflowed bool) {
	if l.closed || state.closed || state.ctx.Err() != nil {
		closeWorkspaceLabelOutbound(item)
		return false, false
	}
	if len(state.queue) >= workspaceLabelQueueLimit {
		closeWorkspaceLabelOutbound(item)
		state.closed = true
		state.overflow = true
		state.cancel()
		if l.sinks[state.sink] == state {
			delete(l.sinks, state.sink)
		}
		return false, true
	}
	state.queue = append(state.queue, item)
	select {
	case state.wake <- struct{}{}:
	default:
	}
	return true, false
}

type workspaceLabelDelivery struct {
	sink     frameSink
	overflow bool
}

// activeLabelSubscribers snapshots the connected sinks that own a live label stream.
func (s *Server) activeLabelSubscribers() []frameSink {
	s.mu.Lock()
	defer s.mu.Unlock()
	sinks := make([]frameSink, 0, len(s.labelSubscribers))
	for sink := range s.labelSubscribers {
		if s.connections[sink] {
			sinks = append(sinks, sink)
		}
	}
	return sinks
}

// clearSinkUpdates drops queued live updates for a sink that is being superseded or unsubscribed,
// while keeping any pending correlated list responses. Assumes ops is held.
func (l *workspaceLabelService) clearSinkUpdates(sink frameSink) {
	l.mu.Lock()
	state := l.sinks[sink]
	if state == nil {
		l.mu.Unlock()
		return
	}
	kept := make([]workspaceLabelOutbound, 0, len(state.queue))
	dropped := make([]workspaceLabelOutbound, 0)
	for _, item := range state.queue {
		if item.response {
			kept = append(kept, item)
		} else {
			dropped = append(dropped, item)
		}
	}
	state.queue = kept
	l.mu.Unlock()
	for _, item := range dropped {
		closeWorkspaceLabelOutbound(item)
	}
}

// hasSink reports whether a sink has ever owned a delivery writer on this connection.
func (l *workspaceLabelService) hasSink(sink frameSink) bool {
	if sink == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sinks[sink] != nil
}

// detachSink cancels and removes a sink's label delivery state when its connection ends.
func (l *workspaceLabelService) detachSink(sink frameSink) {
	if sink == nil {
		return
	}
	l.mu.Lock()
	if state := l.sinks[sink]; state != nil {
		state.closed = true
		state.cancel()
		delete(l.sinks, sink)
	}
	l.mu.Unlock()
}

// close stops all label delivery writers and waits for them to exit. It is safe to call once
// during server shutdown.
func (l *workspaceLabelService) close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		l.wg.Wait()
		return
	}
	l.closed = true
	for sink, state := range l.sinks {
		state.closed = true
		state.cancel()
		delete(l.sinks, sink)
	}
	l.mu.Unlock()
	l.wg.Wait()
}

// runWorkspaceLabelWriter drains one sink's queue in order. It is the only writer of label frames
// to that sink, so a list response queued under ops cannot be overtaken by updates that follow it.
func (s *Server) runWorkspaceLabelWriter(state *workspaceLabelSink) {
	labels := &s.workspaceLabels
	defer labels.wg.Done()
	defer close(state.done)
	defer func() {
		labels.mu.Lock()
		overflow := state.overflow
		labels.mu.Unlock()
		if overflow {
			_ = state.sink.Close(websocket.StatusTryAgainLater, "Label subscription fell behind")
		}
	}()
	for {
		labels.mu.Lock()
		if state.closed || labels.closed || state.ctx.Err() != nil {
			state.closed = true
			state.cancel()
			if labels.sinks[state.sink] == state {
				delete(labels.sinks, state.sink)
			}
			queued := state.queue
			state.queue = nil
			labels.mu.Unlock()
			for _, item := range queued {
				closeWorkspaceLabelOutbound(item)
			}
			return
		}
		if len(state.queue) == 0 {
			labels.mu.Unlock()
			select {
			case <-state.wake:
			case <-state.ctx.Done():
			}
			continue
		}
		item := state.queue[0]
		state.queue[0] = workspaceLabelOutbound{}
		state.queue = state.queue[1:]
		labels.mu.Unlock()

		var err error
		switch item.msgType {
		case "workspace.label.list.response":
			err = s.sendSessionMsg(state.ctx, state.sink, "workspace.label.list.response", item.payload)
		case "workspace.label.assignment.set.response":
			err = s.sendSessionMsg(state.ctx, state.sink, "workspace.label.assignment.set.response", item.payload)
		case "workspace.label.update.response":
			err = s.sendSessionMsg(state.ctx, state.sink, "workspace.label.update.response", item.payload)
		case "workspace.label.delete.response":
			err = s.sendSessionMsg(state.ctx, state.sink, "workspace.label.delete.response", item.payload)
		case "workspace.label.delete.inspect.response":
			err = s.sendSessionMsg(state.ctx, state.sink, "workspace.label.delete.inspect.response", item.payload)
		case "workspace.label.update":
			err = s.sendSessionMsg(state.ctx, state.sink, "workspace.label.update", item.payload)
		case "rpc_error":
			err = s.sendSessionMsg(state.ctx, state.sink, "rpc_error", item.payload)
		default:
			err = fmt.Errorf("workspace label writer: unknown message type %q", item.msgType)
			log.Printf("%v", err)
		}
		closeWorkspaceLabelOutbound(item)
		if err != nil {
			labels.mu.Lock()
			state.closed = true
			state.cancel()
			if labels.sinks[state.sink] == state {
				delete(labels.sinks, state.sink)
			}
			queued := state.queue
			state.queue = nil
			labels.mu.Unlock()
			for _, queuedItem := range queued {
				closeWorkspaceLabelOutbound(queuedItem)
			}
			return
		}
	}
}

func (s *Server) flushWorkspaceLabelDeliveries(deliveries []workspaceLabelDelivery) {
	for _, delivery := range deliveries {
		if delivery.overflow {
			s.removeLabelSubscriber(delivery.sink)
		}
	}
}

// pushLabelUpdate appends exactly the revision committed with the label to the journal and queues
// its live frame for subscribed sessions only. The caller holds s.workspaceLabels.ops; the
// returned deliveries must be settled after unlocking ops.
func (s *Server) pushLabelUpdate(revision store.LabelRevision, previousName string, label store.LabelDefinition, kind string) []workspaceLabelDelivery {
	update := map[string]any{"kind": kind, "generation": revision.Generation, "seq": revision.Seq}
	change := workspaceLabelChange{kind: kind}
	if kind == "remove" {
		update["name"] = previousName
		change.name = previousName
	} else {
		update["label"] = label
		change.label = label
		if previousName != "" && previousName != label.Name {
			update["previousName"] = previousName
			change.previousName = previousName
		}
	}
	s.workspaceLabels.recordLocked(workspaceLabelJournalEntry{
		generation: revision.Generation,
		seq:        revision.Seq,
		change:     change,
	})

	active := s.activeLabelSubscribers()
	labels := &s.workspaceLabels
	labels.mu.Lock()
	deliveries := make([]workspaceLabelDelivery, 0, len(active))
	for _, sink := range active {
		state := labels.sinks[sink]
		if state == nil || state.closed {
			continue
		}
		_, overflowed := labels.enqueueLocked(state, workspaceLabelOutbound{
			payload: update,
			msgType: "workspace.label.update",
		})
		if overflowed {
			deliveries = append(deliveries, workspaceLabelDelivery{sink: sink, overflow: true})
		}
	}
	labels.mu.Unlock()
	return deliveries
}

// broadcastWorkspaceRecords emits a workspace upsert for each record a label change rewrote, as
// Node's registry publishes every workspace a label mutation committed.
func (s *Server) broadcastWorkspaceRecords(records []store.WorkspaceRecord) {
	for _, workspace := range records {
		if prj, ok := s.projectForWorkspace(workspace.ProjectID); ok {
			s.broadcastWorkspaceUpsert(workspace, prj)
		}
	}
}

// enqueueReplyLocked appends a correlated reply to sink's live label writer or reports it
// unqueued so the caller can write directly. Assumes l.mu is held.
func (l *workspaceLabelService) enqueueReplyLocked(sink frameSink, msgType string, payload map[string]any) workspaceLabelReply {
	reply := workspaceLabelReply{msgType: msgType, payload: payload}
	state := l.sinks[sink]
	if state == nil || state.closed || l.closed || state.ctx.Err() != nil {
		return reply
	}
	done := make(chan struct{})
	_, overflowed := l.enqueueLocked(state, workspaceLabelOutbound{
		payload:  payload,
		msgType:  msgType,
		response: true,
		done:     done,
	})
	reply.done = done
	reply.queued = true
	reply.overflowed = overflowed
	return reply
}

// queueLabelReply appends a correlated reply to sink's live writer in operation order. The caller
// holds l.ops.
func (l *workspaceLabelService) queueLabelReply(sink frameSink, msgType string, payload map[string]any) workspaceLabelReply {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.enqueueReplyLocked(sink, msgType, payload)
}

// deliverLabelReply writes directly when the sink has no live label writer, otherwise waits for
// that sink's single writer to drain the queued frame. The caller must have released l.ops.
func (s *Server) deliverLabelReply(ctx context.Context, sink frameSink, reply workspaceLabelReply) {
	if !reply.queued {
		_ = s.sendSessionMsg(ctx, sink, reply.msgType, reply.payload)
		return
	}
	if reply.overflowed {
		s.removeLabelSubscriber(sink)
	}
	select {
	case <-reply.done:
	case <-ctx.Done():
	}
}

func suppressedWorkspaceLabelReply() workspaceLabelReply {
	done := make(chan struct{})
	close(done)
	return workspaceLabelReply{done: done, queued: true}
}

// queueLabelMutationReply queues a mutation's reply after its live updates, unless those updates
// already overflowed the requesting sink. The caller holds l.ops.
func (s *Server) queueLabelMutationReply(sink frameSink, msgType string, payload map[string]any, deliveries []workspaceLabelDelivery) workspaceLabelReply {
	for _, delivery := range deliveries {
		if delivery.overflow && delivery.sink == sink {
			return suppressedWorkspaceLabelReply()
		}
	}
	return s.workspaceLabels.queueLabelReply(sink, msgType, payload)
}

// queueLabelError builds the rpc_error a refused label request returns, queued at the operation's
// position. The caller holds l.ops.
func (s *Server) queueLabelError(sink frameSink, requestID, requestType string, err error) workspaceLabelReply {
	code := "workspace_label_failed"
	var labelErr *store.LabelError
	if errors.As(err, &labelErr) {
		code = labelErr.Code
	}
	return s.workspaceLabels.queueLabelReply(sink, "rpc_error", map[string]any{
		"requestId":   requestID,
		"requestType": requestType,
		"code":        code,
		"error":       err.Error(),
	})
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

// pruneDownloadTokensLocked drops expired download tokens. Callers hold s.mu.
func (s *Server) pruneDownloadTokensLocked() {
	now := time.Now()
	for token, entry := range s.downloadTokens {
		if now.After(entry.expiresAt) {
			delete(s.downloadTokens, token)
		}
	}
}

// addLabelSubscriber records that a sink owns a live label stream. Only subscribed sessions
// receive `workspace.label.update` frames, and the connection cleanup drops the entry.
func (s *Server) addLabelSubscriber(sink frameSink) {
	if sink == nil {
		return
	}
	s.mu.Lock()
	if _, connected := s.connections[sink]; connected {
		if s.labelSubscribers == nil {
			s.labelSubscribers = make(map[frameSink]bool)
		}
		s.labelSubscribers[sink] = true
	}
	s.mu.Unlock()
}

// hasLabelSubscriber reports whether sink currently owns a live label stream.
func (s *Server) hasLabelSubscriber(sink frameSink) bool {
	if sink == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.labelSubscribers[sink]
}

// removeLabelSubscriber drops a sink when its connection ends.
func (s *Server) removeLabelSubscriber(sink frameSink) {
	s.mu.Lock()
	delete(s.labelSubscribers, sink)
	s.mu.Unlock()
}

// labelSubscriberCount reports how many clients hold a current label cursor.
func (s *Server) labelSubscriberCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.labelSubscribers)
}

// worktreeMatches decides whether a workspace record is the worktree the caller named.
//
// Three ways to name one, tried in order of specificity: an exact path, a path this workspace
// encloses, or a (repo root, branch) pair. The last one exists because the sidebar addresses a
// worktree by branch, and matching only on path left the request archiving nothing.
// worktreeArchiveTargets resolves which workspace records a byspace_worktree_archive_request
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

// teardownArchivedWorkspace stops the work a workspace was doing before it is archived.
//
// Ported from workspace-archive-service.ts and workspace-setup-runtime.ts's stop(). Archiving used to
// write ArchivedAt and nothing else, which left three things running against a directory that is
// about to be removed or is no longer shown anywhere:
//
//   - the setup run, still writing node_modules into a worktree that may be deleted;
//   - the terminals, whose shells keep the pty and its processes alive;
//   - the agents, which keep spending tokens on a conversation the user just archived.
//
// Order matters: agents first (they can spawn terminals and setup), then terminals, then the setup
// run's own commands.
func (s *Server) prepareArchivedWorkspaceNative(ctx context.Context, workspaceID string) error {
	batch := s.newNativeArchiveBatch()
	if err := s.archiveWorkspaceAgentsNative(ctx, workspaceID, batch); err != nil {
		return errors.Join(err, batch.restoreAll(ctx))
	}
	return nil
}

func (s *Server) teardownArchivedWorkspace(ctx context.Context, workspaceID, archivedAt string) error {
	batch := s.newNativeArchiveBatch()
	if err := s.archiveWorkspaceAgentsNative(ctx, workspaceID, batch); err != nil {
		return errors.Join(err, batch.restoreAll(ctx))
	}
	localErr := s.teardownArchivedWorkspaceLocal(workspaceID, archivedAt)
	if localErr != nil {
		return errors.Join(localErr, batch.restoreActive(ctx))
	}
	return nil
}

func (s *Server) teardownArchivedWorkspaceLocal(workspaceID, archivedAt string) error {
	var shutdownErr error
	agents, err := s.store.ListByWorkspace(workspaceID)
	if err != nil {
		err = wrapAgentArchivePersistenceError(err)
	}
	if err == nil {
		for _, agent := range agents {
			if agent.ArchivedAt != nil {
				continue
			}
			// The lifecycle gate waits for an idle collection that is already closing this runtime
			// and keeps a new one away: a sweep that interleaved would close the session twice and
			// write its own record over the archived one.
			release := s.beginLifecycleMutation(agent.ID)
			archived, persisted, persistErr := s.store.UpdateAgent(agent.ID, func(rec *store.AgentRecord) bool {
				if rec.ArchivedAt != nil {
					return false
				}
				*rec = store.BuildArchivedAgentRecord(*rec, archivedAt)
				return true
			})
			if persistErr != nil {
				release()
				shutdownErr = errors.Join(shutdownErr, wrapAgentArchivePersistenceError(persistErr))
				continue
			}
			if !persisted || archived == nil {
				release()
				continue
			}
			s.mu.Lock()
			mp := s.agents[agent.ID]
			delete(s.agents, agent.ID)
			s.mu.Unlock()
			if mp != nil && mp.session != nil {
				if turnID, _ := mp.session.ActiveTurn(); turnID != "" {
					s.broadcastTurnCanceled(mp.recordSnapshot(), turnID, "workspace archived")
				}
				shutdownErr = errors.Join(shutdownErr, mp.closeForWorkspaceArchive())
			}
			s.revokeAgentMCPTokenQuietly(agent.ID)
			release()
			s.noteAgentArchived(archived.ID)
			s.broadcastAgentUpdate(*archived)
			shutdownErr = errors.Join(shutdownErr, s.archiveChildren(agent.ID, archivedAt, workspaceID))
		}
	}

	return errors.Join(err, shutdownErr, s.stopWorkspaceTerminals(workspaceID), s.stopWorkspaceSetup(workspaceID))
}

// Unlike Close from inside a provider callback, workspace archive must wait
// for in-flight event delivery before considering the process tree released.
func (mp *managedPi) closeForWorkspaceArchive() error {
	if session, ok := mp.session.(interface{ CloseAndWait() error }); ok {
		mp.closing.Store(true)
		return waitForWorkspaceShutdown(func() error {
			mp.stopAndDrainUsage()
			mp.turns.endRuntime(turnUnknown, "")
			return session.CloseAndWait()
		})
	}
	return waitForWorkspaceShutdown(mp.closeSession)
}

// A blocked subscriber or PTY reader must not stall archive indefinitely.
// On timeout the directory is retained, even if shutdown finishes later.
func waitForWorkspaceShutdown(closeRuntime func() error) error {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if failure := recover(); failure != nil {
				done <- fmt.Errorf("workspace process shutdown failed: %v", failure)
			}
		}()
		done <- closeRuntime()
	}()
	timer := time.NewTimer(20 * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return errors.New("timed out waiting for workspace process shutdown")
	}
}

// stopWorkspaceTerminals closes every terminal attached to a workspace.
func (s *Server) stopWorkspaceTerminals(workspaceID string) error {
	s.mu.Lock()
	terminals := make([]*terminal.Session, 0, 2)
	var termCwd string
	for slot, session := range s.terminals {
		if session.WorkspaceID != workspaceID {
			continue
		}
		if termCwd == "" {
			termCwd = session.Cwd
		}
		terminals = append(terminals, session)
		delete(s.terminals, slot)
		delete(s.terminalSlotsByID, session.ID)
	}
	s.mu.Unlock()

	var shutdownErr error
	for _, session := range terminals {
		shutdownErr = errors.Join(shutdownErr, waitForWorkspaceShutdown(session.Close))
	}
	if len(terminals) > 0 {
		s.broadcastTerminalsChanged(termCwd, workspaceID)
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
		BranchName:   strings.TrimSpace(branchName),
		RefName:      strings.TrimSpace(refName),
		Action:       strings.TrimSpace(action),
	}
	// A branch-off with no explicit ref starts from the base the client resolved; without this the
	// resolver would ask git for the default branch and ignore a base the user had already pinned.
	if input.RefName == "" && input.Action == "branch-off" {
		input.RefName = strings.TrimSpace(baseBranch)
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

// handleWorkspaceCreateFromWorktree creates a workspace whose source is a worktree.
//
// The worktree source names a project and a branch, not a directory — the directory is what this call produces. It reuses
// the worktree creation path so a workspace created from the command center gets a real git worktree, the same
// untrusted-source guard for a change request checkout, and the same setup scheduling, instead of a second
// implementation that would drift.
//
// The worktree handler answers on `create_byspace_worktree_response`; the caller here asked for a workspace, so the
// result is translated into that response rather than making the client listen on two channels for one operation.
func (s *Server) handleWorkspaceCreateFromWorktree(
	ctx context.Context,
	sink frameSink,
	requestID string,
	projectRoot string,
	projectID string,
	intentInput workspace.WorktreeIntentInput,
	firstAgentContext any,
	title *string,
	initialMetadata map[string]any,
	background bool,
) {
	wsRec, prj, err := s.createWorktreeWorkspaceWithProject(ctx, projectRoot, projectID, intentInput, firstAgentContext, true)
	if err == nil && (title != nil || initialMetadata != nil || background) {
		if title != nil {
			wsRec.Title = title
		}
		if initialMetadata != nil {
			wsRec.Metadata = initialMetadata
		}
		if background {
			wsRec.Background = true
		}
		if upsertErr := s.store.UpsertWorkspace(wsRec); upsertErr != nil {
			err = upsertErr
		} else {
			s.broadcastWorkspaceUpsertStatus(wsRec, prj, createdWorkspaceStatusOverride(firstAgentContext))
		}
	}
	if err != nil {
		resp := map[string]any{
			"requestId":       requestID,
			"workspace":       nil,
			"setupTerminalId": nil,
			"error":           err.Error(),
		}
		var conflict *store.WorkspaceConflictError
		if errors.As(err, &conflict) {
			resp["errorCode"] = conflict.Code
			if conflict.ExistingWorkspaceID != "" {
				resp["existingWorkspaceId"] = conflict.ExistingWorkspaceID
			}
		}
		_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", resp)
		return
	}
	var setupTerminalID any
	payload := map[string]any{
		"requestId":       requestID,
		"workspace":       s.workspaceDescriptor(wsRec, prj),
		"setupTerminalId": setupTerminalID,
		"error":           nil,
	}
	// Optional-not-nullable: the client reads this to explain why the setup tab is blocked, and a
	// null would make it reject the whole response.
	if wsRec.UntrustedSource != nil {
		payload["setupSkippedReason"] = workspace.AutomationBlockedError{Source: *wsRec.UntrustedSource}.Error()
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.create.response", payload)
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
	firstAgentContext any,
) (store.WorkspaceRecord, store.ProjectRecord, error) {
	return s.createWorktreeWorkspaceWithProject(ctx, projectRoot, "", intentInput, firstAgentContext, true)
}

func (s *Server) createWorktreeWorkspaceWithSetup(
	ctx context.Context,
	projectRoot string,
	intentInput workspace.WorktreeIntentInput,
	firstAgentContext any,
	startSetup bool,
) (store.WorkspaceRecord, store.ProjectRecord, error) {
	return s.createWorktreeWorkspaceWithProject(ctx, projectRoot, "", intentInput, firstAgentContext, startSetup)
}

func (s *Server) createWorktreeWorkspaceWithProject(
	ctx context.Context,
	projectRoot string,
	projectID string,
	intentInput workspace.WorktreeIntentInput,
	firstAgentContext any,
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
	wtPath, branch, err := workspace.CreateWorktreeFromIntent(ctx, projectRoot, wtBase, intent, slug)
	if err != nil {
		return store.WorkspaceRecord{}, store.ProjectRecord{}, err
	}
	if conflict, cErr := s.store.FindActiveWorkspaceConflict(wtPath, prj.ProjectID, prj.Kind, branch, prj.RootPath, ""); cErr != nil {
		_ = workspace.RemoveWorktreeFromDisk(ctx, wtPath)
		return store.WorkspaceRecord{}, store.ProjectRecord{}, cErr
	} else if conflict != nil {
		_ = workspace.RemoveWorktreeFromDisk(ctx, wtPath)
		return store.WorkspaceRecord{}, store.ProjectRecord{}, conflict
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
	// A worktree checked out from someone else's change request carries that author's
	// byspace.json. Remember where it came from so setup and scripts stay blocked until the user
	// explicitly allows them; both create paths have to record it, or the gate never arms.
	if (intent.Kind == workspace.IntentCheckoutChangeRequest || intent.ChangeRequestNumber > 0) && intent.HeadRepository != "" {
		wsRec.UntrustedSource = &store.UntrustedSource{
			Kind:           "change_request",
			Forge:          intent.Forge,
			Number:         intent.ChangeRequestNumber,
			HeadRepository: intent.HeadRepository,
		}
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
	if err := s.store.UpsertWorkspace(wsRec); err != nil {
		if statusOverride == bucketRunning {
			s.clearPendingInitialAgent(wsRec.WorkspaceID)
		}
		cleanupErr := workspace.RemoveWorktreeFromDisk(ctx, wtPath)
		if cleanupErr != nil {
			cleanupErr = fmt.Errorf("remove unregistered worktree %s: %w", wtPath, cleanupErr)
		}
		return store.WorkspaceRecord{}, prj, errors.Join(fmt.Errorf("register worktree workspace: %w", err), cleanupErr)
	}
	unlock()
	locked = false
	// Record what the worktree was cut from before reading checkout status so gitRuntime includes
	// baseRef/defaultBranch/upstreamRef immediately on the initial workspace broadcast.
	s.writeCreatedWorktreeMetadata(wtPath, intent, branch)
	s.broadcastCheckoutStatusUpdate(ctx, wsRec.Cwd)
	s.broadcastWorkspaceUpsertStatus(wsRec, prj, statusOverride)
	if wsRec.BranchAutoNameEligible {
		if seed := firstAgentContextSeedAny(firstAgentContext); seed != "" {
			s.scheduleWorktreeBranchAutoName(wsRec, seed)
		}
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
func (s *Server) writeCreatedWorktreeMetadata(worktreePath string, intent workspace.WorktreeIntent, branch string) {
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
		return
	}
	meta := workspace.WorktreeMetadata{
		Version:     2,
		BaseRefName: baseRefName,
		BaseRef:     intent.BaseRef,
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
	_ = workspace.WriteWorktreeMetadata(worktreePath, meta)
}
