package daemon

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
)

// The retained Expo and SDK read these exact protocol constants.
const parentAgentLabel = "paseo.parent-agent-id"
const parentHostLabel = "paseo.parent-server-id"
const openTabPrefix = "paseo.open-agent-tab."

func validChildAnswer(response result) bool {
	behavior := str(response["behavior"])
	if behavior != "allow" && behavior != "deny" {
		return false
	}
	for k, v := range response {
		switch k {
		case "behavior":
		case "selectedActionId":
			if str(v) == "" {
				return false
			}
		case "message":
			if _, ok := v.(string); !ok || behavior != "deny" {
				return false
			}
		case "interrupt":
			if _, ok := v.(bool); !ok || behavior != "deny" {
				return false
			}
		case "updatedInput":
			if object(v) == nil || behavior != "allow" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Verify the live relationship both when presenting a proposed answer and
// when the user confirms it. Provider request IDs may repeat across turns.
func (r *agentRun) childPermission(args result) (*agentRun, codexMessage) {
	child := r.a.sessions.running[str(args["agentId"])]
	if child == nil || child == r || child.disposed || child.owner.ID != r.owner.ID || !r.a.activeWorkspace(child.agent) {
		return nil, codexMessage{}
	}
	labels := object(child.agent["labels"])
	req, ok := child.pending[str(args["requestId"])]
	if !ok || req.Method == "item/tool/call" || labels[parentHostLabel] != r.a.serverID || labels[parentAgentLabel] != r.agent["id"] {
		return nil, codexMessage{}
	}
	return child, req
}

const subscriptionSchema = `
CREATE TABLE IF NOT EXISTS agent_watches(
 subscriber TEXT REFERENCES agents(id) ON DELETE CASCADE,
 target TEXT REFERENCES agents(id) ON DELETE CASCADE,
 owner TEXT NOT NULL,bound BOOLEAN NOT NULL,created TEXT NOT NULL,
 pending BOOLEAN NOT NULL DEFAULT 0,notice TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(subscriber,target),CHECK(subscriber<>target));
 CREATE INDEX IF NOT EXISTS watched_agent ON agent_watches(target);`

func (r *agentRun) approvedTool(p *peer, m codexMessage) bool {
	name := str(m.Params["tool"])
	args := object(m.Params["arguments"])
	if !r.allowed[name] || !r.permitsTool(name) {
		return r.toolReply(m, nil, "Tool no longer allowed")
	}
	if scheduleOps[name] != "" {
		return r.scheduleTool(p, m, name, args)
	}
	a := r.a
	id := str(r.agent["id"])
	if server := str(args["serverId"]); server != "" {
		return r.remoteTool(p, m, server, name, args)
	}
	switch name {
	case "respond_to_permission":
		child, req := r.childPermission(args)
		if child == nil || req.permissionInstance == "" || req.permissionInstance != m.childPermissionInstance {
			return r.toolReply(m, nil, "Child permission request changed")
		}
		if !child.answer(p, str(args["requestId"]), object(args["response"])) {
			return r.toolReply(m, nil, "Child rejected the permission response")
		}
		return r.toolReply(m, result{"success": true}, "")
	case "list_hosts":
		if a.caller(p).ID != "owner" || r.owner.ID != "owner" {
			return r.toolReply(m, nil, "Owner approval required")
		}
		dir, e := a.hostDirectory()
		if e != nil {
			return r.toolReply(m, nil, "Directory unavailable")
		}
		return r.toolReply(m, dir, "")
	case "browser_snapshot", "browser_screenshot", "browser_fill", "browser_upload":
		return r.offerBrowser(p, m)
	case "list_agents", "list_workspaces":
		out, e := a.discoverAgents(name, args)
		if e != nil {
			return r.toolReply(m, nil, "Directory unavailable")
		}
		return r.toolReply(m, out, "")
	case "list_providers", "list_models":
		return r.providerDirectory(m, name, str(args["provider"]))
	case "list_profiles":
		profiles := array(a.clientSettings["agentProfiles"])
		if profiles == nil {
			profiles = []any{}
		}
		return r.toolReply(m, result{"profiles": profiles}, "")
	case "create_agent":
		return r.delegate(m, args)
	case "list_agent_subscriptions":
		rows, e := a.db.Query("SELECT target,bound,created FROM agent_watches WHERE subscriber=? AND owner=? ORDER BY created", id, r.owner.ID)
		if e != nil {
			return r.toolReply(m, nil, "Subscriptions unavailable")
		}
		defer rows.Close()
		list := []result{}
		for rows.Next() {
			var target, created string
			var bound bool
			if rows.Scan(&target, &bound, &created) != nil {
				return r.toolReply(m, nil, "Subscription unreadable")
			}
			list = append(list, result{"agentId": target, "boundToParent": bound, "createdAt": created})
		}
		if rows.Err() != nil {
			return r.toolReply(m, nil, "Subscriptions unavailable")
		}
		if r.owner.ID == "owner" && a.caller(p).ID == "owner" {
			remote, e := a.db.Query("SELECT server,child,created FROM host_watches JOIN hosts ON host=id WHERE parent=?", id)
			if e != nil {
				return r.toolReply(m, nil, "Subscriptions unavailable")
			}
			defer remote.Close()
			for remote.Next() {
				var server, child, created string
				if remote.Scan(&server, &child, &created) != nil {
					return r.toolReply(m, nil, "Subscription unreadable")
				}
				list = append(list, result{"serverId": server, "agentId": child, "createdAt": created})
			}
			if remote.Err() != nil {
				return r.toolReply(m, nil, "Subscriptions unavailable")
			}
		}
		return r.toolReply(m, result{"subscriptions": list}, "")
	}
	target := str(args["agentId"])
	s, err := a.loadAgent(target)
	if err != nil || id == target || !a.activeWorkspace(s) || s["archivedAt"] != nil && name != "get_agent_status" && name != "get_agent_activity" {
		return r.toolReply(m, nil, "Agent unavailable")
	}
	switch name {
	case "archive_agent":
		// Restrict this approval to a single, finished child. Other sessions and
		// cascading or interrupting archives require the user's direct action.
		labels := object(s["labels"])
		if labels[parentHostLabel] != a.serverID || labels[parentAgentLabel] != id || s["workspaceId"] != r.agent["workspaceId"] || s["currentModeId"] != "read-only" || s["provider"] != r.agent["provider"] {
			return r.toolReply(m, nil, "Only a local read-only child in this workspace can be archived")
		}
		q, e := a.queueFor(target)
		var children bool
		if e != nil || len(q.Items) > 0 || a.sessions.running[target] != nil || s["status"] != "idle" || waitingCount(s["waitingOn"]) > 0 || len(array(s["pendingPermissions"])) != 0 ||
			a.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM agents WHERE json_extract(snapshot,'$.labels."paseo.parent-agent-id"')=? AND json_extract(snapshot,'$.archivedAt') IS NULL)`, target).Scan(&children) != nil || children {
			return r.toolReply(m, nil, "Child is not finished or has active descendants")
		}
		a.agentAction(p, agentRead{Type: "archive_agent_request", AgentID: target}, nil, func(_ result, reason string) { r.toolReply(m, result{"success": true}, reason) })
		return true
	case "get_agent_status":
		return r.toolReply(m, result{"status": s["status"], "snapshot": s}, "")
	case "get_agent_activity":
		limit, _ := args["limit"].(float64)
		out, err := a.agentActivity(s, int(limit))
		if err != nil {
			return r.toolReply(m, nil, "Agent activity unavailable")
		}
		return r.toolReply(m, out, "")
	case "subscribe_agent":
		sub, err := a.subscribeAgent(id, target, r.owner.ID, false)
		if err != nil {
			return r.toolReply(m, nil, err.Error())
		}
		return r.toolReply(m, result{"subscription": sub, "targetStatus": s["status"], "targetWaitingOn": waitingCount(s["waitingOn"]), "guidance": "Updates appear in the session timeline."}, "")
	case "unsubscribe_agent":
		change, e := a.db.Exec("DELETE FROM agent_watches WHERE subscriber=? AND target=? AND owner=?", id, target, r.owner.ID)
		if e != nil {
			return r.toolReply(m, nil, "Subscription unavailable")
		}
		count, _ := change.RowsAffected()
		a.settleWatches(id)
		return r.toolReply(m, result{"removed": count > 0, "agentId": target}, "")
	case "send_agent_prompt":
		if s["currentModeId"] != "read-only" || s["provider"] != r.agent["provider"] || a.rewindPending(target) {
			return r.toolReply(m, nil, "Recipient requires an approved read-only session on the same provider")
		}
		if mode := str(args["activeTurnBehavior"]); mode != "" && mode != "queue" {
			return r.toolReply(m, nil, "Only queue delivery is supported")
		}
		q, e := a.queueFor(target)
		if e != nil || q.Held {
			return r.toolReply(m, nil, "Recipient queue unavailable")
		}
		item := queuedPrompt{prompt: prompt{MessageID: newAgentID(), Text: str(args["prompt"]), SourceAgentID: id}, Owner: r.owner.ID}
		if e = a.changeQueue(q, false, item, "queued"); e != nil {
			return r.toolReply(m, nil, e.Error())
		}
		var sub bool
		a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM agent_watches WHERE subscriber=? AND target=? AND owner=?)", id, target, r.owner.ID).Scan(&sub)
		a.drain(target)
		return r.toolReply(m, result{"success": true, "deliveryStatus": "queued", "messageId": item.MessageID, "status": s["status"], "subscribed": sub}, "")
	}
	return r.toolReply(m, nil, "Unknown tool")
}

func (r *agentRun) delegate(m codexMessage, args result) bool {
	a := r.a
	workspace := str(args["workspaceId"])
	if workspace == "" {
		workspace = str(r.agent["workspaceId"])
	}
	var raw []byte
	var ws result
	if a.db.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NULL", workspace).Scan(&raw) != nil || json.Unmarshal(raw, &ws) != nil {
		return r.toolReply(m, nil, "Workspace unavailable")
	}
	provider, model, ok := strings.Cut(str(args["provider"]), "/")
	settings := object(args["settings"])
	if !ok || model == "" || provider != r.agent["provider"] || !a.codexInstance(provider) || settings["modeId"] != nil && settings["modeId"] != "read-only" {
		return r.toolReply(m, nil, "Delegation requires the same provider and read-only mode")
	}
	detached := args["detached"] == true
	subscribe := args["subscribe"] == true || !detached && args["subscribe"] == nil
	if subscribe && (!r.allowed["subscribe_agent"] || !r.permitsTool("subscribe_agent")) {
		return r.toolReply(m, nil, "Subscription not allowed")
	}
	parent := str(r.agent["id"])
	in := agentInput{AgentID: newAgentID(), InitialPrompt: str(args["initialPrompt"]), Labels: map[string]string{}}
	in.Config.Provider, in.Config.Model, in.Config.ModeID, in.Config.Title = provider, model, "read-only", str(args["title"])
	in.Config.ThinkingOptionID = str(settings["thinkingOptionId"])
	if !detached {
		in.Labels[parentAgentLabel] = parent
		in.Labels[parentHostLabel] = a.serverID
	}
	if err := in.validate(); err != nil {
		return r.toolReply(m, nil, err.Error())
	}
	s := agentSnapshot(&in, ws)
	if args["background"] == true {
		s["background"] = true
	}
	run := &agentRun{a: a, owner: r.owner, agent: s, text: in.InitialPrompt, systemPrompt: str(settings["systemPrompt"]), delegated: true}
	run.registered = func() error {
		if subscribe {
			_, err := a.subscribeAgent(parent, in.AgentID, r.owner.ID, !detached)
			return err
		}
		return nil
	}
	run.authorized = func() bool {
		return a.sessions.running[parent] == r && r.allowed["create_agent"] && r.permitsTool("create_agent") && (!subscribe || r.allowed["subscribe_agent"] && r.permitsTool("subscribe_agent")) && a.activeWorkspace(s)
	}
	a.runAgent(run, true, func(err error) {
		if err != nil {
			r.toolReply(m, nil, err.Error())
			return
		}
		r.toolReply(m, result{"agentId": in.AgentID, "type": provider, "status": s["status"], "cwd": s["cwd"], "workspaceId": workspace, "currentModeId": "read-only", "availableModes": s["availableModes"], "subscribed": subscribe, "detached": detached}, "")
	})
	return true
}

func (a *access) subscribeAgent(subscriber, target, owner string, bound bool) (result, error) {
	if subscriber == target {
		return nil, errors.New("Cannot subscribe to self")
	}
	var created string
	if err := a.db.QueryRow(`INSERT INTO agent_watches(subscriber,target,owner,bound,created,pending) VALUES(?,?,?,?,?,?)
 ON CONFLICT(subscriber,target) DO UPDATE SET bound=0 WHERE owner=excluded.owner RETURNING created,bound`, subscriber, target, owner, bound, nowISO(), a.sessions.running[target] != nil).Scan(&created, &bound); err != nil {
		return nil, errors.New("Subscription unavailable")
	}
	return result{"agentId": target, "boundToParent": bound, "createdAt": created}, nil
}
func waitingCount(value any) int {
	switch n := value.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

// Use the same local directory projections as the clients. Do not disclose
// provider credentials, device labels, raw configuration or prompt bodies.
func (a *access) discoverAgents(name string, args result) (result, error) {
	limit := 20
	if n, ok := args["limit"].(float64); ok {
		limit = int(n)
	}
	var list result
	var e error
	key := "agents"
	if name == "list_agents" {
		q := agentRead{Search: str(args["query"])}
		q.Filter.WorkspaceID = str(args["workspaceId"])
		q.Filter.IncludeArchived = args["includeArchived"] == true
		q.Filter.IncludeBackground = args["includeBackground"] == true
		q.Page.Limit = limit
		list, e = a.agentList(q)
	} else {
		key = "workspaces"
		q := directoryRequest{Type: "fetch_workspaces_request", Filter: workspaceFilter{
			Query: str(args["query"]), ProjectID: str(args["projectId"]), Cwd: str(args["cwd"]), IncludeBackground: args["includeBackground"] == true,
		}}
		q.Page.Limit = limit
		list, e = a.directory(nil, q)
	}
	if e != nil {
		return nil, e
	}
	items := []result{}
	for _, entry := range list["entries"].([]result) {
		var item result
		if key == "agents" {
			s := object(entry["agent"])
			provider := str(s["provider"])
			if model := str(s["model"]); model != "" {
				provider += "/" + model
			}
			item = result{"agentId": s["id"], "title": str(s["title"]), "provider": provider, "status": s["status"], "workspaceId": s["workspaceId"], "cwd": s["cwd"], "updatedAt": s["updatedAt"]}
			if n := waitingCount(s["waitingOn"]); n > 0 {
				item["waitingOn"] = n
			}
			if s["archivedAt"] != nil {
				item["archivedAt"] = s["archivedAt"]
			}
			if s["background"] == true {
				item["background"] = true
			}
		} else {
			isolation := "local"
			if entry["workspaceKind"] == "worktree" {
				isolation = "worktree"
			} else if entry["workspaceDirectory"] == filepath.Join(a.home, "workspaces", str(entry["id"])) {
				isolation = "managed"
			}
			item = result{"workspaceId": entry["id"], "projectId": entry["projectId"], "project": entry["projectDisplayName"], "name": entry["name"], "cwd": entry["workspaceDirectory"], "isolation": isolation, "updatedAt": entry["activityAt"]}
			if entry["background"] == true {
				item["background"] = true
			}
		}
		items = append(items, item)
	}
	page := object(list["pageInfo"])
	return result{key: items, "totalCount": page["totalCount"], "hasMore": page["hasMore"]}, nil
}

// Use the same local catalog as the Composer. Never probe a provider or
// send its executable, environment, login commands or raw errors to a model.
func (r *agentRun) providerDirectory(m codexMessage, name, provider string) bool {
	a := r.a
	base, _ := codexEntry()
	rows := a.instanceEntries(base, str(r.agent["cwd"]))
	summaries := []result{}
	for _, row := range rows {
		if name == "list_models" {
			if row["provider"] != provider || row["enabled"] != true {
				continue
			}
			models := []result{}
			if entries, ok := row["models"].([]result); ok {
				for _, entry := range entries {
					model := result{"provider": provider}
					for _, k := range []string{"id", "label", "description", "isDefault", "thinkingOptions", "defaultThinkingOptionId", "contextWindow"} {
						if v, ok := entry[k]; ok {
							model[k] = v
						}
					}
					models = append(models, model)
				}
			}
			return r.toolReply(m, result{"provider": provider, "models": models}, "")
		}
		status := row["status"]
		if status == "ready" {
			status = "available"
		}
		modes := row["modes"]
		if modes == nil {
			modes = []result{}
		}
		summaries = append(summaries, result{"id": row["provider"], "label": row["label"], "description": str(row["description"]), "enabled": row["enabled"], "status": status, "modes": modes})
	}
	if name == "list_models" {
		return r.toolReply(m, nil, "Unknown or disabled provider")
	}
	return r.toolReply(m, result{"providers": summaries}, "")
}
