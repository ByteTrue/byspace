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
	receivers := array(v["receiverThreadIds"])
	if v["tool"] == "wait" || v["tool"] == "closeAgent" {
		for id := range object(v["agentsStates"]) {
			if !slices.Contains(receivers, any(id)) {
				receivers = append(receivers, id)
			}
		}
	}
	for _, receiver := range receivers {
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
		var previous string
		answer := str(state["message"])
		if a.db.QueryRow("SELECT descriptor,answer FROM provider_children WHERE parent=? AND id=?", parent, id).Scan(&raw, &previous) == nil {
			if json.Unmarshal(raw, &d) != nil || d["archivedAt"] != nil {
				continue
			}
			// A later wait or close may omit the answer or only report shutdown.
			if d["status"] != "running" && (status == "running" || state["status"] == "shutdown" || v["tool"] == "closeAgent") {
				continue
			}
			if answer == "" {
				answer = previous
			}
		} else if v["tool"] != "spawnAgent" {
			continue
		}
		d["updatedAt"], d["status"] = now, status
		b, _ := json.Marshal(d)
		if _, e := a.db.Exec("INSERT INTO provider_children VALUES(?,?,?,?) ON CONFLICT(parent,id) DO UPDATE SET descriptor=excluded.descriptor,answer=excluded.answer", parent, id, string(b), answer); e != nil {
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

// A provider observation exposes the delegation prompt and the most recent
// reported answer. If a later report replaces the answer, invalidate cursors
// rather than silently treating an edited row as already delivered.
func childTimeline(parent, id, direction string, cursor timelineCursor, limit int, d result, answer string) result {
	if direction == "" {
		direction = "tail"
	}
	out := result{"parentAgentId": parent, "subagentId": id, "provider": d["provider"], "direction": direction, "epoch": "", "projection": "projected", "startCursor": nil, "endCursor": nil, "reset": false, "staleCursor": false, "gap": false, "hasOlder": false, "hasNewer": false, "error": nil, "descriptor": nil}
	if d == nil {
		out["error"] = "Provider subagent not found"
		out["window"] = result{"minSeq": 0, "maxSeq": 0, "nextSeq": 0}
		out["rows"] = []result{}
		return out
	}
	out["descriptor"] = d
	rows := []result{}
	add := func(kind, text string, at any) {
		if text == "" {
			return
		}
		seq := len(rows) + 1
		rows = append(rows, result{"item": result{"type": kind, "text": text}, "timestamp": at, "seq": seq, "seqStart": seq, "seqEnd": seq, "sourceSeqRanges": []result{{"startSeq": seq, "endSeq": seq}}})
	}
	add("user_message", str(d["description"]), d["createdAt"])
	add("assistant_message", answer, d["updatedAt"])
	n := len(rows)
	epoch := digest(parent + "\x00" + id + "\x00" + answer)
	out["epoch"] = epoch
	out["window"] = result{"minSeq": min(1, n), "maxSeq": n, "nextSeq": n + 1}
	reset := cursor.supplied && (cursor.Epoch != epoch || cursor.Seq < 0 || cursor.Seq > n+1 || direction == "after" && cursor.Seq > n)
	out["reset"], out["staleCursor"] = reset, reset
	start, end := 0, n
	if !reset && cursor.supplied {
		switch direction {
		case "after":
			start = cursor.Seq
		case "before":
			end = max(0, cursor.Seq-1)
		}
	}
	if limit > 0 && limit < end-start {
		if direction == "after" && !reset {
			end = start + limit
		} else {
			start = end - limit
		}
	}
	if start < end {
		out["startCursor"] = result{"epoch": epoch, "seq": start + 1}
		out["endCursor"] = result{"epoch": epoch, "seq": end}
		out["hasOlder"], out["hasNewer"] = start > 0, end < n
	}
	out["rows"] = rows[start:end]
	return out
}

func (a *access) childFrame(p *peer, raw []byte) bool {
	var q struct {
		Type, RequestID, ParentAgentID, SubagentID, ParentSubagentID, Direction string
		Cursor                                                                  timelineCursor
		Limit                                                                   int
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
		var d result
		if len(list) == 1 {
			d = list[0]
		}
		out = childTimeline(q.ParentAgentID, q.SubagentID, q.Direction, q.Cursor, q.Limit, d, answers[q.SubagentID])
		out["requestId"] = q.RequestID
	default:
		out["subagents"] = list
	}
	p.emit(strings.TrimSuffix(q.Type, "request")+"response", out)
	return true
}
