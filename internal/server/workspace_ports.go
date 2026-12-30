package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func workspaceMetadataPatch(raw any) (map[string]any, error) {
	if raw == nil {
		return map[string]any{}, nil
	}
	patch, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Invalid metadata value: metadata must be an object")
	}
	encoded, err := json.Marshal(patch)
	if err != nil {
		return nil, fmt.Errorf("Invalid metadata value: %v", err)
	}
	var normalized map[string]any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		return nil, fmt.Errorf("Invalid metadata value: %v", err)
	}
	if normalized == nil {
		normalized = map[string]any{}
	}
	return normalized, nil
}

func applyWorkspaceMetadataPatch(existing, patch map[string]any) map[string]any {
	out := make(map[string]any, len(existing)+len(patch))
	for key, value := range existing {
		out[key] = value
	}
	for key, value := range patch {
		if value == nil {
			delete(out, key)
			continue
		}
		out[key] = value
	}
	return out
}

func cloneWorkspaceMetadata(metadata map[string]any) map[string]any {
	out := make(map[string]any, len(metadata))
	for key, value := range metadata {
		out[key] = value
	}
	return out
}

type workspaceCatalogData struct {
	Projects    []store.ProjectRecord
	Workspaces  []store.WorkspaceRecord
	ProjectByID map[string]store.ProjectRecord
}

func (q *queryPort) workspaceCatalog() (workspaceCatalogData, error) {
	projects, projectsErr := q.s.store.ListProjects()
	workspaces, workspacesErr := q.s.store.ListWorkspaces()
	byID := make(map[string]store.ProjectRecord, len(projects))
	for _, prj := range projects {
		byID[prj.ProjectID] = prj
	}
	return workspaceCatalogData{
		Projects: projects, Workspaces: workspaces, ProjectByID: byID,
	}, errors.Join(projectsErr, workspacesErr)
}

func (q *queryPort) workspaceRecord(workspaceID string) (store.WorkspaceRecord, bool, error) {
	workspaces, err := q.s.store.ListWorkspaces()
	if err != nil {
		return store.WorkspaceRecord{}, false, err
	}
	for _, ws := range workspaces {
		if ws.WorkspaceID == workspaceID {
			return ws, true, nil
		}
	}
	return store.WorkspaceRecord{}, false, nil
}

func (q *queryPort) workspaceProject(ws store.WorkspaceRecord) (store.ProjectRecord, bool, error) {
	if strings.TrimSpace(ws.ProjectID) == "" {
		return store.ProjectRecord{}, false, nil
	}
	projects, err := q.s.store.ListProjects()
	if err != nil {
		return store.ProjectRecord{}, false, err
	}
	for _, prj := range projects {
		if prj.ProjectID == ws.ProjectID {
			return prj, true, nil
		}
	}
	return store.ProjectRecord{}, false, nil
}

func (q *queryPort) workspaceLastUserMessages() (map[string]string, error) {
	agents, err := q.s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	latest := make(map[string]string)
	for _, rec := range agents {
		if rec.WorkspaceID == "" || rec.ArchivedAt != nil || rec.LastUserMessageAt == nil {
			continue
		}
		value := strings.TrimSpace(*rec.LastUserMessageAt)
		if value == "" {
			continue
		}
		existing := latest[rec.WorkspaceID]
		if next := laterRFC3339(existing, value); next != "" {
			latest[rec.WorkspaceID] = next
		}
	}
	return latest, nil
}

type workspaceInspectQueryResult struct {
	Workspace         store.WorkspaceRecord
	Project           store.ProjectRecord
	HasProject        bool
	LastUserMessageAt any
	Found             bool
	Archived          bool
}

func (q *queryPort) workspaceInspect(workspaceID string) (workspaceInspectQueryResult, error) {
	workspaces, err := q.s.store.ListWorkspaces()
	if err != nil {
		return workspaceInspectQueryResult{}, err
	}
	var ws store.WorkspaceRecord
	found := false
	for _, candidate := range workspaces {
		if candidate.WorkspaceID == workspaceID {
			ws = candidate
			found = true
			break
		}
	}
	if !found {
		return workspaceInspectQueryResult{}, nil
	}
	if ws.ArchivedAt != nil {
		return workspaceInspectQueryResult{Workspace: ws, Found: true, Archived: true}, nil
	}
	q.s.refreshWorkspaceStatusBuckets()
	prj, hasPrj, err := q.workspaceProject(ws)
	if err != nil {
		return workspaceInspectQueryResult{Workspace: ws, Found: true}, err
	}
	latestMessages, err := q.workspaceLastUserMessages()
	if err != nil {
		return workspaceInspectQueryResult{Workspace: ws, Project: prj, HasProject: hasPrj, Found: true}, err
	}
	var lastUserMessageAt any
	if latest := latestMessages[workspaceID]; latest != "" {
		lastUserMessageAt = latest
	}
	return workspaceInspectQueryResult{
		Workspace:         ws,
		Project:           prj,
		HasProject:        hasPrj,
		LastUserMessageAt: lastUserMessageAt,
		Found:             true,
	}, nil
}

