package server

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/agent/activity"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

const mcpTopLevelCreateGuidance = "Creation acknowledged. Observe completion using get_agent_status/get_agent_activity or SDK/RPC subscriptions and wait APIs."
const mcpTopLevelPromptGuidance = "Dispatch acknowledged. Observe completion using get_agent_status/get_agent_activity or SDK/RPC subscriptions and wait APIs."

func mcpParseRequiredProviderModel(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	slash := strings.Index(trimmed, "/")
	if slash <= 0 || slash >= len(trimmed)-1 {
		return "", "", errors.New("provider must use the <provider>/<model> format")
	}
	provider := strings.TrimSpace(trimmed[:slash])
	model := strings.TrimSpace(trimmed[slash+1:])
	if provider == "" || model == "" {
		return "", "", errors.New("provider must use the <provider>/<model> format")
	}
	return provider, model, nil
}

func (r *mcpServerRuntime) mcpResolveAgentID(requested string) (string, *store.AgentRecord, error) {
	want := strings.TrimSpace(requested)
	if want == "" {
		return "", nil, errors.New("agentId is required")
	}
	records, err := r.s.store.ListAgents()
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

func mcpMapStringAny(value any) map[string]any {
	switch typed := value.(type) {
	case map[string]any:
		return typed
	case nil:
		return nil
	}
	round := mcpJSONRoundTrip(value)
	out, _ := round.(map[string]any)
	return out
}

func mcpNormalizeAgentSnapshot(raw any) (map[string]any, error) {
	snap := mcpMapStringAny(mcpJSONRoundTrip(raw))
	if snap == nil {
		return nil, errors.New("Agent snapshot is missing")
	}
	if v, _ := snap["status"].(string); strings.TrimSpace(v) == "" {
		snap["status"] = "closed"
	}
	for _, key := range []string{"model", "lastUserMessageAt", "currentModeId", "persistence", "title"} {
		if _, ok := snap[key]; !ok {
			snap[key] = nil
		}
	}
	caps := mcpMapStringAny(snap["capabilities"])
	if caps == nil {
		caps = map[string]any{}
	}
	for _, key := range []string{
		"supportsStreaming", "supportsSessionPersistence", "supportsDynamicModes",
		"supportsMcpServers", "supportsReasoningStream", "supportsToolInvocations",
	} {
		if _, ok := caps[key]; !ok {
			caps[key] = false
		}
	}
	snap["capabilities"] = caps
	if modes, ok := snap["availableModes"].([]any); !ok || modes == nil {
		snap["availableModes"] = []any{}
	}
	if perms, ok := snap["pendingPermissions"].([]any); !ok || perms == nil {
		snap["pendingPermissions"] = []any{}
	}
	if labels, ok := snap["labels"].(map[string]any); !ok || labels == nil {
		snap["labels"] = map[string]any{}
	}
	for _, key := range []string{
		"features", "options", "controls", "backgroundWork", "localWaitingOn",
		"nextTurnPending", "lastSettledTurnId", "runtimeInfo", "usageScopeKey",
		"lastUsage", "sessionMetrics", "lastError", "metadata", "providerUnavailable",
		"internal", "background",
	} {
		if value, ok := snap[key]; ok && value == nil {
			delete(snap, key)
		}
	}
	return snap, nil
}

func (r *mcpServerRuntime) mcpAgentSnapshotFromID(agentID string) (map[string]any, error) {
	payload := r.s.getAgentPayload(agentID)
	if payload == nil {
		return nil, fmt.Errorf("Agent %s not found", agentID)
	}
	return mcpNormalizeAgentSnapshot(payload)
}

func mcpAgentSnapshotStatus(snap map[string]any) string {
	status, _ := snap["status"].(string)
	if status == "" {
		return "closed"
	}
	return status
}

func (r *mcpServerRuntime) mcpCheckHostServerID(input map[string]any) error {
	serverID := strings.TrimSpace(mcpStringField(input, "serverId"))
	if serverID == "" || serverID == r.s.serverID {
		return nil
	}
	return errors.New("Remote host forwarding is not supported by MCP tools; connect to that host separately")
}

func (r *mcpServerRuntime) mcpCallerAgentRecord(ctx context.Context) *store.AgentRecord {
	callerID := mcpCallerAgentIDFromContext(ctx)
	if callerID == "" {
		return nil
	}
	rec, err := r.s.store.GetAgent(callerID)
	if err != nil || rec == nil || rec.ID == "" || rec.ArchivedAt != nil {
		return nil
	}
	return rec
}

func (r *mcpServerRuntime) mcpResolveWorkspaceID(ctx context.Context, input map[string]any) (string, error) {
	if workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId")); workspaceID != "" {
		return workspaceID, nil
	}
	if caller := r.mcpCallerAgentRecord(ctx); caller != nil {
		if workspaceID := strings.TrimSpace(caller.WorkspaceID); workspaceID != "" {
			return workspaceID, nil
		}
	}
	return "", errors.New("workspaceId is required outside an agent-scoped session")
}

