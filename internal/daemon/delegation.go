package daemon

import (
	"encoding/json"
	"errors"
	"strings"
)

// The retained Expo and SDK read these exact protocol constants.
const parentAgentLabel = "paseo.parent-agent-id"
const parentHostLabel = "paseo.parent-server-id"
const openTabPrefix = "paseo.open-agent-tab."

const subscriptionSchema = `
CREATE TABLE IF NOT EXISTS agent_watches(
 subscriber TEXT REFERENCES agents(id) ON DELETE CASCADE,
 target TEXT REFERENCES agents(id) ON DELETE CASCADE,
 owner TEXT NOT NULL,bound BOOLEAN NOT NULL,created TEXT NOT NULL,
 pending BOOLEAN NOT NULL DEFAULT 0,notice TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(subscriber,target),CHECK(subscriber<>target));
 CREATE INDEX IF NOT EXISTS watched_agent ON agent_watches(target);`

func (r *agentRun) approvedTool(m codexMessage) bool {
	name := str(m.Params["tool"])
	args := object(m.Params["arguments"])
	if !r.allowed[name] || !r.permitsTool(name) {
		return r.toolReply(m, nil, "Tool no longer allowed")
	}
	a := r.a
	id := str(r.agent["id"])
	switch name {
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
		return r.toolReply(m, result{"subscriptions": list}, "")
	}
	target := str(args["agentId"])
	s, err := a.loadAgent(target)
	if err != nil || id == target || s["archivedAt"] != nil || !a.activeWorkspace(s) {
		return r.toolReply(m, nil, "Agent unavailable")
	}
	switch name {
	case "get_agent_status":
		return r.toolReply(m, result{"status": s["status"], "snapshot": s}, "")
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
		a.settleWatches()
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
		return a.sessions.running[parent] == r && r.permitsTool("create_agent") && (!subscribe || r.permitsTool("subscribe_agent")) && a.activeWorkspace(s)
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
