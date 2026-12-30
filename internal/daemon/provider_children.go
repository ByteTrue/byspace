package daemon

import (
	"encoding/json"
	"slices"
	"strings"
)

// Provider threads are observations, not daemon agent IDs. None of the
// command paths can send a prompt or create a runtime from these rows.
const providerChildrenSchema = `
 CREATE TABLE IF NOT EXISTS provider_children(
 parent TEXT REFERENCES agents(id) ON DELETE CASCADE,
 id TEXT, descriptor TEXT NOT NULL, answer TEXT NOT NULL,
 PRIMARY KEY(parent,id));`

func (a *access) publishChild(d result) {
	for p := range a.peers {
		if p.wants("agent.provider_subagents.update") && a.caller(p).can("workspace.read") {
			p.emitEvent("agent.provider_subagents.update", "agent.provider_subagents.update", result{"kind": "upsert", "subagent": d})
		}
	}
}
func (r *agentRun) observeChildren(v result) result {
	a := r.a
	parent := str(r.agent["id"])
	if v["senderThreadId"] != object(r.agent["persistence"])["sessionId"] {
		return nil
	}
	var marker result
	for _, receiver := range array(v["receiverThreadIds"]) {
		id := str(receiver)
		if id == "" || len(id) > 512 || id == v["senderThreadId"] {
			continue
		}
		state := object(object(v["agentsStates"])[id])
		status := "running"
		switch state["status"] {
		case "completed":
			status = "completed"
		case "errored", "notFound":
			status = "failed"
		case "shutdown", "interrupted":
			status = "canceled"
		}
		now := nowISO()
		d := result{"id": id, "parentAgentId": parent, "provider": r.agent["provider"], "title": nil, "description": nullable(str(v["prompt"])), "toolCallId": v["id"], "createdAt": now}
		var raw []byte
		if a.db.QueryRow("SELECT descriptor FROM provider_children WHERE parent=? AND id=?", parent, id).Scan(&raw) == nil {
			if json.Unmarshal(raw, &d) != nil || d["archivedAt"] != nil {
				continue
			}
		} else if v["tool"] != "spawnAgent" {
			continue
		}
		d["updatedAt"], d["status"] = now, status
		b, _ := json.Marshal(d)
		if _, e := a.db.Exec("INSERT INTO provider_children VALUES(?,?,?,?) ON CONFLICT(parent,id) DO UPDATE SET descriptor=excluded.descriptor,answer=excluded.answer", parent, id, string(b), str(state["message"])); e != nil {
			continue
		}
		a.publishChild(d)
		if v["tool"] == "spawnAgent" {
			toolStatus := status
			if status == "canceled" {
				toolStatus = "failed"
			}
			marker = result{"type": "tool_call", "name": "spawnAgent", "status": toolStatus, "error": nil, "callId": v["id"], "detail": result{"type": "sub_agent", "childSessionId": id, "description": str(v["prompt"]), "actions": []result{}, "log": ""}}
		}
	}
	return marker
}
func (a *access) childFrame(p *peer, raw []byte) bool {
	var q struct {
		Type, RequestID, ParentAgentID, SubagentID, ParentSubagentID, Direction string
		IncludeArchived                                                         bool
		SubagentIDs                                                             []string
	}
	if json.Unmarshal(raw, &q) != nil {
		return false
	}
	write := q.Type == "agent.provider_subagents.archive.request"
	timeline := q.Type == "agent.provider_subagents.timeline.get.request"
	if !write && !timeline && q.Type != "agent.provider_subagents.list.request" {
		return false
	}
	fail := func(reason string) bool {
		p.emit("rpc_error", result{"requestId": q.RequestID, "requestType": q.Type, "code": reason, "error": reason})
		return true
	}
	if !a.caller(p).can("workspace.read") || write && !a.caller(p).can("workspace.write") {
		return fail("permission_denied")
	}
	parent, e := a.loadAgent(q.ParentAgentID)
	if e != nil || !a.activeWorkspace(parent) {
		return fail("agent_unavailable")
	}
	rows, e := a.db.Query("SELECT descriptor,answer FROM provider_children WHERE parent=? ORDER BY rowid", q.ParentAgentID)
	if e != nil {
		return fail("storage_error")
	}
	list := []result{}
	answers := map[string]string{}
	for rows.Next() {
		var data []byte
		var answer string
		var d result
		if rows.Scan(&data, &answer) != nil || json.Unmarshal(data, &d) != nil {
			rows.Close()
			return fail("storage_error")
		}
		id := str(d["id"])
		if timeline && id != q.SubagentID || !timeline && !q.IncludeArchived && d["archivedAt"] != nil {
			continue
		}
		list = append(list, d)
		answers[id] = answer
	}
	rows.Close()
	if rows.Err() != nil {
		return fail("storage_error")
	}
	out := result{"requestId": q.RequestID, "parentAgentId": q.ParentAgentID, "error": nil}
	switch {
	case write:
		archived := []result{}
		skipped := []string{}
		for _, d := range list {
			id := str(d["id"])
			if q.ParentSubagentID != "" || q.SubagentIDs != nil && !slices.Contains(q.SubagentIDs, id) {
				continue
			}
			if d["status"] == "running" {
				skipped = append(skipped, id)
				continue
			}
			d["archivedAt"] = nowISO()
			data, _ := json.Marshal(d)
			if _, e = a.db.Exec("UPDATE provider_children SET descriptor=? WHERE parent=? AND id=?", string(data), q.ParentAgentID, id); e != nil {
				return fail("storage_error")
			}
			a.publishChild(d)
			archived = append(archived, result{"subagentId": id, "archivedAt": d["archivedAt"]})
		}
		out["archived"], out["skippedIds"] = archived, skipped
	case timeline:
		if len(list) != 1 {
			return fail("subagent_unavailable")
		}
		d := list[0]
		items := []result{}
		if answer := answers[q.SubagentID]; answer != "" {
			items = append(items, result{"timestamp": d["updatedAt"], "seq": 1, "item": result{"type": "assistant_message", "text": answer}})
		}
		if q.Direction == "" {
			q.Direction = "tail"
		}
		out["subagentId"], out["provider"], out["descriptor"], out["direction"] = q.SubagentID, d["provider"], d, q.Direction
		out["epoch"], out["reset"], out["staleCursor"], out["gap"] = q.ParentAgentID+"/"+q.SubagentID, false, false, false
		out["window"] = result{"minSeq": len(items), "maxSeq": len(items), "nextSeq": len(items) + 1}
		out["rows"], out["hasOlder"], out["hasNewer"] = items, false, false
	default:
		out["subagents"] = list
	}
	p.emit(strings.TrimSuffix(q.Type, "request")+"response", out)
	return true
}
