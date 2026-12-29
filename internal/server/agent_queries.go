package server

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/activity"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func (q *queryPort) agentRecords() ([]store.AgentRecord, error) {
	return q.s.store.ListAgents()
}

func (q *queryPort) agentRecord(agentID string) (*store.AgentRecord, error) {
	return q.s.store.GetAgent(agentID)
}

func (q *queryPort) resolveAgentID(requested string) (string, *store.AgentRecord, error) {
	want := strings.TrimSpace(requested)
	if want == "" {
		return "", nil, errors.New("agentId is required")
	}
	records, err := q.agentRecords()
	if err != nil {
		return "", nil, err
	}
	lowerWant := strings.ToLower(want)
	var exact *store.AgentRecord
	var prefixMatches []store.AgentRecord
	var titleMatches []store.AgentRecord
	for i := range records {
		rec := records[i]
		if rec.Internal || isClientHiddenAgent(rec) {
			continue
		}
		idLower := strings.ToLower(rec.ID)
		if idLower == lowerWant {
			copy := rec
			exact = &copy
			break
		}
		if strings.HasPrefix(idLower, lowerWant) {
			prefixMatches = append(prefixMatches, rec)
		}
		if rec.Title != nil && strings.EqualFold(strings.TrimSpace(*rec.Title), want) {
			titleMatches = append(titleMatches, rec)
		}
	}
	if exact != nil {
		return exact.ID, exact, nil
	}
	if len(prefixMatches) == 1 {
		copy := prefixMatches[0]
		return copy.ID, &copy, nil
	}
	if len(prefixMatches) > 1 {
		ids := make([]string, 0, len(prefixMatches))
		for _, rec := range prefixMatches {
			ids = append(ids, rec.ID)
		}
		sort.Strings(ids)
		return "", nil, fmt.Errorf("Agent ID prefix %q is ambiguous (%s). Pass a longer prefix or the full agent ID.", want, strings.Join(ids, ", "))
	}
	if len(titleMatches) == 1 {
		copy := titleMatches[0]
		return copy.ID, &copy, nil
	}
	if len(titleMatches) > 1 {
		ids := make([]string, 0, len(titleMatches))
		for _, rec := range titleMatches {
			ids = append(ids, rec.ID)
		}
		sort.Strings(ids)
		return "", nil, fmt.Errorf("Agent title %q is ambiguous (%s). Pass an agent ID instead.", want, strings.Join(ids, ", "))
	}
	return "", nil, fmt.Errorf("Agent %s not found", want)
}

func (q *queryPort) agentPayload(agentID string) (any, error) {
	rec, err := q.s.store.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if payload := q.s.getAgentPayload(agentID); payload != nil {
		return payload, nil
	}
	if rec == nil {
		return nil, nil
	}
	return q.s.buildAgentSnapshotPayload(*rec), nil
}

type agentStatusQueryResult struct {
	Agent     any
	TurnID    string
	TurnState string
	Project   any
}

func (q *queryPort) agentStatus(agentID string) (agentStatusQueryResult, error) {
	rec, err := q.s.store.GetAgent(agentID)
	if err != nil {
		return agentStatusQueryResult{}, err
	}
	payload := q.s.getAgentPayload(agentID)
	turn := q.s.currentTurn(agentID)
	result := agentStatusQueryResult{
		Agent:     payload,
		TurnID:    turn.id,
		TurnState: string(turn.state),
	}
	if rec != nil {
		placement, err := q.agentProjectPlacement(*rec)
		if err != nil {
			return result, err
		}
		result.Project = placement
	}
	return result, nil
}

func (q *queryPort) agentProjectPlacement(rec store.AgentRecord) (map[string]any, error) {
	projects, projectsErr := q.s.store.ListProjects()
	workspaces, workspacesErr := q.s.store.ListWorkspaces()
	if err := errors.Join(projectsErr, workspacesErr); err != nil {
		return nil, err
	}
	return buildProjectPlacementForRecordWith(rec, projects, workspaces), nil
}

type agentCatalogData struct {
	Agents        []store.AgentRecord
	Projects      []store.ProjectRecord
	Workspaces    []store.WorkspaceRecord
	ProjectByID   map[string]store.ProjectRecord
	WorkspaceByID map[string]store.WorkspaceRecord
}