type workspaceCreateInput struct {
	Isolation   string
	Path        string
	ProjectID   string
	Worktree    workspace.WorktreeIntentInput
	FirstAgent  *workspaceFirstAgent
	Title       *string
	MetadataRaw any
	MetadataSet bool
	Background  bool
}

type workspaceCreateResult struct {
	Workspace  store.WorkspaceRecord
	Project    store.ProjectRecord
	HasProject bool
}

func (c *commandPort) createWorkspace(ctx context.Context, input workspaceCreateInput) (workspaceCreateResult, error) {
	s := c.s
	var title *string
	if input.Title != nil {
		trimmed := strings.TrimSpace(*input.Title)
		if trimmed == "" {
			return workspaceCreateResult{}, errors.New("title cannot be empty")
		}
		title = &trimmed
	}
	var initialMetadata map[string]any
	if input.MetadataSet {
		patch, err := workspaceMetadataPatch(input.MetadataRaw)
		if err != nil {
			return workspaceCreateResult{}, err
		}
		initialMetadata = applyWorkspaceMetadataPatch(nil, patch)
	}
	isolation := strings.TrimSpace(input.Isolation)
	if isolation == "" {
		isolation = "local"
	}
	switch isolation {
	case "local":
		cwd := input.Path
		if strings.TrimSpace(cwd) == "" {
			return workspaceCreateResult{}, errors.New("workspace.create needs a directory")
		}
		if _, err := workspace.ReadAutomationSource(expandUserPath(cwd)); err != nil {
			return workspaceCreateResult{}, err
		}
		prj, ws, err := s.createWorkspaceForDirectory(cwd, input.ProjectID)
		if err != nil {
			return workspaceCreateResult{}, err
		}
		if err := s.adoptWorktreePlacement(ctx, &ws); err != nil {
			return workspaceCreateResult{}, err
		}
		changed := false
		source, err := checkoutBlock(ws)
		if err != nil {
			return workspaceCreateResult{}, err
		}
		if !sameSource(source, ws.UntrustedSource) {
			ws.UntrustedSource = source
			changed = true
		}
		if title != nil {
			ws.Title = title
			changed = true
		}
		if initialMetadata != nil {
			ws.Metadata = initialMetadata
			changed = true
		}
		if input.Background {
			ws.Background = true
			changed = true
		}
		if changed {
			if err := s.store.UpsertWorkspace(ws); err != nil {
				return workspaceCreateResult{}, err
			}
		}
		s.announceProject(prj)
		s.broadcastWorkspaceUpsertStatus(ws, prj, createdWorkspaceStatusOverride(input.FirstAgent))
		s.broadcastCheckoutStatusUpdate(ctx, ws.Cwd)
		return workspaceCreateResult{Workspace: ws, Project: prj, HasProject: true}, nil

	case "worktree":
		sourceRoot := strings.TrimSpace(input.Path)
		projectID := strings.TrimSpace(input.ProjectID)
		if sourceRoot != "" {
			sourceRoot = expandUserPath(sourceRoot)
			if info, err := os.Stat(sourceRoot); err != nil || !info.IsDir() {
				return workspaceCreateResult{}, fmt.Errorf("Directory not found: %s", sourceRoot)
			}
		} else if projectID != "" {
			sourceRoot = strings.TrimSpace(s.projectRootByID(projectID))
			if sourceRoot == "" {
				return workspaceCreateResult{}, fmt.Errorf("Project not found: %s", projectID)
			}
		} else {
			return workspaceCreateResult{}, errors.New("cwd or projectId is required for a worktree-backed workspace")
		}
		ws, prj, err := s.createWorktreeWorkspaceWithProject(ctx, sourceRoot, projectID, input.Worktree, input.FirstAgent, true)
		if err != nil {
			return workspaceCreateResult{}, err
		}
		if title != nil || initialMetadata != nil || input.Background {
			if title != nil {
				ws.Title = title
			}
			if initialMetadata != nil {
				ws.Metadata = initialMetadata
			}
			if input.Background {
				ws.Background = true
			}
			if err := s.store.UpsertWorkspace(ws); err != nil {
				return workspaceCreateResult{}, err
			}
			s.broadcastWorkspaceUpsertStatus(ws, prj, createdWorkspaceStatusOverride(input.FirstAgent))
		}
		return workspaceCreateResult{Workspace: ws, Project: prj, HasProject: true}, nil

	case "managed":
		if strings.TrimSpace(input.Path) != "" {
			return workspaceCreateResult{}, errors.New("path cannot be set when isolation is managed")
		}
		if strings.TrimSpace(input.ProjectID) != "" {
			return workspaceCreateResult{}, errors.New("projectId cannot be set when isolation is managed")
		}
		workspaceID := store.NewWorkspaceID()
		root, err := os.OpenRoot(s.homeDir)
		if err != nil {
			return workspaceCreateResult{}, err
		}
		defer root.Close()
		if err := root.Mkdir("workspaces", 0o700); err != nil && !os.IsExist(err) {
			return workspaceCreateResult{}, err
		}
		parent, err := root.Lstat("workspaces")
		if err != nil {
			return workspaceCreateResult{}, err
		}
		if !parent.IsDir() || parent.Mode()&os.ModeSymlink != 0 {
			return workspaceCreateResult{}, errors.New("managed workspace root must be a real directory")
		}
		allocations, err := root.OpenRoot("workspaces")
		if err != nil {
			return workspaceCreateResult{}, err
		}
		defer allocations.Close()
		opened, err := allocations.Stat(".")
		if err != nil {
			return workspaceCreateResult{}, err
		}
		if !os.SameFile(parent, opened) {
			return workspaceCreateResult{}, errors.New("managed workspace root changed during creation")
		}
		// Claim only a fresh leaf. An existing directory, even an empty one, belongs to someone else.
		if err := allocations.Mkdir(workspaceID, 0o700); err != nil {
			return workspaceCreateResult{}, err
		}
		allocated, err := allocations.Lstat(workspaceID)
		if err != nil {
			return workspaceCreateResult{}, err
		}
		if !allocated.IsDir() {
			return workspaceCreateResult{}, errors.New("managed workspace allocation was replaced")
		}
		cwd := filepath.Join(s.homeDir, "workspaces", workspaceID)
		now := time.Now().UTC().Format(time.RFC3339Nano)
		metadata := initialMetadata
		if metadata == nil {
			metadata = map[string]any{}
		}
		ws := store.WorkspaceRecord{
			WorkspaceID:             workspaceID,
			ProjectID:               "",
			Cwd:                     cwd,
			Kind:                    "directory",
			DisplayName:             "New workspace",
			Title:                   title,
			Metadata:                metadata,
			Background:              input.Background,
			IsBySpaceOwnedDirectory: true,
			CreatedAt:               now,
			UpdatedAt:               now,
		}
		if err := s.store.UpsertWorkspace(ws); err != nil {
			// A writer may already have put files here. Roll back only the empty allocation.
			currentParent, statErr := os.Lstat(filepath.Dir(cwd))
			if statErr != nil || !os.SameFile(opened, currentParent) {
				return workspaceCreateResult{}, errors.Join(err, statErr)
			}
			current, statErr := os.Lstat(cwd)
			if statErr != nil || !current.IsDir() || !os.SameFile(allocated, current) {
				return workspaceCreateResult{}, errors.Join(err, statErr)
			}
			// Rmdir cannot unlink a replacement file or remove a non-empty directory.
			if cleanupErr := syscall.Rmdir(cwd); cleanupErr != nil {
				return workspaceCreateResult{}, errors.Join(err, cleanupErr)
			}
			return workspaceCreateResult{}, err
		}
		s.broadcastWorkspaceUpsertStatus(ws, store.ProjectRecord{}, createdWorkspaceStatusOverride(input.FirstAgent))
		return workspaceCreateResult{Workspace: ws, Project: store.ProjectRecord{}, HasProject: false}, nil
	default:
		return workspaceCreateResult{}, fmt.Errorf("Unknown workspace isolation %q", isolation)
	}
}

