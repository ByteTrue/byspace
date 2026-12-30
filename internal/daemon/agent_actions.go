package daemon

import (
	"encoding/json"
	"errors"

	"strings"
)

func applySettings(s, v result) error {

	if expected := str(v["expectedProvider"]); expected != "" && expected != s["provider"] {
		return errors.New("Provider has changed")
	}
	if len(object(v["providerOptions"])) != 0 {
		return errors.New("Unsupported provider options")
	}
	if mode, ok := v["modeId"]; ok {
		if object(s["capabilities"])["supportsDynamicModes"] == true {
			if mode != nil && str(mode) == "" {
				return errors.New("Invalid provider mode")
			}
		} else if mode == nil {
			mode = "auto"
		}
		if object(s["capabilities"])["supportsDynamicModes"] != true && mode != "auto" && mode != "read-only" {
			return errors.New("Unsupported Codex approval mode")
		}
		s["currentModeId"] = mode
	}
	for _, key := range []string{"model", "modelId", "thinkingOptionId"} {
		if value, ok := v[key]; ok {
			if value != nil && (str(value) == "" || strings.ContainsRune(str(value), 0)) {
				return errors.New("Invalid provider setting")
			}
			if key == "modelId" {
				key = "model"
			}
			s[key] = value
		}
	}
	return nil
}
func (a *access) agentAction(p *peer, r agentRead, raw []byte, batch func(result, string)) {
	id := r.AgentID
	var v result
	json.Unmarshal(raw, &v)
	archive := r.Type == "archive_agent_request" || r.Type == "delete_agent_request"
	switchProvider := r.Type == "agent.provider.switch.request"
	reply := func(s result, reason string) {
		if !a.peers[p] || !a.caller(p).can("workspace.write") {
			return
		}
		if batch != nil {
			batch(s, reason)
			return
		}
		kind := strings.TrimSuffix(r.Type, "request") + "response"
		out := result{"requestId": r.RequestID, "agentId": id, "accepted": reason == "", "error": nullable(reason)}
		if archive {
			if reason != "" {
				kind = "rpc_error"
				out["requestType"] = r.Type
			} else if r.Type == "delete_agent_request" {
				kind = "agent_deleted"
			} else {
				kind = "agent_archived"
				out["archivedAt"] = s["archivedAt"]
			}
		}
		if switchProvider && s != nil {
			out["agent"] = s
		}
		p.emit(kind, out)
	}
	if a.rewindPending(id) && r.Type != "delete_agent_request" {
		reply(nil, "Rewind outcome unknown")
		return
	}
	s, e := a.loadAgent(id)
	if e != nil {
		reply(nil, "Agent not found")
		return
	}
	if r.Type == "agent.detach.request" {
		labels := object(s["labels"])
		if parent := str(labels[parentAgentLabel]); parent != "" {
			if _, e = a.db.Exec("DELETE FROM agent_watches WHERE subscriber=? AND target=? AND bound=1", parent, id); e != nil {
				reply(nil, "Could not detach")
				return
			}
			clearParent(labels)
			if e = a.commitAgent(s, nil, false); e != nil {
				reply(nil, "Could not detach")
				return
			}
			if active := a.sessions.running[id]; active != nil {
				active.agent["labels"] = labels
			}
			if current, e := a.loadAgent(parent); e == nil {
				current["waitingOn"] = waitingCount(object(current["backgroundWork"])["count"])
				current["localWaitingOn"] = current["waitingOn"]
				a.commitAgent(current, nil, false)
			}
			a.settleWatches()
		}
		reply(s, "")
		return
	}
	if archive {
		if a.hold(id, true) != nil {
			reply(nil, "Could not hold queue")
			return
		}
	} else if r.Type != "agent.unarchive.request" {
		if s["archivedAt"] != nil {
			reply(nil, "Agent archived")
			return
		}
		if switchProvider {
			if v["text"] != nil {
				reply(nil, "Unsupported provider switch")
				return
			}
			if _, e = a.providerLaunch(str(v["provider"])); e != nil {
				reply(nil, e.Error())
				return
			}
		}
		if r.Type == "agent.config.apply.request" {
			patch := object(v["config"])
			if patch == nil || len(object(patch["featureValues"])) > 0 || len(object(patch["options"])) > 0 {
				reply(nil, "Unsupported provider options")
				return
			}
			patch["expectedProvider"] = v["expectedProvider"]
			v = patch
		}
		if !switchProvider {
			if e = applySettings(s, v); e != nil {
				reply(nil, e.Error())
				return
			}
		}
	}
	if run := a.sessions.running[id]; run != nil {
		if !archive && (!switchProvider || r.ActiveTurnBehavior != "interrupt" || len(run.pending) > 0) {
			reply(nil, "Agent busy")
			return
		}
		run.controlTurn("", func(reason string) {
			if reason != "" {
				reply(nil, reason)
				return
			}
			if a.peers[p] && a.caller(p).can("workspace.write") {
				a.agentAction(p, r, raw, batch)
			}
		})
		return
	}
	if idle := a.sessions.idle[id]; idle != nil && (archive || switchProvider || !sameSession(idle.agent, s)) {
		a.releaseIdle(id)
	}
	if switchProvider {
		different := s["provider"] != v["provider"]
		if e = a.switchInstance(s, v); e != nil {
			reply(nil, e.Error())
			return
		}
		if different {
			reply(s, "")
			return
		}
	}
	switch r.Type {
	case "delete_agent_request":
		if e = a.deleteAgent(id); e != nil {
			reply(nil, "Could not remove agent")
			return
		}
		a.finishHeartbeats(id, "")
		reply(nil, "")
		return
	case "archive_agent_request":
		if s["archivedAt"] == nil {
			s["archivedAt"] = nowISO()
		}
		s["status"], s["requiresAttention"], s["attentionReason"] = "closed", false, nil
	case "agent.unarchive.request":
		delete(s, "archivedAt")
	case "update_agent_request":
		if name, ok := v["name"].(string); ok {
			s["title"] = nullable(strings.TrimSpace(name))
		}
		if labels := object(v["labels"]); labels != nil {
			for _, key := range []string{parentAgentLabel, parentHostLabel} {
				if labels[key] != nil && labels[key] != object(s["labels"])[key] {
					reply(nil, "Parent is managed by delegation")
					return
				}
				if v := object(s["labels"])[key]; v != nil {
					labels[key] = v
				}
			}
			s["labels"] = labels
		}
	}
	if e = a.commitAgent(s, nil, false); e != nil {
		reply(nil, "Agent update failed")
		return
	}
	if archive {
		a.finishHeartbeats(id, "")
		if e = a.archiveChildren(s); e != nil {
			reply(nil, "Child archive incomplete")
			return
		}
		a.settleWatches()
	}
	reply(s, "")
}

