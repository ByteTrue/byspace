package daemon

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

type sessionTool struct {
	description        string
	required, optional []string
}

var sessionTools = map[string]sessionTool{
	"speak":                    {"Speak a brief reply to the current voice session.", []string{"text"}, nil},
	"create_heartbeat":         {"Schedule a temporary prompt on this agent after approval.", []string{"cron", "prompt"}, []string{"name", "timezone", "maxRuns", "expiresIn"}},
	"delete_heartbeat":         {"Delete a heartbeat on this agent.", []string{"id"}, nil},
	"create_schedule":          {"Schedule a new read-only session in this local project after approval.", []string{"cron", "prompt"}, []string{"name", "timezone", "maxRuns", "expiresIn", "provider", "cwd", "isolation", "archiveOnFinish"}},
	"update_schedule":          {"Update a schedule in this project.", []string{"id"}, []string{"cron", "prompt", "name", "timezone", "maxRuns", "expiresIn", "clearExpires", "provider", "model", "cwd", "archiveOnFinish"}},
	"list_schedules":           {"List schedules in this project.", nil, nil},
	"inspect_schedule":         {"Inspect a schedule.", []string{"id"}, nil},
	"pause_schedule":           {"Pause a schedule.", []string{"id"}, nil},
	"resume_schedule":          {"Resume a schedule.", []string{"id"}, nil},
	"delete_schedule":          {"Delete a schedule.", []string{"id"}, nil},
	"schedule_logs":            {"Read schedule logs.", []string{"id"}, nil},
	"run_schedule_once":        {"Run an approved schedule now.", []string{"id"}, nil},
	"browser_snapshot":         {"List opt-in test controls on one visible workspace test tab.", nil, []string{"browserId"}},
	"browser_screenshot":       {"Request a visible test-page screenshot from the local user.", nil, []string{"browserId"}},
	"browser_fill":             {"Fill one marked text input on a visible test page.", []string{"ref", "value"}, []string{"browserId"}},
	"browser_upload":           {"Ask the local user to select a test file in the visible page.", []string{"ref"}, []string{"browserId"}},
	"list_workspaces":          {"Find workspaces on this host. Optional cwd includes the directory and its descendants.", nil, []string{"query", "projectId", "cwd", "limit", "includeBackground"}},
	"list_agents":              {"Find existing agents on this host.", nil, []string{"query", "workspaceId", "limit", "includeBackground", "includeArchived"}},
	"list_hosts":               {"List registered destinations for approved delegation.", nil, nil},
	"list_providers":           {"List configured providers, modes and local availability.", nil, nil},
	"list_models":              {"List configured or already discovered models without launching a provider.", []string{"provider"}, nil},
	"list_profiles":            {"List configured launch profiles and their notes.", nil, nil},
	"create_agent":             {"Delegate to a read-only agent in this or another approved workspace. Use provider/model.", []string{"provider", "initialPrompt"}, []string{"serverId", "workspaceId", "title", "settings", "detached", "subscribe", "background"}},
	"archive_agent":            {"Soft-delete a finished read-only child in this workspace after approval.", []string{"agentId"}, nil},
	"get_agent_status":         {"Inspect a local or delegated agent.", []string{"agentId"}, []string{"serverId"}},
	"get_agent_activity":       {"Read recent timeline activity for a local agent. Defaults to the latest 200 entries.", []string{"agentId"}, []string{"limit"}},
	"respond_to_permission":    {"Propose a one-time answer to a pending request from a local child agent. Requires user approval.", []string{"agentId", "requestId", "response"}, nil},
	"subscribe_agent":          {"Watch a local or delegated agent until unsubscribed.", []string{"agentId"}, []string{"serverId"}},
	"unsubscribe_agent":        {"Stop watching an agent.", []string{"agentId"}, []string{"serverId"}},
	"list_agent_subscriptions": {"List this agent's subscriptions.", nil, nil},
	"send_agent_prompt":        {"Send a prompt to an idle delegated agent with serverId or a local read-only agent.", []string{"agentId", "prompt"}, []string{"serverId", "activeTurnBehavior"}},
}