type workspaceArchiveRequest struct {
	Scope                  *sessionAccessScope
	Review                 string
	WorkspaceID            string
	Force                  bool
	ArchiveID              string
	DeleteManagedDirectory bool
}

func (c *commandPort) reserveWorkspaceArchive(ctx context.Context, request workspaceArchiveRequest) func() workspaceOperationResult {
	s := c.s
	op := s.newWorkspaceOperation(archiveOperation, []string{request.WorkspaceID}, request.Force)
	op.archiveID = request.ArchiveID
	op.review = request.Review
	op.scope = request.Scope
	if request.DeleteManagedDirectory {
		if ws, ok := s.workspaceRecord(request.WorkspaceID); ok && ws.IsBySpaceOwnedDirectory {
			op.directoryToRemove = ws.Cwd
		}
	}
	return s.queueWorkspaceOperation(ctx, op, "")
}

func (c *commandPort) archiveWorkspace(ctx context.Context, request workspaceArchiveRequest) workspaceOperationResult {
	return c.reserveWorkspaceArchive(ctx, request)()
}

func (c *commandPort) broadcastWorkspaceUpdate(ws store.WorkspaceRecord) {
	s := c.s
	prj, hasPrj, err := s.queries().workspaceProject(ws)
	if err != nil {
		slog.Warn("could not read projects for workspace broadcast", "workspaceId", ws.WorkspaceID, "error", err)
	}
	if err != nil || !hasPrj {
		prj = store.ProjectRecord{}
	}
	s.broadcastWorkspaceUpsert(ws, prj)
}

