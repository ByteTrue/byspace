package daemon

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

func (a *access) agentList(r agentRead) (result, error) {
	var gen string
	var head int
	if e := a.db.QueryRow("SELECT generation,(SELECT coalesce(max(seq),0) FROM agents) FROM directory_state").Scan(&gen, &head); e != nil {
		return nil, e
	}
	mode, after := "snapshot", 0
	if r.Sync != nil && r.Sync.Generation == gen && r.Sync.AfterSeq >= 0 && r.Sync.AfterSeq <= head {
		mode, after = "changes", r.Sync.AfterSeq
	}
	rows, e := a.db.Query("SELECT a.seq,a.snapshot FROM agents a JOIN workspaces w ON a.workspace=w.id WHERE w.archived IS NULL AND a.seq>? AND (?='' OR a.workspace=?) AND (?='' OR w.cwd=?) ORDER BY a.seq DESC", after, r.Filter.WorkspaceID, r.Filter.WorkspaceID, r.Filter.Cwd, r.Filter.Cwd)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	entries := []result{}
	for rows.Next() && !r.Filter.ArchivedOnly {
		var raw []byte
		var seq int
		if e = rows.Scan(&seq, &raw); e != nil {
			return nil, e
		}
		entries = append(entries, result{"agent": json.RawMessage(raw), "project": nil, "syncSeq": seq})
	}
	out := result{"entries": entries, "pageInfo": result{"nextCursor": nil, "prevCursor": nil, "hasMore": false, "totalCount": len(entries)}}
	if r.Sync != nil {
		out["sync"] = result{"generation": gen, "headSeq": head, "mode": mode, "removals": []result{}}
	}
	return out, rows.Err()
}
func (a *access) agentFrame(p *peer, raw []byte) bool {
	if a.clearAgentAttention(p, raw) {
		return true
	}
	var r agentRead
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	permission := "workspace.read"
	switch r.Type {
	case "fetch_agent_request", "fetch_agents_request", "fetch_agent_timeline_request", "agent.timeline.set_subscription.request":
	case "agent_permission_response", "send_agent_message_request":
		permission = "workspace.write"
	default:
		return false
	}
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": code, "error": code})
	}
	if !a.caller(p).can(permission) {
		fail("permission_denied")
		return true
	}
	var out result
	var err error
	switch r.Type {
	case "fetch_agent_request":
		var s result
		s, err = a.loadAgent(r.AgentID)
		out = result{"agent": s, "project": nil, "error": nil}
		if errors.Is(err, sql.ErrNoRows) {
			out["error"] = "Agent not found"
			err = nil
		}
	case "fetch_agents_request":
		out, err = a.agentList(r)
		if err == nil && len(r.Subscribe) > 0 {
			p.subscribe(out, "agents")
		}
	case "fetch_agent_timeline_request":
		out, err = a.timeline(r)
	case "agent.timeline.set_subscription.request":
		for _, id := range r.AgentIDs {
			if !agentUUID.MatchString(id) {
				fail("invalid_agent_id")
				return true
			}
		}
		out = result{"agentIds": r.AgentIDs}
		p.subscribe(out, "timeline/"+strings.Join(r.AgentIDs, "/")+"/")
	case "agent_permission_response":
		var v struct{ Response result }
		run := a.sessions.running[r.AgentID]
		if json.Unmarshal(raw, &v) != nil || run == nil || !run.answer(r.RequestID, v.Response) {
			fail("invalid_permission_response")
		} else if !p.wants("agent_permission_resolved") {
			p.emit("agent_permission_resolved", result{"agentId": r.AgentID, "requestId": r.RequestID, "resolution": v.Response})
		}
		return true
	case "send_agent_message_request":
		a.sendAgent(p, r, raw)
		return true
	}
	if err != nil {
		fail("agent_error")
		return true
	}
	out["requestId"] = r.RequestID
	p.emit(strings.TrimSuffix(r.Type, "request")+"response", out)
	return true
}
func (a *access) sendAgent(p *peer, r agentRead, raw []byte) {
	var m struct {
		Text, MessageID, SourceAgentID, SessionMode string
		Attachments, Images                         []result
		ProviderSwitch                              result
	}
	reply := func(reason string) {
		out := result{"agentId": r.AgentID, "requestId": r.RequestID, "accepted": reason == "", "error": nullable(reason)}
		if reason == "" {
			out["disposition"] = "turn_started"
			out["messageId"] = m.MessageID
		}
		if a.peers[p] && a.caller(p).can("workspace.write") {
			p.emit("send_agent_message_response", out)
		}
	}
	if json.Unmarshal(raw, &m) != nil || strings.TrimSpace(m.Text) == "" && len(m.Images)+len(m.Attachments) == 0 || m.SourceAgentID != "" || m.ProviderSwitch != nil {
		reply("Unsupported message")
		return
	}
	if m.MessageID == "" {
		m.MessageID = newAgentID()
	}
	var who, text string
	var outcome sql.NullString
	e := a.db.QueryRow("SELECT owner,content,outcome FROM agent_messages WHERE agent=? AND message=?", r.AgentID, m.MessageID).Scan(&who, &text, &outcome)
	if e == nil {
		if who != p.account || text != messageContent(m.Text, m.Attachments, m.Images) {
			reply("message_id_conflict")
		} else if outcome.Valid {
			reply(outcome.String)
		} else if active := a.sessions.running[r.AgentID]; active != nil && active.messageID == m.MessageID {
			active.replies = append(active.replies, reply)
		} else {
			reply("Message outcome unknown")
		}
		return
	}
	if !errors.Is(e, sql.ErrNoRows) {
		reply("Message store unavailable")
		return
	}
	s, e := a.loadAgent(r.AgentID)
	if e != nil {
		reply("Agent not found")
		return
	}
	if m.SessionMode != "" && s["currentModeId"] != m.SessionMode {
		reply("Mode change not applied")
		return
	}
	if a.sessions.running[r.AgentID] != nil || s["status"] == "running" {
		reply("Agent busy")
		return
	}
	run := &agentRun{a: a, agent: s, text: m.Text, messageID: m.MessageID, owner: a.caller(p)}
	var valid bool
	run.attachments, valid = a.prepareAttachments(p, str(s["workspaceId"]), m.Attachments, m.Images)
	if !valid {
		reply("Invalid attachment")
		return
	}
	run.receipt = messageContent(m.Text, m.Attachments, m.Images)
	if run.prompt() != nil {
		reply("Message not saved")
		return
	}
	a.runAgent(run, false, func(err error) {
		if err != nil {
			if s["status"] != "error" {
				run.fail(err.Error())
			}
			reply(err.Error())
			return
		}
		reply("")
	})
}

