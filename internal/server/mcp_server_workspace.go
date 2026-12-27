package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/pathutil"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func mcpStringField(input map[string]any, key string) string {
	value, _ := input[key].(string)
	return value
}

func mcpBoolField(input map[string]any, key string) bool {
	value, _ := input[key].(bool)
	return value
}

func mcpIntField(input map[string]any, key string) (int, bool) {
	value, ok := input[key]
	if !ok || value == nil {
		return 0, false
	}
	switch typed := value.(type) {
	case float64:
		return int(typed), true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case json.Number:
		n, err := typed.Int64()
		return int(n), err == nil
	}
	return 0, false
}

func mcpInputHas(input map[string]any, key string) bool {
	_, ok := input[key]
	return ok
}

func (r *mcpServerRuntime) mcpListHosts(ctx context.Context, permissions []string) (map[string]any, error) {
	directory, err := r.s.queries().hostsDirectory()
	if err != nil {
		return nil, err
	}
	if directory == nil {
		return nil, errors.New("Connected hosts response is missing its directory")
	}
	return directory, nil
}

func (r *mcpServerRuntime) mcpCheckWorkspaceServerID(input map[string]any) error {
	return r.mcpCheckHostServerID(input)
}

func mcpProjectDisplayName(prj store.ProjectRecord) string {
	if prj.CustomName != nil {
		if trimmed := strings.TrimSpace(*prj.CustomName); trimmed != "" {
			return trimmed
		}
	}
	if trimmed := strings.TrimSpace(prj.DisplayName); trimmed != "" {
		return trimmed
	}
	return prj.ProjectID
}

func mcpWorkspaceKind(ws store.WorkspaceRecord) string {
	if ws.IsBySpaceOwnedDirectory {
		return "directory"
	}
	if isWorktreeCheckoutMissing(ws) {
		return "worktree"
	}
	if isHomeWorkspaceRecord(ws) {
		return "directory"
	}
	switch ws.Kind {
	case "directory", "local_checkout", "worktree":
		return ws.Kind
	default:
		return "local_checkout"
	}
}

func mcpWorkspaceIsolation(ws store.WorkspaceRecord, kind string) string {
	if ws.IsBySpaceOwnedDirectory {
		return "managed"
	}
	if kind == "worktree" {
		return "worktree"
	}
	return "local"
}

func (s *Server) mcpWorkspaceName(ws store.WorkspaceRecord, prj store.ProjectRecord, hasPrj bool, kind string) string {
	if ws.Title != nil {
		if title := strings.TrimSpace(*ws.Title); title != "" {
			return title
		}
	}
	projectDisplayName := ""
	projectKind := "non_git"
	if hasPrj {
		projectDisplayName = mcpProjectDisplayName(prj)
		projectKind = prj.Kind
		if projectKind != "git" && projectKind != "non_git" && projectKind != "directory" {
			projectKind = "git"
		}
	}
	return deriveWorkspaceDescriptorNameWithMissing(ws, projectDisplayName, projectKind, kind, isWorktreeCheckoutMissing(ws))
}

func mcpWorkspaceLabels(ws store.WorkspaceRecord) []any {
	out := make([]any, 0, len(ws.Labels))
	for _, label := range ws.Labels {
		out = append(out, label)
	}
	return out
}

func (s *Server) mcpWorkspaceSummary(ws store.WorkspaceRecord, prj store.ProjectRecord, hasPrj bool) map[string]any {
	kind := mcpWorkspaceKind(ws)
	isolation := mcpWorkspaceIsolation(ws, kind)
	projectID := any(nil)
	if hasPrj && strings.TrimSpace(prj.ProjectID) != "" {
		projectID = prj.ProjectID
	} else if trimmed := strings.TrimSpace(ws.ProjectID); trimmed != "" {
		projectID = trimmed
	}
	title := any(nil)
	if ws.Title != nil {
		title = strings.TrimSpace(*ws.Title)
	}
	out := map[string]any{
		"workspaceId": ws.WorkspaceID,
		"projectId":   projectID,
		"cwd":         ws.Cwd,
		"isolation":   isolation,
		"kind":        kind,
		"title":       title,
		"background":  ws.Background,
		"metadata":    cloneWorkspaceMetadata(ws.Metadata),
	}
	if ws.ParentWorkspaceID != "" {
		out["parentWorkspaceId"] = ws.ParentWorkspaceID
	}
	return out
}