func (r *mcpServerRuntime) mcpResolveCwd(ctx context.Context, input map[string]any) (string, error) {
	if cwd := strings.TrimSpace(mcpStringField(input, "cwd")); cwd != "" {
		return cwd, nil
	}
	if caller := r.mcpCallerAgentRecord(ctx); caller != nil {
		if cwd := strings.TrimSpace(caller.Cwd); cwd != "" {
			return cwd, nil
		}
	}
	return "", errors.New("cwd is required outside an agent-scoped session")
}

func (r *mcpServerRuntime) mcpCreateAgent(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckHostServerID(input); err != nil {
		return nil, err
	}
	title := strings.TrimSpace(mcpStringField(input, "title"))
	if title == "" {
		return nil, errors.New("Title is required")
	}
	if utf8.RuneCountInString(title) > 60 {
		return nil, errors.New("Title must be 60 characters or fewer")
	}
	initialPrompt := strings.TrimSpace(mcpStringField(input, "initialPrompt"))
	if initialPrompt == "" {
		return nil, errors.New("initialPrompt is required")
	}
	provider, model, err := mcpParseRequiredProviderModel(mcpStringField(input, "provider"))
	if err != nil {
		return nil, err
	}
	config := map[string]any{
		"provider": provider,
		"model":    model,
		"title":    title,
	}
	if settings := mcpMapStringAny(input["settings"]); settings != nil {
		if value, present := settings["modeId"]; present {
			if modeID, ok := value.(string); ok && strings.TrimSpace(modeID) != "" {
				config["modeId"] = strings.TrimSpace(modeID)
			}
		}
		if value, present := settings["thinkingOptionId"]; present {
			if thinking, ok := value.(string); ok && strings.TrimSpace(thinking) != "" {
				config["thinkingOptionId"] = strings.TrimSpace(thinking)
			} else if ok {
				config["thinkingOptionId"] = thinking
			}
		}
		if features := mcpMapStringAny(settings["features"]); features != nil {
			config["featureValues"] = features
		}
		if raw, present := settings["systemPrompt"]; present {
			if prompt, ok := raw.(string); ok {
				if trimmed := strings.TrimSpace(prompt); trimmed != "" {
					config["systemPrompt"] = trimmed
				}
			}
		}
	}
	callerID := mcpCallerAgentIDFromContext(ctx)
	detached := false
	if value, present := input["detached"]; present {
		flag, ok := value.(bool)
		if !ok {
			return nil, errors.New("detached must be a boolean")
		}
		detached = flag
	}
	if detached && callerID == "" {
		return nil, errors.New("detached is only valid in an agent-scoped session")
	}
	if value, present := input["subscribe"]; present {
		flag, ok := value.(bool)
		if !ok {
			return nil, errors.New("subscribe must be a boolean")
		}
		if flag {
			return nil, errors.New("Durable subscriptions are not supported by this endpoint; omit subscribe or pass false")
		}
	}
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		if caller := r.mcpCallerAgentRecord(ctx); caller != nil {
			workspaceID = strings.TrimSpace(caller.WorkspaceID)
		} else {
			created, createErr := r.mcpCreateWorkspace(ctx, map[string]any{"isolation": "managed"})
			if createErr != nil {
				return nil, createErr
			}
			workspaceID, _ = created["workspaceId"].(string)
		}
	}
	message := map[string]any{
		"initialPrompt": initialPrompt,
		"config":        config,
	}
	if callerID != "" && !detached {
		message["callerAgentId"] = callerID
	}
	if workspaceID != "" {
		message["workspaceId"] = workspaceID
	}
	if labels := mcpMapStringAny(input["labels"]); labels != nil {
		message["labels"] = labels
	}
	if background, present := input["background"].(bool); present {
		message["background"] = background
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	payload, err := r.invokeRPCWithOptions(timeoutCtx, permissions, "create_agent_request", message, nil, mcpRPCOptions{detachContext: true})
	if err != nil {
		return nil, err
	}
	snap, err := mcpNormalizeAgentSnapshot(payload["agent"])
	if err != nil {
		return nil, err
	}
	agentID, _ := snap["id"].(string)
	providerValue, _ := snap["provider"].(string)
	out := map[string]any{
		"agentId":        agentID,
		"type":           providerValue,
		"status":         mcpAgentSnapshotStatus(snap),
		"cwd":            mcpStringField(snap, "cwd"),
		"currentModeId":  snap["currentModeId"],
		"availableModes": snap["availableModes"],
		"detached":       detached,
		"subscribed":     false,
		"guidance":       mcpTopLevelCreateGuidance,
	}
	if workspaceID, _ := snap["workspaceId"].(string); strings.TrimSpace(workspaceID) != "" {
		out["workspaceId"] = workspaceID
	}
	return out, nil
}

