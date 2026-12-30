package daemon

import (
	"encoding/json"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// External tools cannot inherit an agent's working directory, approval or
// identity. Only expose the intersection of recorded and current targets.
func (g mcpGrant) externalTools() map[string]sessionTool {
	out := map[string]sessionTool{}
	if slices.Contains(g.Permissions, "daemon.read") {
		out["list_hosts"] = sessionTool{"Identify this host.", nil, nil}
		out["list_profiles"] = sessionTool{"List profile names and launch modes without prompts or private settings.", nil, nil}
		out["list_providers"] = sessionTool{"List available providers and modes.", nil, nil}
		out["list_models"] = sessionTool{"List cached provider models.", []string{"provider"}, nil}
		out["inspect_provider"] = sessionTool{"Inspect cached provider modes and models.", []string{"provider"}, nil}
	}
	if slices.Contains(g.Permissions, "workspace.read") && len(g.Workspaces) > 0 {
		out["list_workspaces"] = sessionTool{"List granted workspaces and their projects.", nil, []string{"projectId", "query", "limit", "includeBackground", "serverId"}}
		out["inspect_workspace"] = sessionTool{"Inspect an active granted workspace.", []string{"workspaceId"}, []string{"serverId"}}
		out["list_agents"] = sessionTool{"List session states in one granted workspace.", []string{"workspaceId"}, []string{"limit", "includeArchived", "includeBackground", "serverId"}}
		out["get_agent_status"] = sessionTool{"Read the lifecycle state of a session by full ID.", []string{"agentId"}, []string{"serverId"}}
		out["list_workspace_scripts"] = sessionTool{"List service names and lifecycle without commands or endpoints.", []string{"workspaceId"}, nil}
		out["list_terminals"] = sessionTool{"List terminal IDs in a granted working directory.", []string{"cwd"}, nil}
	}
	return out
}
func mcpFields(row result, keys ...string) result {
	out := result{}
	for _, k := range keys {
		if v, ok := row[k]; ok {
			out[k] = v
		}
	}
	return out
}
func (a *access) externalRead(g mcpGrant, name string, args result) result {
	if id := str(args["serverId"]); id != "" && id != a.serverID {
		return nil
	}
	switch name {
	case "list_hosts":
		label, _ := os.Hostname()
		return result{"self": result{"serverId": a.serverID, "label": label}, "hosts": []result{}}
	case "list_profiles":
		list := []result{}
		for _, v := range array(a.clientSettings["agentProfiles"]) {
			list = append(list, mcpFields(object(v), "id", "name", "provider", "modeId", "model", "thinkingOptionId"))
		}
		return result{"profiles": list}
	case "list_providers", "list_models", "inspect_provider":
		status := "ready"
		if _, err := exec.LookPath("codex"); err != nil {
			status = "unavailable"
		}
		entries := a.instanceEntries(result{"provider": "codex", "label": "Codex", "status": status, "modes": codexModes, "defaultModeId": "auto"}, a.sessions.models.entries, "")
		providers := []result{}
		for _, entry := range entries {
			row := mcpFields(entry, "provider", "label", "enabled", "status", "defaultModeId")
			row["available"] = entry["enabled"] == true && entry["status"] == "ready"
			for _, key := range []string{"modes", "models"} {
				items := []result{}
				rows, _ := entry[key].([]result)
				for _, item := range rows {
					items = append(items, mcpFields(item, "id", "label", "name", "model", "default"))
				}
				row[key] = items
			}
			if name != "list_providers" && args["provider"] == row["provider"] {
				if name == "list_models" {
					return mcpFields(row, "provider", "models")
				}
				return row
			}
			delete(row, "models")
			providers = append(providers, row)
		}
		if name == "list_providers" {
			return result{"providers": providers}
		}
		return nil
	}
	if name == "get_agent_status" {
		s, e := a.loadAgent(str(args["agentId"]))
		if e != nil || !slices.Contains(g.Workspaces, str(s["workspaceId"])) || !a.activeWorkspace(s) || s["archivedAt"] != nil {
			return nil
		}
		summary := mcpFields(s, "id", "workspaceId", "status", "provider", "model", "createdAt", "updatedAt", "background")
		summary["pendingPermissionCount"] = len(array(s["pendingPermissions"]))
		return result{"status": s["status"], "snapshot": summary}
	}
	list := []result{}
	limit := 20
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	for _, id := range g.Workspaces {
		if args["workspaceId"] != nil && args["workspaceId"] != id {
			continue
		}
		var raw []byte
		var w result
		if a.db.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NULL", id).Scan(&raw) != nil || json.Unmarshal(raw, &w) != nil || w["id"] != id {
			continue
		}
		switch name {
		case "list_workspaces", "inspect_workspace":
			row := mcpFields(w, "projectId", "name", "workspaceKind", "updatedAt", "background", "createdAt")
			row["workspaceId"] = id
			row["project"] = w["projectDisplayName"]
			if name == "inspect_workspace" {
				return result{"workspace": row}
			}
			if w["background"] == true && args["includeBackground"] != true || args["projectId"] != nil && args["projectId"] != row["projectId"] {
				continue
			}
			if !strings.Contains(normalizeSearch(id+" "+str(row["name"])+" "+str(row["project"])), normalizeSearch(str(args["query"]))) {
				continue
			}
			list = append(list, row)
		case "list_agents":
			out, e := a.discoverAgents(name, args)
			if e != nil {
				return nil
			}
			for _, agent := range out["agents"].([]result) {
				delete(agent, "cwd")
				delete(agent, "title")
			}
			return out
		case "list_workspace_scripts":
			cfg, e := readScripts(str(w["workspaceDirectory"]))
			if e != nil {
				return nil
			}
			for _, row := range a.scriptRows(id, cfg) {
				list = append(list, mcpFields(row, "scriptName", "type", "lifecycle", "health", "exitCode"))
			}
			return result{"scripts": list}
		case "list_terminals":
			if args["cwd"] != w["workspaceDirectory"] {
				continue
			}
			for _, term := range a.terminalList(terminalRequest{WorkspaceID: id}) {
				if term.Cwd == args["cwd"] {
					list = append(list, result{"id": term.ID, "workspaceId": id, "createdAt": term.CreatedAt})
				}
			}
		}
	}
	if name == "list_workspaces" {
		return result{"workspaces": list[:min(limit, len(list))], "totalCount": len(list), "hasMore": len(list) > limit}
	}
	if name == "list_terminals" {
		return result{"terminals": list}
	}
	return nil
}