func (s *Server) mcpWorkspaceDiscoveryItem(ws store.WorkspaceRecord, prj store.ProjectRecord, hasPrj bool) map[string]any {
	kind := mcpWorkspaceKind(ws)
	isolation := mcpWorkspaceIsolation(ws, kind)
	projectID := any(nil)
	projectName := any(nil)
	if hasPrj {
		projectID = prj.ProjectID
		projectName = mcpProjectDisplayName(prj)
	} else if trimmed := strings.TrimSpace(ws.ProjectID); trimmed != "" {
		projectID = trimmed
	}
	name := s.mcpWorkspaceName(ws, prj, hasPrj, kind)
	updatedAt := ws.UpdatedAt
	if strings.TrimSpace(updatedAt) == "" {
		updatedAt = ws.CreatedAt
	}
	row := map[string]any{
		"workspaceId": ws.WorkspaceID,
		"projectId":   projectID,
		"project":     projectName,
		"name":        name,
		"cwd":         ws.Cwd,
		"isolation":   isolation,
		"updatedAt":   updatedAt,
	}
	if ws.Branch != nil {
		if branch := strings.TrimSpace(*ws.Branch); branch != "" && !strings.EqualFold(branch, "HEAD") {
			row["branch"] = branch
		}
	}
	if ws.Background {
		row["background"] = true
	}
	if len(ws.Metadata) > 0 {
		row["hasMetadata"] = true
	}
	return row
}

func (s *Server) mcpWorkspaceInspect(ws store.WorkspaceRecord, prj store.ProjectRecord, hasPrj bool, lastUserMessageAt any) map[string]any {
	kind := mcpWorkspaceKind(ws)
	isolation := mcpWorkspaceIsolation(ws, kind)
	projectID := any(nil)
	projectName := any(nil)
	if hasPrj {
		projectID = prj.ProjectID
		projectName = mcpProjectDisplayName(prj)
	} else if trimmed := strings.TrimSpace(ws.ProjectID); trimmed != "" {
		projectID = trimmed
	}
	name := s.mcpWorkspaceName(ws, prj, hasPrj, kind)
	title := any(nil)
	if ws.Title != nil {
		title = strings.TrimSpace(*ws.Title)
	}
	var branch any
	if ws.Branch != nil && strings.TrimSpace(*ws.Branch) != "" {
		branch = *ws.Branch
	}
	var baseBranch any
	if ws.BaseBranch != nil && strings.TrimSpace(*ws.BaseBranch) != "" {
		baseBranch = *ws.BaseBranch
	}
	status, _, activityAt := s.workspaceStatusMetadata(ws.WorkspaceID, ws.UpdatedAt)
	var createdAt any
	if strings.TrimSpace(ws.CreatedAt) != "" {
		createdAt = ws.CreatedAt
	}
	var updatedAt any
	if strings.TrimSpace(ws.UpdatedAt) != "" {
		updatedAt = ws.UpdatedAt
	}
	out := map[string]any{
		"workspaceId":       ws.WorkspaceID,
		"projectId":         projectID,
		"project":           projectName,
		"name":              name,
		"title":             title,
		"cwd":               ws.Cwd,
		"isolation":         isolation,
		"kind":              kind,
		"branch":            branch,
		"baseBranch":        baseBranch,
		"background":        ws.Background,
		"labels":            mcpWorkspaceLabels(ws),
		"metadata":          cloneWorkspaceMetadata(ws.Metadata),
		"status":            status,
		"activityAt":        activityAt,
		"createdAt":         createdAt,
		"updatedAt":         updatedAt,
		"lastUserMessageAt": lastUserMessageAt,
	}
	if ws.ParentWorkspaceID != "" {
		out["parentWorkspaceId"] = ws.ParentWorkspaceID
	}
	return out
}

