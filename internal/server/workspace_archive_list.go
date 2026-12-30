package server

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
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

type archiveAgentSummary struct {
	ID       string  `json:"id"`
	Title    *string `json:"title"`
	Provider string  `json:"provider"`
}

type workspaceArchiveRow struct {
	ProjectID *string               `json:"projectId"`
	Agents    []archiveAgentSummary `json:"agents"`
	workspaceArchiveCursor
	Name        string  `json:"name"`
	ProjectName string  `json:"projectName"`
	Cwd         string  `json:"cwd"`
	Branch      *string `json:"branch"`
	AgentCount  int     `json:"agentCount"`
}

func (s *Server) handleWorkspaceArchiveList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		WorkspaceID *string                 `json:"workspaceId"`
		RequestID   string                  `json:"requestId"`
		Limit       int                     `json:"limit"`
		Query       string                  `json:"query"`
		Before      *workspaceArchiveCursor `json:"before"`
	}
	requestError := func(code, message string) {
		_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
			"requestId": req.RequestID, "requestType": "workspace.archive.list.request",
			"code": code, "error": message,
		})
	}
	if err := json.Unmarshal(raw, &req); err != nil || (req.WorkspaceID != nil && *req.WorkspaceID == "") || req.Limit < 1 || req.Limit > 200 {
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
	byWorkspace := make(map[string][]*store.AgentRecord)
	for i := range agents {
		agent := &agents[i]
		if agent.Background || isClientHiddenAgent(*agent) || (checker != nil && !checker.allowsAgentRecord(*agent)) {
			continue
		}
		byWorkspace[agent.WorkspaceID] = append(byWorkspace[agent.WorkspaceID], agent)
	}

	rows := make([]workspaceArchiveRow, 0)
	for _, ws := range catalog.Workspaces {
		if ws.Background || (req.WorkspaceID != nil && *req.WorkspaceID != ws.WorkspaceID) || ws.ArchivedAt == nil || (checker != nil && !checker.allowsWorkspace(ws.WorkspaceID)) {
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
		visible := byWorkspace[ws.WorkspaceID]
		summaries, ok := archiveSearchAgents(query, name, projectName, ws, visible)
		if !ok {
			continue
		}
		var projectID *string
		if hasProject && (checker == nil || checker.allowsProject(prj.ProjectID)) {
			projectID = &prj.ProjectID
		}
		rows = append(rows, workspaceArchiveRow{
			workspaceArchiveCursor: cursor,
			Name:                   name, ProjectName: projectName, Cwd: ws.Cwd, Branch: ws.Branch,
			AgentCount: len(visible), ProjectID: projectID, Agents: summaries,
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

// Only the already filtered heads participate in matching and default selection.
func archiveSearchAgents(query, name, project string, ws store.WorkspaceRecord, agents []*store.AgentRecord) ([]archiveAgentSummary, bool) {
	lastUsed := func(a *store.AgentRecord) time.Time {
		stamp := a.CreatedAt
		if a.LastUserMessageAt != nil {
			stamp = *a.LastUserMessageAt
		}
		t, _ := time.Parse(time.RFC3339Nano, stamp)
		return t
	}
	sort.Slice(agents, func(i, j int) bool {
		a, b := lastUsed(agents[i]), lastUsed(agents[j])
		if a.Equal(b) {
			return agents[i].ID < agents[j].ID
		}
		return a.After(b)
	})
	heads := []archiveAgentSummary{}
	summary := func(a *store.AgentRecord) archiveAgentSummary {
		return archiveAgentSummary{ID: a.ID, Title: a.Title, Provider: a.Provider}
	}
	if len(agents) > 0 {
		heads = append(heads, summary(agents[0]))
	}
	if query == "" || strings.Contains(strings.ToLower(ws.Cwd), query) || strings.Contains(strings.ToLower(ws.WorkspaceID), query) {
		return heads, true
	}
	placement := map[string]any{"workspaceName": name, "projectName": project}
	if ws.Branch != nil {
		placement["checkout"] = map[string]any{"currentBranch": *ws.Branch}
	}
	if _, ok := scoreAgentHistoryCandidate(query, store.AgentRecord{}, placement); ok {
		return heads, true
	}
	type hit struct{ index, score int }
	var hits []hit
	for i, a := range agents {
		if score, ok := scoreAgentHistoryCandidate(query, *a, placement); ok {
			hits = append(hits, hit{i, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score < hits[j].score })
	for _, h := range hits {
		if h.index != 0 {
			heads = append(heads, summary(agents[h.index]))
		}
		if len(heads) == 5 {
			break
		}
	}
	return heads, len(hits) > 0
}