func (r *mcpServerRuntime) mcpSendAgentPrompt(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckHostServerID(input); err != nil {
		return nil, err
	}
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	prompt, ok := input["prompt"].(string)
	if !ok {
		return nil, errors.New("prompt is required")
	}
	if sessionMode, present := input["sessionMode"]; present {
		modeID, _ := sessionMode.(string)
		modeID = strings.TrimSpace(modeID)
		if modeID != "" {
			modePayload, modeErr := r.invokeRPC(ctx, permissions, "set_agent_mode_request", map[string]any{
				"agentId": agentID,
				"modeId":  modeID,
			}, nil)
			if modeErr != nil {
				return nil, modeErr
			}
			if accepted, ok := modePayload["accepted"].(bool); ok && !accepted {
				if message := mcpPayloadError(modePayload); message != "" {
					return nil, errors.New(message)
				}
				return nil, errors.New("Failed to set agent mode")
			}
		}
	}
	behavior, _ := input["activeTurnBehavior"].(string)
	behavior = strings.ToLower(strings.TrimSpace(behavior))
	sendBehavior := "interrupt"
	switch behavior {
	case "", "interrupt":
		sendBehavior = "interrupt"
	case "steer":
		sendBehavior = "steer"
	case "queue":
		return nil, errors.New("activeTurnBehavior \"queue\" is not supported: this daemon has no follow-up prompt queue. Use interrupt or steer explicitly.")
	default:
		return nil, fmt.Errorf("Unsupported activeTurnBehavior %q; use interrupt or steer", behavior)
	}
	messageID := newMessageID()
	message := map[string]any{
		"agentId":            agentID,
		"text":               prompt,
		"messageId":          messageID,
		"activeTurnBehavior": sendBehavior,
	}
	payload, err := r.invokeRPCWithOptions(ctx, permissions, "send_agent_message_request", message, nil, mcpRPCOptions{detachContext: true})
	if err != nil {
		return nil, err
	}
	if accepted, ok := payload["accepted"].(bool); ok && !accepted {
		if problem := mcpPayloadError(payload); problem != "" {
			return nil, errors.New(problem)
		}
		return nil, errors.New("Message was not accepted")
	}
	status := "idle"
	if snap, snapErr := r.mcpAgentSnapshotFromID(agentID); snapErr == nil {
		status = mcpAgentSnapshotStatus(snap)
	}
	out := map[string]any{
		"success":    true,
		"status":     status,
		"subscribed": false,
		"guidance":   mcpTopLevelPromptGuidance,
	}
	if sendBehavior == "steer" {
		out["disposition"] = "steered"
	} else {
		out["disposition"] = "turn_started"
	}
	if behavior != "" {
		out["activeTurnBehavior"] = sendBehavior
	}
	return out, nil
}

func (r *mcpServerRuntime) mcpGetAgentStatus(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckHostServerID(input); err != nil {
		return nil, err
	}
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	payload, err := r.invokeRPC(ctx, permissions, "fetch_agent_request", map[string]any{"agentId": agentID}, nil)
	if err != nil {
		return nil, err
	}
	if payload["agent"] == nil {
		return nil, fmt.Errorf("Agent %s not found", agentID)
	}
	snap, err := mcpNormalizeAgentSnapshot(payload["agent"])
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"status":   mcpAgentSnapshotStatus(snap),
		"snapshot": snap,
	}, nil
}