func mcpWorkspaceMatchRank(ws store.WorkspaceRecord, prj store.ProjectRecord, hasPrj bool, row map[string]any, query string) (int, bool) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return 0, true
	}
	fields := []string{
		mcpStringField(row, "name"), ws.WorkspaceID, ws.Cwd, ws.DisplayName,
	}
	if ws.Title != nil {
		fields = append(fields, *ws.Title)
	}
	if ws.Branch != nil {
		fields = append(fields, *ws.Branch)
	}
	if hasPrj {
		fields = append(fields, prj.ProjectID, prj.DisplayName, prj.RootPath, mcpProjectDisplayName(prj))
	}
	fields = append(fields, ws.Labels...)
	bestRank := 99
	for _, field := range fields {
		lower := strings.ToLower(field)
		if !strings.Contains(lower, needle) {
			continue
		}
		rank := 3
		switch {
		case lower == needle:
			rank = 0
		case strings.HasPrefix(lower, needle):
			rank = 1
		case strings.Contains(lower, " "+needle) || strings.Contains(lower, "/"+needle) || strings.Contains(lower, "-"+needle) || strings.Contains(lower, "_"+needle):
			rank = 2
		}
		if rank < bestRank {
			bestRank = rank
		}
	}
	if len(ws.Metadata) > 0 {
		if encoded, err := json.Marshal(ws.Metadata); err == nil {
			if strings.Contains(strings.ToLower(string(encoded)), needle) && bestRank > 3 {
				bestRank = 3
			}
		}
	}
	if bestRank == 99 {
		return 0, false
	}
	return bestRank, true
}

func mcpWorkspaceRecencyMillis(ws store.WorkspaceRecord, lastUserMessageAt any) int64 {
	parse := func(value string) int64 {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return 0
		}
		parsed, err := time.Parse(time.RFC3339Nano, trimmed)
		if err != nil {
			return 0
		}
		return parsed.UnixMilli()
	}
	best := parse(ws.UpdatedAt)
	if candidate := parse(ws.CreatedAt); candidate > best {
		best = candidate
	}
	if candidate, ok := lastUserMessageAt.(string); ok {
		if ms := parse(candidate); ms > best {
			best = ms
		}
	}
	return best
}

func mcpPathMatchesFilter(filter, candidate string) bool {
	filter = strings.TrimSpace(filter)
	if filter == "" {
		return true
	}
	expandedFilter := pathutil.ExpandTilde(filter)
	expandedCandidate := pathutil.ExpandTilde(candidate)
	if abs, err := filepath.Abs(expandedFilter); err == nil {
		expandedFilter = abs
	}
	if abs, err := filepath.Abs(expandedCandidate); err == nil {
		expandedCandidate = abs
	}
	if pathutil.AreEquivalent(expandedFilter, expandedCandidate) {
		return true
	}
	return pathutil.IsWithin(expandedFilter, expandedCandidate)
}