func (q *queryPort) agentCatalog() (agentCatalogData, error) {
	records, recordsErr := q.s.store.ListAgents()
	projects, projectsErr := q.s.store.ListProjects()
	workspaces, workspacesErr := q.s.store.ListWorkspaces()
	prjByID := make(map[string]store.ProjectRecord, len(projects))
	for _, prj := range projects {
		prjByID[prj.ProjectID] = prj
	}
	wsByID := make(map[string]store.WorkspaceRecord, len(workspaces))
	for _, ws := range workspaces {
		wsByID[ws.WorkspaceID] = ws
	}
	return agentCatalogData{
		Agents:        records,
		Projects:      projects,
		Workspaces:    workspaces,
		ProjectByID:   prjByID,
		WorkspaceByID: wsByID,
	}, errors.Join(recordsErr, projectsErr, workspacesErr)
}

func (q *queryPort) agentHistoryForRead(agentID string) (historyRead, error) {
	return q.s.historyForRead(agentID)
}

func (q *queryPort) agentActivity(agentID string, rec store.AgentRecord, limit int, hasLimit bool) (map[string]any, error) {
	var rows []sdk.TimelineEntry
	currentRecord := rec
	if rec.ArchivedAt != nil {
		if diskRows, ok := q.s.historyOnDisk(rec); ok {
			rows = visibleTimelineEntries(diskRows)
		}
	} else {
		read, err := q.s.historyForRead(agentID)
		if err != nil {
			return nil, err
		}
		rows = read.rows
		currentRecord = read.record
	}
	if hasLimit && limit < 0 {
		limit = 0
	}
	projected := projectTimelineRows(rows, "projected")
	totalProjected := len(projected)
	shown := totalProjected
	startIndex := 0
	if hasLimit && limit > 0 && limit < totalProjected {
		shown = limit
		startIndex = totalProjected - limit
	}
	items := make([]sdk.TimelineItem, 0, shown)
	for _, entry := range projected[startIndex:] {
		items = append(items, entry.Item)
	}
	noun := "activities"
	if totalProjected == 1 {
		noun = "activity"
	}
	countHeader := fmt.Sprintf("Showing all %d %s", totalProjected, noun)
	if hasLimit && limit > 0 && shown < totalProjected {
		countHeader = fmt.Sprintf("Showing %d of %d %s (limited to %d)", shown, totalProjected, noun, limit)
	}
	content := countHeader + "\n\n" + activity.CurateAgentActivity(items, activity.CuratorOptions{})
	var currentMode any
	if currentRecord.Config != nil && currentRecord.Config.ModeID != nil && strings.TrimSpace(*currentRecord.Config.ModeID) != "" {
		currentMode = strings.TrimSpace(*currentRecord.Config.ModeID)
	} else if currentRecord.LastModeID != nil && strings.TrimSpace(*currentRecord.LastModeID) != "" {
		currentMode = strings.TrimSpace(*currentRecord.LastModeID)
	}
	return map[string]any{
		"agentId":       agentID,
		"updateCount":   len(rows),
		"currentModeId": currentMode,
		"content":       content,
	}, nil
}

func sanitizeMCPPermissionRequest(request map[string]any) map[string]any {
	out := make(map[string]any, len(request))
	for key, value := range request {
		if value == nil {
			continue
		}
		out[key] = value
	}
	if id, _ := out["id"].(string); strings.TrimSpace(id) == "" {
		if requestID, _ := request["requestId"].(string); strings.TrimSpace(requestID) != "" {
			out["id"] = requestID
		}
	}
	return out
}

func (q *queryPort) pendingPermissions() map[string]any {
	s := q.s
	s.mu.Lock()
	ids := make([]string, 0, len(s.agents))
	for id := range s.agents {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	sort.Strings(ids)
	permissions := make([]any, 0)
	for _, id := range ids {
		s.mu.Lock()
		mp := s.agents[id]
		s.mu.Unlock()
		if mp == nil || mp.session == nil {
			continue
		}
		pending := mp.visiblePermissions()
		if len(pending) == 0 {
			continue
		}
		rec := mp.recordSnapshot()
		if rec.ArchivedAt != nil || rec.Internal || isClientHiddenAgent(rec) {
			continue
		}
		payload := s.buildAgentSnapshotPayload(rec)
		status, _ := payload["status"].(string)
		if strings.TrimSpace(status) == "" {
			status = "idle"
		}
		for _, request := range pending {
			if request == nil {
				continue
			}
			permissions = append(permissions, map[string]any{
				"agentId": id,
				"status":  status,
				"request": sanitizeMCPPermissionRequest(request),
			})
		}
	}
	return map[string]any{"permissions": permissions}
}