func (r *mcpServerRuntime) mcpGetAgentActivity(input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckHostServerID(input); err != nil {
		return nil, err
	}
	agentID, rec, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	var rows []sdk.TimelineEntry
	currentRecord := *rec
	if rec.ArchivedAt != nil {
		if diskRows, ok := r.s.historyOnDisk(*rec); ok {
			rows = visibleTimelineEntries(diskRows)
		}
	} else {
		read, readErr := r.s.historyForRead(agentID)
		if readErr != nil {
			return nil, readErr
		}
		rows = read.rows
		currentRecord = read.record
	}
	limit, hasLimit := mcpIntField(input, "limit")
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

func mcpTimeMillis(value any) int64 {
	text, _ := value.(string)
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return 0
	}
	return parsed.UnixMilli()
}

func mcpAgentRecencyMillis(snap map[string]any) int64 {
	best := int64(0)
	for _, key := range []string{"updatedAt", "lastUserMessageAt", "attentionTimestamp", "archivedAt", "createdAt"} {
		if ts := mcpTimeMillis(snap[key]); ts > best {
			best = ts
		}
	}
	return best
}

var mcpAgentStatusOrder = map[string]int{
	"running":      0,
	"initializing": 1,
	"idle":         2,
	"error":        3,
	"closed":       4,
}

func mcpSearchRank(fields []string, query string) (int, bool) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return 0, true
	}
	best := 99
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
		if rank < best {
			best = rank
		}
	}
	if best == 99 {
		return 0, false
	}
	return best, true
}