func (r *mcpServerRuntime) mcpListWorkspaces(input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckWorkspaceServerID(input); err != nil {
		return nil, err
	}
	query := strings.TrimSpace(mcpStringField(input, "query"))
	projectID := strings.TrimSpace(mcpStringField(input, "projectId"))
	cwdFilter := strings.TrimSpace(mcpStringField(input, "cwd"))
	includeBackground := mcpBoolField(input, "includeBackground")
	limit := 20
	if value, ok := mcpIntField(input, "limit"); ok && value > 0 {
		limit = value
	}
	if limit > 100 {
		limit = 100
	}
	catalog, err := r.s.queries().workspaceCatalog()
	if err != nil {
		return nil, err
	}
	lastMessages, err := r.s.queries().workspaceLastUserMessages()
	if err != nil {
		return nil, err
	}
	type rankedRow struct {
		row     map[string]any
		rank    int
		recency int64
		id      string
	}
	matched := make([]rankedRow, 0, len(catalog.Workspaces))
	for _, ws := range catalog.Workspaces {
		if ws.ArchivedAt != nil {
			continue
		}
		if ws.Background && !includeBackground {
			continue
		}
		prj, hasPrj := store.ProjectRecord{}, false
		if trimmed := strings.TrimSpace(ws.ProjectID); trimmed != "" {
			if found, ok := catalog.ProjectByID[trimmed]; ok && found.ArchivedAt == nil {
				prj, hasPrj = found, true
			} else if ok && found.ArchivedAt != nil {
				continue
			}
		}
		if projectID != "" && (ws.ProjectID != projectID) {
			continue
		}
		if cwdFilter != "" && !mcpPathMatchesFilter(cwdFilter, ws.Cwd) {
			continue
		}
		row := r.s.mcpWorkspaceDiscoveryItem(ws, prj, hasPrj)
		rank, ok := mcpWorkspaceMatchRank(ws, prj, hasPrj, row, query)
		if !ok {
			continue
		}
		var lastMessage any
		if value := lastMessages[ws.WorkspaceID]; value != "" {
			lastMessage = value
		}
		matched = append(matched, rankedRow{
			row: row, rank: rank,
			recency: mcpWorkspaceRecencyMillis(ws, lastMessage),
			id:      ws.WorkspaceID,
		})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if query != "" && matched[i].rank != matched[j].rank {
			return matched[i].rank < matched[j].rank
		}
		if matched[i].recency != matched[j].recency {
			return matched[i].recency > matched[j].recency
		}
		return matched[i].id < matched[j].id
	})
	total := len(matched)
	hasMore := total > limit
	rows := make([]any, 0, min(total, limit))
	for i := 0; i < total && i < limit; i++ {
		rows = append(rows, matched[i].row)
	}
	return map[string]any{
		"workspaces": rows,
		"totalCount": total,
		"hasMore":    hasMore,
	}, nil
}