func (c *commandPort) renameWorkspace(workspaceID, title string) (store.WorkspaceRecord, error) {
	s := c.s
	ws, found := s.workspaceRecord(workspaceID)
	if !found {
		return store.WorkspaceRecord{}, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	if ws.ArchivedAt != nil {
		return store.WorkspaceRecord{}, fmt.Errorf("Workspace %s is archived", workspaceID)
	}
	updated, err := s.store.UpdateWorkspace(workspaceID, func(rec *store.WorkspaceRecord) error {
		if rec.ArchivedAt != nil {
			return fmt.Errorf("Workspace %s is archived", workspaceID)
		}
		rec.Title = &title
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return nil
	})
	if err != nil {
		return store.WorkspaceRecord{}, err
	}
	if updated == nil {
		return store.WorkspaceRecord{}, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	c.broadcastWorkspaceUpdate(*updated)
	return *updated, nil
}

type workspaceUpdateInput struct {
	accessCurrent func() bool
	WorkspaceID   string
	HasTitle      bool
	Title         *string
	HasMetadata   bool
	Metadata      map[string]any
}

func (c *commandPort) updateWorkspace(input workspaceUpdateInput) (store.WorkspaceRecord, error) {
	s := c.s
	ws, found := s.workspaceRecord(input.WorkspaceID)
	if !found {
		return store.WorkspaceRecord{}, fmt.Errorf("Workspace %s not found", input.WorkspaceID)
	}
	if ws.ArchivedAt != nil {
		return store.WorkspaceRecord{}, fmt.Errorf("Workspace %s is archived", input.WorkspaceID)
	}
	updated, err := s.store.UpdateWorkspace(input.WorkspaceID, func(rec *store.WorkspaceRecord) error {
		if rec.ArchivedAt != nil {
			return fmt.Errorf("Workspace %s is archived", input.WorkspaceID)
		}
		// Recheck the captured lifetime under the store lock. Resolving
		// workspace scope here would recursively acquire that lock.
		if input.accessCurrent != nil && !input.accessCurrent() {
			return errors.New("permission denied")
		}
		if input.HasTitle {
			if input.Title == nil {
				rec.Title = nil
			} else {
				rec.Title = input.Title
			}
		}
		if input.HasMetadata {
			rec.Metadata = applyWorkspaceMetadataPatch(rec.Metadata, input.Metadata)
		}
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return nil
	})
	if err != nil {
		return store.WorkspaceRecord{}, err
	}
	if updated == nil {
		return store.WorkspaceRecord{}, fmt.Errorf("Workspace %s not found", input.WorkspaceID)
	}
	if input.accessCurrent != nil && !input.accessCurrent() {
		return store.WorkspaceRecord{}, errors.New("permission denied")
	}
	c.broadcastWorkspaceUpdate(*updated)
	return *updated, nil
}