func (r *mcpServerRuntime) mcpListAgents(input map[string]any) (map[string]any, error) {
	if err := r.mcpCheckHostServerID(input); err != nil {
		return nil, err
	}
	s := r.s
	query := strings.TrimSpace(mcpStringField(input, "query"))
	workspaceFilter := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	cwdFilter := strings.TrimSpace(mcpStringField(input, "cwd"))
	includeArchived := mcpBoolField(input, "includeArchived")
	includeBackground := mcpBoolField(input, "includeBackground")
	statusSet := map[string]struct{}{}
	if raw, ok := input["statuses"].([]any); ok {
		for _, item := range raw {
			if value, ok := item.(string); ok {
				statusSet[value] = struct{}{}
			}
		}
	}
	labelFilters := map[string]string{}
	if labels := mcpMapStringAny(input["labels"]); labels != nil {
		for key, raw := range labels {
			if value, ok := raw.(string); ok {
				labelFilters[key] = value
			}
		}
	}
	limit := 20
	if value, ok := mcpIntField(input, "limit"); ok && value > 0 {
		limit = value
	}
	if limit > 100 {
		limit = 100
	}
	workspaces, _ := s.store.ListWorkspaces()
	wsByID := make(map[string]store.WorkspaceRecord, len(workspaces))
	for _, ws := range workspaces {
		wsByID[ws.WorkspaceID] = ws
	}
	projects, _ := s.store.ListProjects()
	prjByID := make(map[string]store.ProjectRecord, len(projects))
	for _, prj := range projects {
		prjByID[prj.ProjectID] = prj
	}
	records, err := s.store.ListAgents()
	if err != nil {
		return nil, err
	}
	type row struct {
		item      map[string]any
		rank      int
		recency   int64
		status    string
		attention bool
		id        string
	}
	matched := make([]row, 0, len(records))
	for _, rec := range records {
		if rec.Internal || isClientHiddenAgent(rec) {
			continue
		}
		if !includeArchived && rec.ArchivedAt != nil {
			continue
		}
		if workspaceFilter != "" && rec.WorkspaceID != workspaceFilter {
			continue
		}
		ws, hasWS := wsByID[rec.WorkspaceID]
		if !includeBackground && (rec.Background || (hasWS && ws.Background)) {
			continue
		}
		if cwdFilter != "" && !mcpPathMatchesFilter(cwdFilter, rec.Cwd) {
			continue
		}
		if len(labelFilters) > 0 {
			matches := true
			for key, expected := range labelFilters {
				if rec.Labels[key] != expected {
					matches = false
					break
				}
			}
			if !matches {
				continue
			}
		}
		rawSnap := s.buildAgentSnapshotPayload(rec)
		snap, snapErr := mcpNormalizeAgentSnapshot(rawSnap)
		if snapErr != nil {
			continue
		}
		status := mcpAgentSnapshotStatus(snap)
		if len(statusSet) > 0 {
			if _, ok := statusSet[status]; !ok {
				continue
			}
		}
		title, _ := snap["title"].(string)
		providerID, _ := snap["provider"].(string)
		modelID, _ := snap["model"].(string)
		providerValue := providerID
		if strings.TrimSpace(modelID) != "" {
			providerValue = providerID + "/" + strings.TrimSpace(modelID)
		}
		wsName := ""
		if hasWS {
			if ws.Title != nil && strings.TrimSpace(*ws.Title) != "" {
				wsName = strings.TrimSpace(*ws.Title)
			} else {
				wsName = ws.DisplayName
			}
		}
		branch := ""
		if hasWS && ws.Branch != nil {
			branch = *ws.Branch
		}
		projectName := ""
		if hasWS {
			if prj, ok := prjByID[ws.ProjectID]; ok {
				projectName = mcpProjectDisplayName(prj)
			}
		}
		searchFields := []string{
			title, rec.ID, rec.Cwd, wsName, branch, projectName, providerValue,
		}
		rank, keeps := mcpSearchRank(searchFields, query)
		if !keeps {
			continue
		}
		item := map[string]any{
			"agentId":   rec.ID,
			"title":     title,
			"status":    status,
			"provider":  providerValue,
			"cwd":       rec.Cwd,
			"updatedAt": mcpStringField(snap, "updatedAt"),
		}
		if strings.TrimSpace(rec.WorkspaceID) != "" {
			item["workspaceId"] = rec.WorkspaceID
		}
		if rec.Background || (hasWS && ws.Background) {
			item["background"] = true
		}
		attention, _ := snap["requiresAttention"].(bool)
		if attention {
			item["requiresAttention"] = true
		}
		if reason, _ := snap["attentionReason"].(string); strings.TrimSpace(reason) != "" {
			item["attentionReason"] = reason
		}
		if rec.ArchivedAt != nil && strings.TrimSpace(*rec.ArchivedAt) != "" {
			item["archivedAt"] = strings.TrimSpace(*rec.ArchivedAt)
		}
		visibleLabels := map[string]any{}
		if labels, ok := snap["labels"].(map[string]any); ok {
			for key, value := range labels {
				if strings.HasPrefix(key, store.OpenAgentTabLabelPrefix) {
					continue
				}
				if text, ok := value.(string); ok {
					visibleLabels[key] = text
				}
			}
		}
		if len(visibleLabels) > 0 {
			item["labels"] = visibleLabels
		}
		matched = append(matched, row{
			item:      item,
			rank:      rank,
			recency:   mcpAgentRecencyMillis(snap),
			status:    status,
			attention: attention,
			id:        rec.ID,
		})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		left, right := matched[i], matched[j]
		if query != "" {
			if left.rank != right.rank {
				return left.rank < right.rank
			}
			if left.recency != right.recency {
				return left.recency > right.recency
			}
			return left.id < right.id
		}
		if left.attention != right.attention {
			return left.attention
		}
		leftOrder := mcpAgentStatusOrder[left.status]
		rightOrder := mcpAgentStatusOrder[right.status]
		if leftOrder != rightOrder {
			return leftOrder < rightOrder
		}
		if left.recency != right.recency {
			return left.recency > right.recency
		}
		return left.id < right.id
	})
	total := len(matched)
	hasMore := total > limit
	agents := make([]any, 0, min(total, limit))
	for i := 0; i < total && i < limit; i++ {
		agents = append(agents, matched[i].item)
	}
	return map[string]any{
		"agents":     agents,
		"totalCount": total,
		"hasMore":    hasMore,
	}, nil
}

