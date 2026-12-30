package server

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type workspaceArchiveCursor struct {
	ArchivedAt  time.Time `json:"archivedAt"`
	WorkspaceID string    `json:"workspaceId"`
}

func (c workspaceArchiveCursor) newerThan(other workspaceArchiveCursor) bool {
	if c.ArchivedAt.Equal(other.ArchivedAt) {
		return c.WorkspaceID < other.WorkspaceID
	}
	return c.ArchivedAt.After(other.ArchivedAt)
}

type workspaceArchiveRow struct {
	workspaceArchiveCursor
	Name        string  `json:"name"`
	ProjectName string  `json:"projectName"`
	Cwd         string  `json:"cwd"`
	Branch      *string `json:"branch"`
	AgentCount  int     `json:"agentCount"`
}

func (s *Server) handleWorkspaceArchiveList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string                  `json:"requestId"`
		Limit     int                     `json:"limit"`
		Query     string                  `json:"query"`
		Before    *workspaceArchiveCursor `json:"before"`
	}
	requestError := func(code, message string) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "workspace.archive.list.request",
			"code": code, "error": message,
		})
	}
	if err := json.Unmarshal(raw, &req); err != nil || req.Limit < 1 || req.Limit > 200 {
		requestError("invalid_request", "Invalid workspace archive page.")
		return
	}

	catalog, err := s.queries().workspaceCatalog()
	if err != nil {
		requestError("workspace_archive_list_failed", err.Error())
		return
	}
	agents, err := s.store.ListAgents()
	if err != nil {
		requestError("workspace_archive_list_failed", err.Error())
		return
	}
	checker := s.scopeCheckerForRequest(ctx, sink)
	query := strings.ToLower(strings.TrimSpace(req.Query))
	matches := func(s string) bool { return strings.Contains(strings.ToLower(s), query) }

	agentCounts := make(map[string]int)
	titleMatches := make(map[string]bool)
	for _, agent := range agents {
		if isClientHiddenAgent(agent) || (checker != nil && !checker.allowsAgentRecord(agent)) {
			continue
		}
		agentCounts[agent.WorkspaceID]++
		if query != "" && agent.Title != nil && matches(*agent.Title) {
			titleMatches[agent.WorkspaceID] = true
		}
	}

	rows := make([]workspaceArchiveRow, 0)
	for _, ws := range catalog.Workspaces {
		if ws.ArchivedAt == nil || (checker != nil && !checker.allowsWorkspace(ws.WorkspaceID)) {
			continue
		}
		prj, hasProject := catalog.ProjectByID[ws.ProjectID]
		if (!hasProject && !ws.IsProjectlessDirectory()) || prj.ArchivedAt != nil {
			continue
		}
		archivedAt, _ := time.Parse(time.RFC3339Nano, *ws.ArchivedAt)
		cursor := workspaceArchiveCursor{ArchivedAt: archivedAt, WorkspaceID: ws.WorkspaceID}
		// The boundary still works if the last row was restored since the previous page.
		if req.Before != nil && !req.Before.newerThan(cursor) {
			continue
		}
		// Use persisted names and paths. History does not need live checkout, script or forge state.
		descriptor := buildWorkspaceDescriptorWithMissing(ws, prj, false)
		name := stringField(descriptor, "name")
		projectName := stringField(descriptor, "projectDisplayName")
		branchMatches := ws.Branch != nil && matches(*ws.Branch)
		if !matches(name) && !matches(projectName) && !matches(ws.Cwd) && !matches(ws.WorkspaceID) &&
			!branchMatches && !titleMatches[ws.WorkspaceID] {
			continue
		}
		rows = append(rows, workspaceArchiveRow{
			workspaceArchiveCursor: cursor,
			Name:                   name, ProjectName: projectName, Cwd: ws.Cwd, Branch: ws.Branch,
			AgentCount: agentCounts[ws.WorkspaceID],
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].workspaceArchiveCursor.newerThan(rows[j].workspaceArchiveCursor)
	})
	var nextCursor *workspaceArchiveCursor
	if len(rows) > req.Limit {
		rows = rows[:req.Limit]
		nextCursor = &rows[len(rows)-1].workspaceArchiveCursor
	}
	_ = s.sendSessionMsg(ctx, sink, "workspace.archive.list.response", map[string]any{
		"requestId": req.RequestID, "workspaces": rows, "nextCursor": nextCursor,
	})
}
