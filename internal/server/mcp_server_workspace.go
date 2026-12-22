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

func mcpWorkspaceMetadataPatch(raw any) (map[string]any, error) {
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

func mcpApplyMetadataPatch(existing, patch map[string]any) map[string]any {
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

func mcpCloneMetadata(metadata map[string]any) map[string]any {
	out := make(map[string]any, len(metadata))
	for key, value := range metadata {
		out[key] = value
	}
	return out
}

func (r *mcpServerRuntime) mcpListHosts(ctx context.Context, permissions []string) (map[string]any, error) {
	payload, err := r.invokeRPC(ctx, permissions, "hosts.list.request", nil, nil)
	if err != nil {
		return nil, err
	}
	directory, ok := payload["directory"].(map[string]any)
	if !ok {
		return nil, errors.New("Connected hosts response is missing its directory")
	}
	return directory, nil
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

func (s *Server) mcpWorkspaceProject(ws store.WorkspaceRecord) (store.ProjectRecord, bool) {
	if strings.TrimSpace(ws.ProjectID) == "" {
		return store.ProjectRecord{}, false
	}
	prj, ok := s.projectForWorkspace(ws.ProjectID)
	if !ok {
		return store.ProjectRecord{}, false
	}
	return prj, true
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

func (s *Server) mcpWorkspaceLastUserMessageAt(workspaceID string) any {
	agents, err := s.store.ListAgents()
	if err != nil {
		return nil
	}
	latest := ""
	for _, rec := range agents {
		if rec.WorkspaceID != workspaceID || rec.ArchivedAt != nil {
			continue
		}
		if rec.LastUserMessageAt != nil {
			latest = laterRFC3339(latest, strings.TrimSpace(*rec.LastUserMessageAt))
		}
	}
	if latest == "" {
		return nil
	}
	return latest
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
		"metadata":    mcpCloneMetadata(ws.Metadata),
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

func (s *Server) mcpWorkspaceInspect(ws store.WorkspaceRecord, prj store.ProjectRecord, hasPrj bool) map[string]any {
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
		"metadata":          mcpCloneMetadata(ws.Metadata),
		"status":            status,
		"activityAt":        activityAt,
		"createdAt":         createdAt,
		"updatedAt":         updatedAt,
		"lastUserMessageAt": s.mcpWorkspaceLastUserMessageAt(ws.WorkspaceID),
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
	s := r.s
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
	projects, _ := s.store.ListProjects()
	prjByID := make(map[string]store.ProjectRecord, len(projects))
	for _, prj := range projects {
		prjByID[prj.ProjectID] = prj
	}
	workspaces, err := s.store.ListWorkspaces()
	if err != nil {
		return nil, err
	}
	type rankedRow struct {
		row     map[string]any
		rank    int
		recency int64
		id      string
	}
	matched := make([]rankedRow, 0, len(workspaces))
	for _, ws := range workspaces {
		if ws.ArchivedAt != nil {
			continue
		}
		if ws.Background && !includeBackground {
			continue
		}
		prj, hasPrj := store.ProjectRecord{}, false
		if trimmed := strings.TrimSpace(ws.ProjectID); trimmed != "" {
			if found, ok := prjByID[trimmed]; ok && found.ArchivedAt == nil {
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
		row := s.mcpWorkspaceDiscoveryItem(ws, prj, hasPrj)
		rank, ok := mcpWorkspaceMatchRank(ws, prj, hasPrj, row, query)
		if !ok {
			continue
		}
		matched = append(matched, rankedRow{
			row: row, rank: rank,
			recency: mcpWorkspaceRecencyMillis(ws, s.mcpWorkspaceLastUserMessageAt(ws.WorkspaceID)),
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

func (r *mcpServerRuntime) mcpInspectWorkspace(input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckWorkspaceServerID(input); err != nil {
		return nil, err
	}
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		return nil, errors.New("workspaceId is required outside an agent-scoped session")
	}
	ws, ok := r.s.workspaceRecord(workspaceID)
	if !ok || ws.ArchivedAt != nil {
		return nil, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	r.s.refreshWorkspaceStatusBuckets()
	prj, hasPrj := r.s.mcpWorkspaceProject(ws)
	return r.s.mcpWorkspaceInspect(ws, prj, hasPrj), nil
}

func (r *mcpServerRuntime) mcpCreateWorkspace(ctx context.Context, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckWorkspaceServerID(input); err != nil {
		return nil, err
	}
	s := r.s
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
	var metadataPatch map[string]any
	if value, present := input["metadata"]; present {
		parsed, err := mcpWorkspaceMetadataPatch(value)
		if err != nil {
			return nil, err
		}
		metadataPatch = parsed
	}
	initialMetadata := map[string]any{}
	if metadataPatch != nil {
		initialMetadata = mcpApplyMetadataPatch(nil, metadataPatch)
	}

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
		info, err := os.Stat(cwd)
		if err != nil || !info.IsDir() {
			return nil, fmt.Errorf("Directory not found: %s", cwd)
		}
		prj, ws, err := s.createWorkspaceForDirectory(cwd, projectID)
		if err != nil {
			return nil, err
		}
		s.adoptWorktreePlacement(ctx, &ws)
		ws.Title = title
		if metadataPatch != nil {
			ws.Metadata = mcpApplyMetadataPatch(ws.Metadata, metadataPatch)
		}
		ws.Background = background
		if err := s.store.UpsertWorkspace(ws); err != nil {
			return nil, err
		}
		s.announceProject(prj)
		s.broadcastWorkspaceUpsertStatus(ws, prj, "")
		s.broadcastCheckoutStatusUpdate(ctx, ws.Cwd)
		return s.mcpWorkspaceSummary(ws, prj, true), nil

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
		sourceRoot := ""
		if projectID != "" {
			sourceRoot = strings.TrimSpace(s.projectRootByID(projectID))
			if sourceRoot == "" && pathValue == "" {
				return nil, fmt.Errorf("Project not found: %s", projectID)
			}
		}
		if pathValue != "" {
			sourceRoot = expandUserPath(pathValue)
			if info, err := os.Stat(sourceRoot); err != nil || !info.IsDir() {
				return nil, fmt.Errorf("Directory not found: %s", sourceRoot)
			}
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
		ws, prj, err := s.createWorktreeWorkspaceWithProject(ctx, sourceRoot, projectID, intentInput, nil, true)
		if err != nil {
			return nil, err
		}
		ws.Title = title
		if metadataPatch != nil {
			ws.Metadata = mcpApplyMetadataPatch(ws.Metadata, metadataPatch)
		}
		ws.Background = background
		if err := s.store.UpsertWorkspace(ws); err != nil {
			return nil, err
		}
		s.broadcastWorkspaceUpsertStatus(ws, prj, "")
		return s.mcpWorkspaceSummary(ws, prj, true), nil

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
		workspaceID := store.NewWorkspaceID()
		cwd := filepath.Join(s.homeDir, "workspaces", workspaceID)
		if err := os.MkdirAll(cwd, 0o755); err != nil {
			return nil, err
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		displayName := "New workspace"
		ws := store.WorkspaceRecord{
			WorkspaceID:             workspaceID,
			ProjectID:               "",
			Cwd:                     cwd,
			Kind:                    "directory",
			DisplayName:             displayName,
			Title:                   title,
			Metadata:                initialMetadata,
			Background:              background,
			IsBySpaceOwnedDirectory: true,
			CreatedAt:               now,
			UpdatedAt:               now,
		}
		if err := s.store.UpsertWorkspace(ws); err != nil {
			_ = os.RemoveAll(cwd)
			return nil, err
		}
		return s.mcpWorkspaceSummary(ws, store.ProjectRecord{}, false), nil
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
	s := r.s
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		return nil, errors.New("workspaceId is required outside an agent-scoped session")
	}
	title, ok := input["title"].(string)
	if !ok {
		return nil, errors.New("title is required")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, errors.New("title is required")
	}
	ws, found := s.workspaceRecord(workspaceID)
	if !found {
		return nil, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	if ws.ArchivedAt != nil {
		return nil, fmt.Errorf("Workspace %s is archived", workspaceID)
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
		return nil, err
	}
	if updated == nil {
		return nil, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	s.mcpBroadcastWorkspaceUpdate(*updated)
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
	s := r.s
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		return nil, errors.New("workspaceId is required outside an agent-scoped session")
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
		parsed, err := mcpWorkspaceMetadataPatch(value)
		if err != nil {
			return nil, err
		}
		metadataPatch = parsed
	}
	ws, found := s.workspaceRecord(workspaceID)
	if !found {
		return nil, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	if ws.ArchivedAt != nil {
		return nil, fmt.Errorf("Workspace %s is archived", workspaceID)
	}
	updated, err := s.store.UpdateWorkspace(workspaceID, func(rec *store.WorkspaceRecord) error {
		if rec.ArchivedAt != nil {
			return fmt.Errorf("Workspace %s is archived", workspaceID)
		}
		if hasTitle {
			if clearTitle {
				rec.Title = nil
			} else {
				rec.Title = newTitle
			}
		}
		if hasMetadata {
			rec.Metadata = mcpApplyMetadataPatch(rec.Metadata, metadataPatch)
		}
		rec.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, fmt.Errorf("Workspace %s not found", workspaceID)
	}
	s.mcpBroadcastWorkspaceUpdate(*updated)
	prj, hasPrj := s.mcpWorkspaceProject(*updated)
	return s.mcpWorkspaceSummary(*updated, prj, hasPrj), nil
}

func (s *Server) mcpBroadcastWorkspaceUpdate(ws store.WorkspaceRecord) {
	if prj, ok := s.mcpWorkspaceProject(ws); ok {
		s.broadcastWorkspaceUpsert(ws, prj)
	}
}

func (r *mcpServerRuntime) mcpCheckWorkspaceServerID(input map[string]any) error {
	serverID := strings.TrimSpace(mcpStringField(input, "serverId"))
	if serverID == "" || serverID == r.s.serverID {
		return nil
	}
	if r.s.connectedHosts == nil {
		return fmt.Errorf("Unknown host %s", serverID)
	}
	directory := r.s.connectedHosts.list()
	hosts, _ := directory["hosts"].([]map[string]any)
	for _, host := range hosts {
		id, _ := host["serverId"].(string)
		if id != serverID {
			continue
		}
		if enabled, ok := host["enabled"].(bool); ok && !enabled {
			return fmt.Errorf("Enable host %s before using it", serverID)
		}
		if status, _ := host["status"].(string); status != "online" {
			if status == "" {
				status = "offline"
			}
			return fmt.Errorf("Host %s is %s", serverID, status)
		}
		return fmt.Errorf("Host %s is not reachable for this operation", serverID)
	}
	return fmt.Errorf("Unknown host %s", serverID)
}

func (s *Server) mcpWorkspaceAgentIDs(workspaceID string) []string {
	seen := map[string]struct{}{}
	agents, _ := s.store.ListAgents()
	for _, rec := range agents {
		if rec.WorkspaceID == workspaceID && rec.ArchivedAt == nil {
			seen[rec.ID] = struct{}{}
		}
	}
	s.mu.Lock()
	for id, mp := range s.agents {
		if mp == nil {
			continue
		}
		rec := mp.recordSnapshot()
		if rec.WorkspaceID == workspaceID && rec.ArchivedAt == nil {
			seen[id] = struct{}{}
		}
	}
	s.mu.Unlock()
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func mcpDirectoryIsEmpty(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	return len(entries) == 0
}

func (r *mcpServerRuntime) mcpArchiveWorkspace(ctx context.Context, input map[string]any) (*mcp.CallToolResult, map[string]any, error) {
	s := r.s
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		return nil, nil, errors.New("workspaceId is required")
	}
	force := mcpBoolField(input, "force")
	ws, ok := s.workspaceRecord(workspaceID)
	if !ok || ws.ArchivedAt != nil {
		return nil, nil, fmt.Errorf("Workspace not found: %s", workspaceID)
	}
	if ws.IsBySpaceOwnedDirectory && !force && !mcpDirectoryIsEmpty(ws.Cwd) {
		message := "Workspace directory is not empty."
		return mcpBlockedArchiveResult(workspaceID, "directory.not_empty", message), nil, nil
	}
	archivedAgentIDs := s.mcpWorkspaceAgentIDs(workspaceID)
	run := s.reserveWorkspaceOperation(ctx, archiveOperation, []string{workspaceID}, force, "", "mcp:"+workspaceID)
	result := run()
	if result.err != nil {
		if errors.Is(result.err, errArchiveNeedsConfirmation) {
			return mcpBlockedArchiveResult(workspaceID, "worktree.uncommitted_changes", result.err.Error()), nil, nil
		}
		return nil, nil, result.err
	}
	removedDirectory := false
	if ws.IsBySpaceOwnedWorktree {
		if _, statErr := os.Stat(ws.Cwd); os.IsNotExist(statErr) {
			removedDirectory = true
		}
	}
	if ws.IsBySpaceOwnedDirectory {
		if err := os.RemoveAll(ws.Cwd); err == nil {
			removedDirectory = true
		}
	}
	archivedIDs := make([]any, 0, len(archivedAgentIDs))
	for _, id := range archivedAgentIDs {
		rec, getErr := s.store.GetAgent(id)
		if getErr == nil && rec != nil && (rec.ArchivedAt != nil || rec.WorkspaceID == workspaceID) {
			archivedIDs = append(archivedIDs, id)
		}
	}
	out := map[string]any{
		"workspaceId":      workspaceID,
		"archivedAgentIds": archivedIDs,
		"removedDirectory": removedDirectory,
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