func (r *mcpServerRuntime) mcpCancelAgent(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	status := "idle"
	if snap, snapErr := r.mcpAgentSnapshotFromID(agentID); snapErr == nil {
		status = mcpAgentSnapshotStatus(snap)
	}
	if status != "running" {
		return map[string]any{"success": false}, nil
	}
	payload, err := r.invokeRPC(ctx, permissions, "cancel_agent_request", map[string]any{"agentId": agentID}, nil)
	if err != nil {
		return nil, err
	}
	if problem := mcpPayloadError(payload); problem != "" {
		return nil, errors.New(problem)
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpArchiveAgent(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if _, err := r.invokeRPC(timeoutCtx, permissions, "archive_agent_request", map[string]any{"agentId": agentID}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpKillAgent(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	if _, err := r.invokeRPC(ctx, permissions, "delete_agent_request", map[string]any{"agentId": agentID}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpUpdateAgent(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	nameValue, hasName := input["name"]
	_, hasLabels := input["labels"]
	settings := mcpMapStringAny(input["settings"])
	if settings != nil {
		config := map[string]any{}
		clearModel := false
		clearThinking := false
		if raw, present := settings["model"]; present {
			if raw == nil {
				clearModel = true
			} else if model, ok := raw.(string); ok {
				config["modelId"] = model
			}
		}
		if raw, present := settings["modeId"]; present {
			if modeID, ok := raw.(string); ok {
				config["modeId"] = modeID
			}
		}
		if raw, present := settings["thinkingOptionId"]; present {
			if raw == nil {
				clearThinking = true
			} else if thinking, ok := raw.(string); ok {
				config["thinkingOptionId"] = thinking
			}
		}
		if features := mcpMapStringAny(settings["features"]); features != nil {
			config["featureValues"] = features
		}
		if len(config) > 0 {
			applied, applyErr := r.invokeRPC(ctx, permissions, "agent.config.apply.request", map[string]any{
				"agentId": agentID,
				"config":  config,
			}, nil)
			if applyErr != nil {
				return nil, applyErr
			}
			if accepted, ok := applied["accepted"].(bool); ok && !accepted {
				if problem := mcpPayloadError(applied); problem != "" {
					return nil, errors.New(problem)
				}
				return nil, errors.New("Failed to update agent settings")
			}
		}
		if clearModel {
			cleared, clearErr := r.invokeRPC(ctx, permissions, "set_agent_model_request", map[string]any{
				"agentId": agentID,
				"modelId": nil,
			}, nil)
			if clearErr != nil {
				return nil, clearErr
			}
			if accepted, ok := cleared["accepted"].(bool); ok && !accepted {
				if problem := mcpPayloadError(cleared); problem != "" {
					return nil, errors.New(problem)
				}
				return nil, errors.New("Failed to clear agent model")
			}
		}
		if clearThinking {
			cleared, clearErr := r.invokeRPC(ctx, permissions, "set_agent_thinking_request", map[string]any{
				"agentId":          agentID,
				"thinkingOptionId": nil,
			}, nil)
			if clearErr != nil {
				return nil, clearErr
			}
			if accepted, ok := cleared["accepted"].(bool); ok && !accepted {
				if problem := mcpPayloadError(cleared); problem != "" {
					return nil, errors.New(problem)
				}
				return nil, errors.New("Failed to clear agent thinking option")
			}
		}
	}
	update := map[string]any{"agentId": agentID}
	changed := false
	if hasName {
		if name, ok := nameValue.(string); ok {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				update["name"] = trimmed
				changed = true
			}
		}
	}
	if hasLabels {
		if labels := mcpMapStringAny(input["labels"]); labels != nil && len(labels) > 0 {
			update["labels"] = labels
			changed = true
		}
	}
	if changed {
		if _, err := r.invokeRPC(ctx, permissions, "update_agent_request", update, nil); err != nil {
			return nil, err
		}
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpSetAgentMode(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	modeID, _ := input["modeId"].(string)
	payload, err := r.invokeRPC(ctx, permissions, "set_agent_mode_request", map[string]any{
		"agentId": agentID,
		"modeId":  modeID,
	}, nil)
	if err != nil {
		return nil, err
	}
	if accepted, ok := payload["accepted"].(bool); ok && !accepted {
		if problem := mcpPayloadError(payload); problem != "" {
			return nil, errors.New(problem)
		}
		return nil, errors.New("Failed to set agent mode")
	}
	return map[string]any{"success": true, "newMode": modeID}, nil
}

func (r *mcpServerRuntime) mcpRespondToPermission(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	requestID, _ := input["requestId"].(string)
	if strings.TrimSpace(requestID) == "" {
		return nil, errors.New("requestId is required")
	}
	response := mcpMapStringAny(input["response"])
	if response == nil {
		return nil, errors.New("response is required")
	}
	behavior, _ := response["behavior"].(string)
	if behavior != "allow" && behavior != "deny" {
		return nil, errors.New("Invalid permission response")
	}
	message := map[string]any{
		"agentId":   agentID,
		"requestId": requestID,
		"response":  response,
	}
	timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if _, err := r.invokeRPCWithOptions(timeoutCtx, permissions, "agent.permission.respond.request", message, nil, mcpRPCOptions{
		noResponse:        true,
		preserveRequestID: true,
	}); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}