func toolArgument(name, key string) result {
	switch key {
	case "maxRuns":
		return result{"type": "integer", "minimum": 1}
	case "limit":
		if name == "get_agent_activity" {
			return result{"type": "integer", "minimum": 1}
		}
		return result{"type": "integer", "minimum": 1, "maximum": 100}
	case "archiveOnFinish", "clearExpires", "subscribe", "background", "detached", "includeBackground", "includeArchived":
		return result{"type": "boolean"}
	case "settings":
		return result{"type": "object", "properties": result{"modeId": result{"type": "string", "enum": []string{"read-only"}}, "systemPrompt": result{"type": "string"}, "thinkingOptionId": result{"type": "string"}}, "additionalProperties": false}
	case "response":
		return result{"type": "object", "required": []string{"behavior"}, "properties": result{
			"behavior": result{"type": "string", "enum": []string{"allow", "deny"}},
			"message":  result{"type": "string"}, "interrupt": result{"type": "boolean"},
			"updatedInput": result{"type": "object"}, "selectedActionId": result{"type": "string"},
		}, "additionalProperties": false}
	default:
		return result{"type": "string", "minLength": 1}
	}
}
func (t sessionTool) schema(name string) result {
	props := result{}
	for _, key := range append(slices.Clone(t.required), t.optional...) {
		props[key] = toolArgument(name, key)
	}
	return result{"type": "object", "properties": props, "required": append([]string{}, t.required...), "additionalProperties": false}
}
func (t sessionTool) valid(name string, args result) bool {
	if args == nil {
		return false
	}
	for _, k := range t.required {
		if k == "response" && object(args[k]) != nil {
			continue
		}
		if strings.TrimSpace(str(args[k])) == "" {
			return false
		}
	}
	for k, v := range args {
		if !slices.Contains(t.required, k) && !slices.Contains(t.optional, k) {
			return false
		}
		spec := toolArgument(name, k)
		switch spec["type"] {
		case "integer":
			n, ok := v.(float64)
			maximum, _ := spec["maximum"].(int)
			if !ok || n < 1 || maximum > 0 && n > float64(maximum) || n != float64(int(n)) {
				return false
			}
		case "string":
			if str(v) == "" || len(str(v)) > 64000 {
				return false
			}
		case "boolean":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "object":
			if object(v) == nil {
				return false
			}
			if k == "response" {
				if !validChildAnswer(object(v)) {
					return false
				}
				continue
			}
			for field, x := range object(v) {
				if str(x) == "" || object(spec["properties"])[field] == nil {
					return false
				}
			}
		}
	}
	return true
}
func (a *access) sessionToolProvider(id string) string {
	if a.codexInstance(id) {
		return "codex"
	}
	if t, _, ok := a.resolveTool(id); ok && (t.id == "pi" || t.id == "omp" || t.id == "claude" || t.id == "opencode") {
		return t.id
	}
	return ""
}
func (r *agentRun) permitsTool(name string) bool {
	if r.delegated {
		return false
	}
	a := r.a
	active := a.data.account(r.owner.ID)
	base := a.sessionToolProvider(str(r.agent["provider"]))
	if base == "" || active == nil || r.disposed || r.agent["archivedAt"] != nil || !a.activeWorkspace(r.agent) {
		return false
	}
	for _, permission := range []string{"daemon.read", "workspace.read", "workspace.write"} {
		if !active.can(permission) || !r.owner.can(permission) {
			return false
		}
	}
	if name == "speak" || r.voice != nil {
		return name == "speak" && r.voice != nil && r.voice.active()
	}
	tool := object(a.clientSettings["tools"])
	group := "orchestration"
	if scheduleOps[name] != "" {
		group = "schedules"
		if !active.can("automation.manage") || !r.owner.can("automation.manage") || !strings.HasSuffix(name, "heartbeat") && (!active.can("workspace.manage") || !r.owner.can("workspace.manage")) {
			return false
		}
	} else if strings.HasPrefix(name, "browser_") {
		group = "browser"
	}
	if tool["enabled"] != true || object(tool["groups"])[group] != true {
		return false
	}
	for _, id := range []string{base, str(r.agent["provider"])} {
		v, ok := a.relay.live.Value("agents.providers." + id + ".byspaceTools")
		if !ok {
			continue
		}
		policy := object(v)
		if policy == nil {
			return false
		}
		if val, set := policy["enabled"]; set && val != true {
			return false
		}
		if raw, set := policy["disabledTools"]; set {
			if array(raw) == nil {
				return false
			}
			for _, n := range array(raw) {
				if str(n) == "" || n == name {
					return false
				}
			}
		}
	}
	_, exists := sessionTools[name]
	return exists
}
func (r *agentRun) launchOptions() result {
	params := result{}
	var instructions []string
	if profile := strings.TrimSpace(r.systemPrompt); profile != "" {
		instructions = append(instructions, profile)
	}
	if r.a.clientSettings["defaultSystemPrompt"] == true {
		instructions = append(instructions, "You are working in BySpace. Respect workspace boundaries and obtain approval before delegation.")
	}
	if host := strings.TrimSpace(str(r.a.clientSettings["appendSystemPrompt"])); host != "" {
		instructions = append(instructions, host)
	}
	for _, n := range r.a.skillStatus()["installed"].([]string) {
		if strings.HasPrefix(r.text, "/"+n+" ") || r.text == "/"+n || strings.Contains(r.text, "$"+n+" ") {
			instructions = append(instructions, skillInstructions[n])
		}
	}
	if len(instructions) > 0 {
		params["developerInstructions"] = strings.Join(instructions, "\n\n")
	}
	r.allowed = map[string]bool{}
	tools := []result{}
	for _, name := range slices.Sorted(maps.Keys(sessionTools)) {
		t := sessionTools[name]
		if r.permitsTool(name) {
			r.allowed[name] = true
			tools = append(tools, result{"type": "function", "name": name, "description": t.description, "inputSchema": t.schema(name)})
		}
	}
	if len(tools) > 0 && (r.agent["persistence"] == nil || r.voice != nil || !r.a.codexInstance(str(r.agent["provider"]))) {
		params["dynamicTools"] = tools
	}
	return params
}
func (r *agentRun) toolReply(m codexMessage, out result, reason string) bool {
	if reason != "" {
		out = result{"error": reason}
	}
	data, _ := json.Marshal(out)
	return r.writeResult(m.ID, result{"success": reason == "", "contentItems": []result{{"type": "inputText", "text": string(data)}}})
}