func (a *access) clearAgentAttention(p *peer, raw []byte) bool {
	var v struct {
		Type, RequestID string
		AgentID         json.RawMessage
	}
	if json.Unmarshal(raw, &v) != nil || v.Type != "clear_agent_attention" {
		return false
	}
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": v.RequestID, "requestType": v.Type, "code": code, "error": code})
	}
	if !a.caller(p).can("workspace.write") {
		fail("permission_denied")
		return true
	}
	var ids []string
	var id string
	if json.Unmarshal(v.AgentID, &id) == nil {
		ids = []string{id}
	} else if json.Unmarshal(v.AgentID, &ids) != nil {
		fail("invalid_request")
		return true
	}
	agents := make([]result, 0, len(ids))
	for _, id := range ids {
		s, err := a.loadAgent(id)
		if err != nil {
			fail("agent_not_found")
			return true
		}
		agents = append(agents, s)
	}
	for _, s := range agents {
		if s["requiresAttention"] != true {
			continue
		}
		s["requiresAttention"], s["attentionReason"], s["attentionTimestamp"] = false, nil, nil
		if err := a.commitAgent(s, nil, false); err != nil {
			fail("agent_error")
			return true
		}
		if run := a.sessions.running[str(s["id"])]; run != nil {
			run.agent["requiresAttention"], run.agent["attentionReason"], run.agent["attentionTimestamp"] = false, nil, nil
		}
	}
	if v.RequestID != "" {
		p.emit("clear_agent_attention_response", result{"requestId": v.RequestID, "agentId": v.AgentID, "agents": agents})
	}
	return true
}