func (r *mcpServerRuntime) mcpInspectWorkspace(ctx context.Context, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckWorkspaceServerID(input); err != nil {
		return nil, err
	}
	workspaceID, err := r.mcpResolveWorkspaceID(ctx, input)
	if err != nil {
		return nil, err
	}
	result, err := r.s.queries().workspaceInspect(workspaceID)
	if err != nil {
		return nil, err
	}
	if !result.Found || result.Archived {
		return nil, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	return r.s.mcpWorkspaceInspect(result.Workspace, result.Project, result.HasProject, result.LastUserMessageAt), nil
}

func (r *mcpServerRuntime) mcpCreateWorkspace(ctx context.Context, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckWorkspaceServerID(input); err != nil {
		return nil, err
	}
	isolation := strings.TrimSpace(mcpStringField(input, "isolation"))
	pathValue := strings.TrimSpace(mcpStringField(input, "path"))
	projectID := strings.TrimSpace(mcpStringField(input, "projectId"))
	mode := strings.TrimSpace(mcpStringField(input, "mode"))
	worktreeSlug := strings.TrimSpace(mcpStringField(input, "worktreeSlug"))
	branchName := strings.TrimSpace(mcpStringField(input, "branchName"))
	baseBranch := strings.TrimSpace(mcpStringField(input, "baseBranch"))
	branch := strings.TrimSpace(mcpStringField(input, "branch"))
	forge := strings.TrimSpace(mcpStringField(input, "forge"))
	prNumber, hasPR := mcpIntField(input, "prNumber")
	background := mcpBoolField(input, "background")

	var title *string
	if value, present := input["title"]; present {
		text, ok := value.(string)
		if !ok {
			return nil, errors.New("title must be a string")
		}
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return nil, errors.New("title cannot be empty")
		}
		title = &trimmed
	}
	metadataRaw, metadataPresent := input["metadata"]

	worktreeOptionsPresent := mode != "" || worktreeSlug != "" || branchName != "" || baseBranch != "" || branch != "" || hasPR || forge != ""

	switch isolation {
	case "local":
		if worktreeOptionsPresent {
			return nil, errors.New("Worktree options require isolation worktree")
		}
		if pathValue == "" {
			return nil, errors.New("path is required for local isolation")
		}
		cwd := expandUserPath(pathValue)
		if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("Directory not found: %s", cwd)
		}
		result, err := r.s.commands().createWorkspace(ctx, workspaceCreateInput{
			Isolation:   "local",
			Path:        cwd,
			ProjectID:   projectID,
			Title:       title,
			MetadataRaw: metadataRaw,
			MetadataSet: metadataPresent,
			Background:  background,
		})
		if err != nil {
			return nil, err
		}
		return r.s.mcpWorkspaceSummary(result.Workspace, result.Project, result.HasProject), nil

	case "worktree":
		switch modeOrDefault(mode) {
		case "branch-off":
			if branch != "" || hasPR || forge != "" {
				return nil, errors.New("branch, prNumber, and forge require a checkout mode")
			}
		case "checkout-branch":
			if branch == "" {
				return nil, errors.New("branch is required for checkout-branch mode")
			}
			if branchName != "" || baseBranch != "" || hasPR || forge != "" {
				return nil, errors.New("branchName, baseBranch, prNumber, and forge are not valid for checkout-branch mode")
			}
		case "checkout-pr":
			if !hasPR || prNumber <= 0 {
				return nil, errors.New("prNumber is required for checkout-pr mode")
			}
			if branchName != "" || baseBranch != "" || branch != "" {
				return nil, errors.New("branchName, baseBranch, and branch are not valid for checkout-pr mode")
			}
		default:
			return nil, fmt.Errorf("Unknown worktree mode %q", mode)
		}
		if pathValue == "" && projectID == "" {
			return nil, errors.New("path or projectId is required for worktree isolation")
		}
		var action, refName, intentBranchName string
		var checkoutSource *sourceCheckoutSource
		switch modeOrDefault(mode) {
		case "branch-off":
			action = "branch-off"
			refName = baseBranch
			intentBranchName = branchName
		case "checkout-branch":
			action = "checkout"
			refName = branch
		case "checkout-pr":
			action = "checkout"
			checkoutSource = &sourceCheckoutSource{Number: prNumber, Forge: forge}
		}
		intentInput := worktreeSourceIntentInput(action, refName, baseBranch, intentBranchName, worktreeSlug, checkoutSource)
		result, err := r.s.commands().createWorkspace(ctx, workspaceCreateInput{
			Isolation:   "worktree",
			Path:        pathValue,
			ProjectID:   projectID,
			Worktree:    intentInput,
			Title:       title,
			MetadataRaw: metadataRaw,
			MetadataSet: metadataPresent,
			Background:  background,
		})
		if err != nil {
			return nil, err
		}
		return r.s.mcpWorkspaceSummary(result.Workspace, result.Project, result.HasProject), nil

	case "managed":
		if pathValue != "" {
			return nil, errors.New("path cannot be set when isolation is managed")
		}
		if projectID != "" {
			return nil, errors.New("projectId cannot be set when isolation is managed")
		}
		if worktreeOptionsPresent {
			return nil, errors.New("Worktree options require isolation worktree")
		}
		result, err := r.s.commands().createWorkspace(ctx, workspaceCreateInput{
			Isolation:   "managed",
			Title:       title,
			MetadataRaw: metadataRaw,
			MetadataSet: metadataPresent,
			Background:  background,
		})
		if err != nil {
			return nil, err
		}
		return r.s.mcpWorkspaceSummary(result.Workspace, result.Project, result.HasProject), nil
	}
	return nil, fmt.Errorf("Unknown workspace isolation %q", isolation)
}

func modeOrDefault(mode string) string {
	if strings.TrimSpace(mode) == "" {
		return "branch-off"
	}
	return strings.TrimSpace(mode)
}

func (r *mcpServerRuntime) mcpRenameWorkspace(ctx context.Context, input map[string]any) (map[string]any, error) {
	workspaceID, err := r.mcpResolveWorkspaceID(ctx, input)
	if err != nil {
		return nil, err
	}
	title, ok := input["title"].(string)
	if !ok {
		return nil, errors.New("title is required")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("title is required")
	}
	_, err = r.s.commands().renameWorkspace(workspaceID, title)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"success":     true,
		"workspaceId": workspaceID,
		"title":       title,
	}, nil
}

