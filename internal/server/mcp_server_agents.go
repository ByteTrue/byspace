package server

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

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
	return r.s.queries().resolveAgentID(requested)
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
	payload, err := r.s.queries().agentPayload(agentID)
	if err != nil {
		return nil, err
	}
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
	rec, err := r.s.queries().agentRecord(callerID)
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
	config := createAgentConfig{
		launchSelection: launchSelection{Provider: &provider, Model: &model},
		Title:           &title,
	}
	if settings := mcpMapStringAny(input["settings"]); settings != nil {
		if value, present := settings["modeId"]; present {
			if modeID, ok := value.(string); ok && strings.TrimSpace(modeID) != "" {
				trimmed := strings.TrimSpace(modeID)
				config.ModeID = &trimmed
			}
		}
		if value, present := settings["thinkingOptionId"]; present {
			if thinking, ok := value.(string); ok && strings.TrimSpace(thinking) != "" {
				trimmed := strings.TrimSpace(thinking)
				config.ThinkingOptionID = &trimmed
			} else if ok {
				raw := thinking
				config.ThinkingOptionID = &raw
			}
		}
		if features := mcpMapStringAny(settings["features"]); features != nil {
			config.FeatureValues = features
		}
		if raw, present := settings["systemPrompt"]; present {
			if prompt, ok := raw.(string); ok {
				if trimmed := strings.TrimSpace(prompt); trimmed != "" {
					config.SystemPrompt = &trimmed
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
	subscribed := callerID != "" && !detached
	if value, present := input["subscribe"]; present {
		flag, ok := value.(bool)
		if !ok {
			return nil, errors.New("subscribe must be a boolean")
		}
		subscribed = flag
		if flag && callerID == "" {
			return nil, errors.New("Subscriptions are not supported outside an agent-scoped session")
		}
	}
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if workspaceID == "" {
		if caller := r.mcpCallerAgentRecord(ctx); caller != nil {
			workspaceID = strings.TrimSpace(caller.WorkspaceID)
		} else {
			created, createErr := r.s.commands().createWorkspace(ctx, workspaceCreateInput{Isolation: "managed"})
			if createErr != nil {
				return nil, createErr
			}
			workspaceID = created.Workspace.WorkspaceID
		}
	}
	request := createAgentRequest{
		InitialPrompt: &initialPrompt,
		Config:        config,
		WorkspaceID:   workspaceID,
	}
	if callerID != "" && (subscribed || !detached) {
		if _, _, _, err := r.s.subscriptionCaller(ctx, "agent.subscription.update.request"); err != nil {
			return nil, err
		}
		request.mcpSubscribe = &subscribed
	}
	if callerID != "" && !detached {
		request.CallerAgentID = callerID
	}
	if labels := mcpMapStringAny(input["labels"]); labels != nil {
		converted := make(map[string]string, len(labels))
		for key, value := range labels {
			if text, ok := value.(string); ok {
				if key != ParentAgentIDLabel {
					converted[key] = text
				}
			}
		}
		request.Labels = converted
	}
	if background, present := input["background"].(bool); present {
		request.Background = &background
	}
	result, err := r.s.commands().createAgent(ctx, request)
	if err != nil {
		return nil, err
	}
	snap, err := mcpNormalizeAgentSnapshot(r.s.buildAgentSnapshotPayload(result.Snapshot))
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
		"subscribed":     subscribed,
		"guidance":       mcpTopLevelCreateGuidance,
	}
	if subscribed {
		out["guidance"] = subscriptionGuidance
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
			accepted, _, modeErr := r.s.commands().setAgentMode(ctx, "", agentID, modeID)
			if modeErr != nil {
				return nil, modeErr
			}
			if !accepted {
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
	accepted, err := r.s.commands().sendAgentMessage(ctx, sendAgentMessageRequest{
		AgentID:            agentID,
		Text:               prompt,
		MessageID:          newMessageID(),
		ActiveTurnBehavior: sendBehavior,
	}, "")
	if err != nil {
		return nil, err
	}
	if !accepted {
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
	if mcpCallerAgentIDFromContext(ctx) != "" {
		if active, err := r.s.mcpSubscriptionChange(ctx, agentID, "get"); err == nil && active {
			out["subscribed"] = true
			out["guidance"] = subscriptionGuidance
		}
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
	result, err := r.s.queries().agentStatus(agentID)
	if err != nil {
		return nil, err
	}
	if result.Agent == nil {
		return nil, fmt.Errorf("Agent %s not found", agentID)
	}
	snap, err := mcpNormalizeAgentSnapshot(result.Agent)
	if err != nil {
		return nil, err
	}
	if graph, err := r.s.currentFinishGraph(); err == nil {
		count := graph.inspect(agentID, "").count
		snap["waitingOn"], snap["localWaitingOn"] = count, count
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
	limit, hasLimit := mcpIntField(input, "limit")
	return r.s.queries().agentActivity(agentID, *rec, limit, hasLimit)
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
	catalog, err := r.s.queries().agentCatalog()
	if err != nil {
		return nil, err
	}
	wsByID := catalog.WorkspaceByID
	prjByID := catalog.ProjectByID
	records := catalog.Agents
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
		rawSnap := r.s.buildAgentSnapshotPayload(rec)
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
	graph, _ := r.s.currentFinishGraph()
	for i := 0; i < total && i < limit; i++ {
		if graph != nil {
			if count := graph.inspect(matched[i].id, "").count; count > 0 {
				matched[i].item["waitingOn"] = count
			}
		}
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
	if _, err := r.s.commands().cancelAgent(ctx, agentID); err != nil {
		return nil, err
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
	if _, err := r.s.commands().archiveAgent(timeoutCtx, agentID, "mcp_"+randomHex(8)); err != nil {
		_, message := archiveRPCFailure(err)
		return nil, errors.New(message)
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpKillAgent(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID, _, err := r.mcpResolveAgentID(mcpStringField(input, "agentId"))
	if err != nil {
		return nil, err
	}
	if err := r.s.commands().deleteAgent(ctx, agentID); err != nil {
		_, message, _ := deleteRPCFailure(err)
		return nil, errors.New(message)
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
		config := agentControlConfig{}
		hasConfig := false
		clearModel := false
		clearThinking := false
		if raw, present := settings["model"]; present {
			if raw == nil {
				clearModel = true
			} else if model, ok := raw.(string); ok {
				config.ModelID = &model
				config.ModelRequested = true
				hasConfig = true
			}
		}
		if raw, present := settings["modeId"]; present {
			if modeID, ok := raw.(string); ok {
				config.ModeID = &modeID
				hasConfig = true
			}
		}
		if raw, present := settings["thinkingOptionId"]; present {
			if raw == nil {
				clearThinking = true
			} else if thinking, ok := raw.(string); ok {
				config.ThinkingOptionID = &thinking
				config.ThinkingRequested = true
				hasConfig = true
			}
		}
		if features := mcpMapStringAny(settings["features"]); features != nil {
			config.FeatureValues = features
			hasConfig = true
		}
		if hasConfig {
			accepted, applyErr := r.s.commands().applyAgentConfig(ctx, "", agentID, config)
			if applyErr != nil {
				return nil, applyErr
			}
			if !accepted {
				return nil, errors.New("Failed to update agent settings")
			}
		}
		if clearModel {
			accepted, clearErr := r.s.commands().setAgentModel(ctx, "", agentID, nil)
			if clearErr != nil {
				return nil, clearErr
			}
			if !accepted {
				return nil, errors.New("Failed to clear agent model")
			}
		}
		if clearThinking {
			accepted, _, clearErr := r.s.commands().setAgentThinking(ctx, "", agentID, nil)
			if clearErr != nil {
				return nil, clearErr
			}
			if !accepted {
				return nil, errors.New("Failed to clear agent thinking option")
			}
		}
	}
	update := agentUpdateInput{AgentID: agentID}
	changed := false
	if hasName {
		if name, ok := nameValue.(string); ok {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				update.Name = &trimmed
				changed = true
			}
		}
	}
	if hasLabels {
		if labels := mcpMapStringAny(input["labels"]); labels != nil && len(labels) > 0 {
			converted := make(map[string]string, len(labels))
			for key, value := range labels {
				if text, ok := value.(string); ok {
					converted[key] = text
				}
			}
			if len(converted) > 0 {
				update.Labels = converted
				changed = true
			}
		}
	}
	if changed {
		if err := r.s.commands().updateAgent(update); err != nil {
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
	accepted, _, modeErr := r.s.commands().setAgentMode(ctx, "", agentID, modeID)
	if modeErr != nil {
		return nil, modeErr
	}
	if !accepted {
		return nil, errors.New("Failed to set agent mode")
	}
	return map[string]any{"success": true, "newMode": modeID}, nil
}

func (r *mcpServerRuntime) mcpRespondToPermission(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	agentID := mcpStringField(input, "agentId")
	if agentID == "" {
		return nil, errors.New("agentId is required")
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
	resolved, rec, err := r.mcpResolveAgentID(agentID)
	if err != nil || rec == nil || !strings.HasPrefix(strings.ToLower(resolved), strings.ToLower(agentID)) {
		return nil, errors.New("Request is no longer pending")
	}
	agentID = resolved
	timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	caller, _ := ctx.Value(permissionCallerKey{}).(permissionCaller)
	if err := r.s.commands().respondPermission(timeoutCtx, agentID, requestID, response, caller); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}