func (a *access) deleteAgent(id string) error {
	tx, e := a.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var gen string
	var seq int
	if e = tx.QueryRow("SELECT generation,(SELECT coalesce(max(seq),0)+1 FROM agent_directory) FROM directory_state").Scan(&gen, &seq); e != nil {
		return e
	}
	if _, e = tx.Exec("INSERT INTO removed_agents VALUES(?,?)", id, seq); e != nil {
		return e
	}
	for _, table := range []string{"agent_rows", "agent_events", "agent_messages"} {
		if _, e = tx.Exec("DELETE FROM "+table+" WHERE agent=?", id); e != nil {
			return e
		}
	}
	if _, e = tx.Exec("DELETE FROM agents WHERE id=?", id); e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for sub, topic := range p.subscriptions {
			if topic == "agents" || topic == "agents.all" {
				p.emit("agent_update", result{"subscriptionId": sub, "kind": "remove", "agentId": id, "generation": gen, "seq": seq})
			}
		}
	}
	return nil
}

// Expo reconciles closed tabs in one batch. Each agent may settle at a
// different time; a refused interrupt leaves that particular tab retryable.
func (a *access) closeItems(p *peer, r agentRead) {
	closed, failed, terminals := []result{}, []result{}, []result{}
	pending := len(r.AgentIDs)
	for _, id := range r.TerminalIDs {
		h := a.terminals[id]
		ok := h != nil && h.Kill() == nil
		if ok {
			delete(a.terminals, id)
		}
		terminals = append(terminals, result{"terminalId": id, "success": ok})
	}
	if len(terminals) > 0 {
		a.terminalsChanged()
	}
	finish := func() {
		if pending == 0 && a.peers[p] && a.caller(p).can("workspace.write") {
			p.emit("close_items_response", result{"requestId": r.RequestID, "agents": closed, "failedAgents": failed, "terminals": terminals})
		}
	}
	finish()
	for _, id := range r.AgentIDs {
		a.agentAction(p, agentRead{Type: "archive_agent_request", AgentID: id}, nil, func(s result, reason string) {
			if reason == "" {
				closed = append(closed, result{"agentId": id, "archivedAt": s["archivedAt"]})
			} else {
				failed = append(failed, result{"agentId": id, "error": reason})
			}
			pending--
			finish()
		})
	}
}