func (r *mcpServerRuntime) mcpUpdateWorkspace(ctx context.Context, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckWorkspaceServerID(input); err != nil {
		return nil, err
	}
	workspaceID, resolveErr := r.mcpResolveWorkspaceID(ctx, input)
	if resolveErr != nil {
		return nil, resolveErr
	}
	hasTitle := mcpInputHas(input, "title")
	hasMetadata := mcpInputHas(input, "metadata")
	if !hasTitle && !hasMetadata {
		return nil, errors.New("Specify at least one field to update: title or metadata")
	}
	var newTitle *string
	clearTitle := false
	if hasTitle {
		value := input["title"]
		if value == nil {
			clearTitle = true
		} else {
			text, ok := value.(string)
			if !ok {
				return nil, errors.New("title must be a string or null")
			}
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				return nil, errors.New("title cannot be empty")
			}
			newTitle = &trimmed
		}
	}
	var metadataPatch map[string]any
	if hasMetadata {
		value := input["metadata"]
		if value == nil {
			return nil, errors.New("metadata must be an object")
		}
		parsed, err := workspaceMetadataPatch(value)
		if err != nil {
			return nil, err
		}
		metadataPatch = parsed
	}
	commandInput := workspaceUpdateInput{
		WorkspaceID: workspaceID,
		HasTitle:    hasTitle,
		HasMetadata: hasMetadata,
		Metadata:    metadataPatch,
	}
	if hasTitle && !clearTitle {
		commandInput.Title = newTitle
	}
	updated, err := r.s.commands().updateWorkspace(commandInput)
	if err != nil {
		return nil, err
	}
	prj, hasPrj, err := r.s.queries().workspaceProject(updated)
	if err != nil {
		return nil, err
	}
	return r.s.mcpWorkspaceSummary(updated, prj, hasPrj), nil
}

func mcpDirectoryIsEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	return len(entries) == 0
}

func (r *mcpServerRuntime) mcpArchiveWorkspace(ctx context.Context, input map[string]any) (*mcp.CallToolResult, map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		return nil, nil, errors.New("workspaceId is required")
	}
	force := mcpBoolField(input, "force")
	ws, ok, err := r.s.queries().workspaceRecord(workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if !ok || ws.ArchivedAt != nil {
		return nil, nil, fmt.Errorf("Workspace not found: %s", workspaceID)
	}
	if ws.IsBySpaceOwnedDirectory && !force && !mcpDirectoryIsEmpty(ws.Cwd) {
		message := "Workspace directory is not empty."
		return mcpBlockedArchiveResult(workspaceID, "directory.not_empty", message), nil, nil
	}
	result := r.s.commands().archiveWorkspace(ctx, workspaceArchiveRequest{
		WorkspaceID:            workspaceID,
		Force:                  force,
		ArchiveID:              "mcp_" + randomHex(8),
		DeleteManagedDirectory: ws.IsBySpaceOwnedDirectory,
	})
	if result.canceled {
		return nil, nil, context.Canceled
	}
	if result.err != nil {
		if errors.Is(result.err, errArchiveNeedsConfirmation) {
			return mcpBlockedArchiveResult(workspaceID, "worktree.uncommitted_changes", result.err.Error()), nil, nil
		}
		return nil, nil, result.err
	}
	archivedIDs := make([]any, len(result.archivedAgentIDs))
	for i, id := range result.archivedAgentIDs {
		archivedIDs[i] = id
	}
	out := map[string]any{
		"workspaceId":      workspaceID,
		"archivedAgentIds": archivedIDs,
		"removedDirectory": result.removedDirectory,
	}
	if result.left != nil {
		out["directoryLeftBehind"] = map[string]any{
			"path":   result.left.Path,
			"reason": result.left.Reason,
		}
	}
	return nil, out, nil
}

func mcpBlockedArchiveResult(workspaceID, code, warning string) *mcp.CallToolResult {
	message := "Archive blocked:\n- " + warning + "\nNothing was changed."
	structured := map[string]any{
		"workspaceId": workspaceID,
		"blocked":     true,
		"warnings": []any{
			map[string]any{"code": code, "message": warning},
		},
		"error": message,
	}
	return &mcp.CallToolResult{
		IsError:           true,
		Content:           []mcp.Content{&mcp.TextContent{Text: message}},
		StructuredContent: structured,
	}
}
