package daemon

import (
	"encoding/json"
	"strings"
)

func (r *agentRun) listen() {
	r.streamed = map[string]bool{}
	for {
		var msg codexMessage
		if len(r.client.buffered) > 0 {
			msg = r.client.buffered[0]
			r.client.buffered = r.client.buffered[1:]
		} else {
			var ok bool
			msg, ok = <-r.client.messages
			if !ok {
				break
			}
		}
		r.a.mu.Lock()
		if r.disposed {
			r.endCommand("Agent unavailable")
			r.a.mu.Unlock()
			return
		}
		if r.receiveCommand(msg) {
			r.a.mu.Unlock()
			continue
		}
		stop := false
		if r.client.protocol != "" {
			stop = r.acceptTool(msg)
		} else {
			stop = r.accept(msg)
		}
		if stop {
			r.endCommand("Turn ended before command acknowledgement")
			if r.sawCommand && r.agent["status"] == "idle" {
				r.watchBackground()
				if r.disposed {
					r.a.mu.Unlock()
					return
				}
			}
			id := str(r.agent["id"])
			r.park()
			delete(r.a.sessions.running, id)
			r.a.agentChanged(id)
			if r.control != nil && r.control.steer || r.agent["status"] != "idle" {
				r.finishControl("Turn ended unexpectedly")
			} else {
				r.finishControl("")
			}
			if r.agent["status"] == "idle" {
				r.a.drain(id)
			}
			r.a.settleWatches()
		}
		r.a.mu.Unlock()
		if stop {
			return
		}
	}
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	r.finishControl("Provider disconnected")
	r.endCommand("Provider disconnected")
	if !r.disposed && r.a.sessions.ctx.Err() == nil {
		if r.client.protocol != "" {
			r.fail(r.client.protocol + " disconnected")
		} else {
			r.fail("Codex app-server disconnected")
		}
	}
}
func (r *agentRun) accept(m codexMessage) bool {
	if c := r.control; c != nil && m.Method == "" && string(m.ID) == c.id {
		if m.Error != nil {
			r.finishControl(m.Error.Message)
		} else if c.steer {
			if m.Result["turnId"] != object(r.agent["activeTurn"])["turnId"] {
				r.finishControl("Unexpected turn")
			} else {
				r.finishControl("")
			}
		}
		return false
	}
	s, p := r.agent, m.Params
	id := str(s["id"])
	if thread := str(p["threadId"]); thread != "" && thread != object(s["persistence"])["sessionId"] {
		return false
	}
	if t := str(p["turnId"]); t != "" && t != object(s["activeTurn"])["turnId"] {
		return false
	}
	if m.ID != nil && m.Method != "" {
		return !r.ask(m)
	}
	var item result
	switch m.Method {
	case "account/rateLimits/updated":
		if account := str(p["accountId"]); account != "" && (r.usageGrant == nil || r.usageGrant.accountID != account) {
			return false
		}
		r.observeQuota("codex", DecodeUsageObservation("codex", p))
		return false
	case "item/agentMessage/delta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		if str(p["delta"]) == "" {
			return false
		}
		r.streamed[str(p["itemId"])] = true
		item = result{"type": "assistant_message", "messageId": p["itemId"], "text": p["delta"]}
		if strings.Contains(m.Method, "reasoning") {
			item["type"] = "reasoning"
		}
	case "item/started", "item/completed":
		v := object(p["item"])
		switch v["type"] {
		case "collabAgentToolCall":
			item = r.observeChildren(v)
			if item == nil {
				return false
			}
		case "agentMessage":
			if m.Method == "item/started" || r.streamed[str(v["id"])] || str(v["text"]) == "" {
				return false
			}
			item = result{"type": "assistant_message", "messageId": v["id"], "text": v["text"]}
		case "commandExecution", "fileChange", "mcpToolCall", "webSearch":
			detail := result{"type": "plain_text", "text": str(v["type"])}
			if v["type"] == "commandExecution" {
				r.sawCommand = true
				detail = result{"type": "shell", "command": str(v["command"]), "cwd": str(v["cwd"]), "output": str(v["aggregatedOutput"]), "exitCode": v["exitCode"]}
			}
			item = result{"type": "tool_call", "callId": v["id"], "name": v["type"], "status": "running", "error": nil, "detail": detail}
			if m.Method == "item/completed" {
				item["status"] = "completed"
				if v["status"] == "failed" || v["status"] == "declined" {
					item["status"] = "failed"
					item["error"] = v["status"]
				}
			}
		default:
			return false
		}
	case "thread/tokenUsage/updated":
		usage := object(p["tokenUsage"])
		last := object(usage["last"])
		u := result{}
		for _, k := range []string{"inputTokens", "cachedInputTokens", "outputTokens"} {
			if last[k] != nil {
				u[k] = last[k]
			}
		}
		if usage["modelContextWindow"] != nil {
			u["contextWindowMaxTokens"] = usage["modelContextWindow"]
		}
		if last["totalTokens"] != nil {
			u["contextWindowUsedTokens"] = last["totalTokens"]
		}
		s["lastUsage"] = u
	case "turn/completed":
		turn := object(p["turn"])
		if turn["id"] != object(s["activeTurn"])["turnId"] {
			return false
		}
		if turn["status"] == "failed" {
			r.fail(str(object(turn["error"])["message"]))
			return true
		}
		ev := result{"type": "turn_completed", "turnId": turn["id"], "provider": r.agent["provider"]}
		if s["lastUsage"] != nil {
			ev["usage"] = s["lastUsage"]
		}
		if turn["status"] == "interrupted" {
			r.interrupted = true
			ev["type"], ev["reason"] = "turn_canceled", "Interrupted"
		}
		s["status"], s["lastSettledTurnId"], s["activeTurn"], s["pendingPermissions"] = "idle", turn["id"], nil, []result{}
		s["requiresAttention"], s["attentionReason"], s["attentionTimestamp"] = true, "finished", nowISO()
		if r.sawCommand {
			// Confirm whether a terminal survived before publishing completion.
			s["requiresAttention"], s["attentionReason"] = false, nil
		}
		if q, e := r.a.queueFor(id); e == nil && !q.Held && len(q.Items) > 0 {
			ev["nextTurnPending"], s["nextTurnPending"] = true, true
			s["requiresAttention"], s["attentionReason"] = false, nil
		}
		if r.a.commitAgent(s, nil, false) == nil {
			r.a.agentEvent(id, ev, nil)
		}
		return true
	default:
		return false
	}
	if err := r.a.commitAgent(s, item, false); err != nil {
		r.fail("Could not persist Codex event")
		return true
	}
	return false
}

func (r *agentRun) permissionEvent(kind string, data result) {
	id := str(r.agent["id"])
	event := result{"type": kind, "provider": r.agent["provider"]}
	for k, v := range data {
		event[k] = v
	}
	r.a.agentEvent(id, event, nil)
	data["agentId"] = id
	typ := "agent_permission_request"
	if kind == "permission_resolved" {
		typ = "agent_permission_resolved"
	}
	for p := range r.a.peers {
		perm := "workspace.read"
		if kind == "permission_resolved" {
			perm = "workspace.write"
		}
		if p.wants(typ) && r.a.caller(p).can(perm) {
			p.emitEvent(typ, typ, data)
		}
	}
}
func (r *agentRun) ask(m codexMessage) bool {
	p := m.Params
	key := str(p["approvalId"])
	if m.Method == "item/tool/call" {
		name := str(p["tool"])
		key = str(p["callId"])
		if key == "" || p["namespace"] != nil || p["threadId"] != object(r.agent["persistence"])["sessionId"] || p["turnId"] != object(r.agent["activeTurn"])["turnId"] || !r.allowed[name] || !r.permitsTool(name) {
			return r.toolReply(m, nil, "Tool not allowed")
		}
		if !sessionTools[name].valid(name, object(p["arguments"])) {
			return r.toolReply(m, nil, "Invalid tool arguments")
		}
		if name == "speak" {
			return r.voice.speak(m, str(object(p["arguments"])["text"]))
		}
	}
	if m.Method == "item/tool/call" {
		key = newAgentID()
	}
	if key == "" {
		key = str(p["itemId"])
	}
	id := "permission-" + key
	if _, exists := r.pending[id]; key == "" || exists {
		return false
	}
	meta := result{"itemId": p["itemId"], "threadId": p["threadId"], "turnId": p["turnId"]}
	request := result{"id": id, "provider": r.agent["provider"], "kind": "tool", "name": m.Method, "metadata": meta}
	var timelineItem result
	if reason := str(p["reason"]); reason != "" {
		request["description"] = reason
	}
	switch m.Method {
	case "provider/permission":
		if _, _, ok := nativeModes(r.client.protocol); !ok {
			return false
		}
		request["title"], request["name"], request["input"] = p["name"], p["name"], p["input"]
		request["detail"] = result{"type": "unknown", "input": p["input"], "output": nil}
		if len(array(p["questions"])) > 0 {
			request["kind"] = "question"
			meta["questions"] = p["questions"]
			request["input"] = result{"questions": p["questions"]}
		}
	case "approval/requested":
		if r.client.protocol != "MSP" {
			return false
		}
		subject := object(p["subject"])
		request["name"], request["title"] = str(p["toolName"]), str(p["toolName"])
		request["input"] = subject
		text := str(subject["command"]) + str(subject["path"]) + str(subject["host"])
		request["detail"] = result{"type": "plain_text", "text": text}
	case "session/request_permission":
		if r.client.protocol != "ACP" {
			return false
		}
		tool := object(p["toolCall"])
		request["title"], request["name"] = str(tool["title"]), "ACP"
		request["input"] = tool["rawInput"]
		request["detail"] = result{"type": "plain_text", "text": str(tool["title"])}
	case "item/tool/call":
		request["name"], request["title"], request["input"] = p["tool"], "BySpace: "+str(p["tool"]), p["arguments"]
		args := object(p["arguments"])
		if server := str(args["serverId"]); server != "" {
			var h host
			if r.owner.ID != "owner" || h.scan(r.a.db.QueryRow("SELECT * FROM hosts WHERE server=? AND enabled=1", server)) != nil {
				return r.toolReply(m, nil, "Destination unavailable")
			}
			m.hostIdentity = h.linkPublicKey()
			request["title"] = "BySpace: " + str(p["tool"]) + " @ " + server
			if p["tool"] == "create_agent" && args["subscribe"] == nil {
				args["subscribe"] = true
			}
		}
		request["detail"] = result{"type": "unknown", "input": p["arguments"], "output": nil}
		if p["tool"] == "respond_to_permission" {
			child, req := r.childPermission(args)
			if child == nil {
				return r.toolReply(m, nil, "Child permission unavailable")
			}
			m.childPermissionInstance = req.permissionInstance
			for _, pending := range child.agent["pendingPermissions"].([]result) {
				if pending["id"] == args["requestId"] {
					request["title"] = "BySpace: " + str(object(args["response"])["behavior"]) + " · " + str(pending["title"])
					review := result{"agentId": args["agentId"], "requestId": args["requestId"], "response": args["response"], "request": pending}
					request["input"], object(request["detail"])["input"] = review, review
					break
				}
			}
		}
	case "item/commandExecution/requestApproval":
		request["title"] = "Run command"
		request["name"] = "CodexBash"
		if command := str(p["command"]); command != "" {
			request["title"] = "Run command: " + command
		}
		request["input"] = result{"command": p["command"], "cwd": p["cwd"]}
		request["detail"] = result{"type": "shell", "command": str(p["command"]), "cwd": str(p["cwd"])}
	case "item/fileChange/requestApproval":
		request["title"] = "Apply file changes"
		request["name"] = "CodexFileChange"
		request["detail"] = result{"type": "unknown", "input": result{"reason": p["reason"]}, "output": nil}
	case "item/tool/requestUserInput", "tool/requestUserInput":
		questions := codexQuestions(p["questions"])
		if len(questions) == 0 {
			return r.writeResult(m.ID, result{"answers": result{}})
		}
		p["questions"] = questions
		timelineItem = codexQuestionItem(p, "running", nil)
		request["title"], request["kind"], request["name"] = "Question", "question", "request_user_input"
		meta["questions"] = p["questions"]
		request["input"] = result{"questions": p["questions"]}
		request["detail"] = timelineItem["detail"]
	default:
		select {
		case r.client.send <- result{"id": m.ID, "error": result{"code": -32601, "message": "Unsupported request"}}:
			return true
		default:
			return false
		}
	}
	// The SDK accepts only object inputs. An absent ACP rawInput must
	// not become JSON null and invalidate every snapshot containing it.
	if input := request["input"]; object(input) == nil {
		delete(request, "input")
		if input != nil && m.Method == "session/request_permission" {
			request["input"] = result{"rawInput": input}
		}
	}
	if r.pending == nil {
		r.pending = map[string]codexMessage{}
	}
	m.permissionInstance = newAgentID()
	r.pending[id] = m
	s := r.agent
	s["pendingPermissions"] = append(s["pendingPermissions"].([]result), request)
	s["attentionReason"], s["requiresAttention"], s["attentionTimestamp"] = "permission", true, nowISO()
	if r.a.commitAgent(s, timelineItem, false) != nil {
		return false
	}
	r.a.settleWatches()
	r.permissionEvent("permission_requested", result{"request": request})
	return true
}
func array(v any) []any { a, _ := v.([]any); return a }
func (r *agentRun) writeResult(id json.RawMessage, reply result) bool {
	if r.client.openCode != nil && reply["contentItems"] != nil {
		return r.openCodeToolResult(id, reply)
	}
	if r.client.protocol == "claude" && reply["contentItems"] != nil {
		return r.claudeToolResult(id, reply)
	}
	if r.client.protocol == "omp" && reply["contentItems"] != nil {
		return r.ompToolResult(id, reply)
	}
	if r.client.protocol == "pi" && reply["contentItems"] != nil {
		data, err := json.Marshal(reply)
		if err != nil {
			return false
		}
		return r.writeNative(result{"type": "extension_ui_response", "id": id, "value": string(data)})
	}
	select {
	case r.client.send <- result{"id": id, "result": reply}:
		return true
	default:
		r.client.cancel()
		return false
	}
}
func (r *agentRun) answer(p *peer, id string, response result) bool {
	m, ok := r.pending[id]
	if !ok {
		return false
	}
	allow := response["behavior"] == "allow"
	if !allow && response["behavior"] != "deny" {
		return false
	}
	reply := result{"decision": "decline"}
	if allow {
		reply["decision"] = "accept"
	}
	if m.Method == "provider/permission" {
		reply = r.nativeAnswer(m.Params, response)
		if reply == nil {
			return false
		}
	}
	if m.Method == "approval/requested" {
		choice := museChoice(m.Params, allow)
		if choice == "" {
			return false
		}
		reply = result{"commandId": museCommandID(), "sessionId": object(r.agent["persistence"])["sessionId"], "approvalId": m.Params["approvalId"], "choiceId": choice}
		if req := m.Params["currentRequirementId"]; req != nil {
			reply["requirementId"] = req
		}
	}
	if m.Method == "session/request_permission" {
		kind := "reject_once"
		if allow {
			kind = "allow_once"
		}
		outcome := result{"outcome": "cancelled"}
		for _, entry := range array(m.Params["options"]) {
			option := object(entry)
			if option["kind"] == kind && str(option["optionId"]) != "" {
				outcome = result{"outcome": "selected", "optionId": option["optionId"]}
				break
			}
		}
		if allow && outcome["outcome"] != "selected" {
			return false
		}
		reply = result{"outcome": outcome}
	}
	var timelineItem result
	if strings.HasSuffix(m.Method, "requestUserInput") {
		answers := result{}
		display := result{}
		if allow {
			raw := object(object(response["updatedInput"])["answers"])
			for _, q := range array(m.Params["questions"]) {
				question := object(q)
				// The desktop supplies both keys. Prefer the prompt because
				// two questions may share the same tab header.
				v, found := raw[str(question["question"])]
				if !found {
					v = raw[str(question["header"])]
				}
				values := []string{}
				if text := strings.TrimSpace(str(v)); text != "" {
					if question["multiSelect"] == true {
						for _, choice := range strings.Split(text, ",") {
							if choice = strings.TrimSpace(choice); choice != "" {
								values = append(values, choice)
							}
						}
					} else {
						values = append(values, text)
					}
				}
				for _, option := range array(v) {
					if str(option) != "" {
						values = append(values, str(option))
					}
				}
				if len(values) > 0 {
					answers[str(question["id"])] = result{"answers": values}
					display[str(question["id"])] = values
				}
			}
			if len(answers) == 0 {
				return false
			}
			timelineItem = codexQuestionItem(m.Params, "completed", display)
		} else if response["interrupt"] == true {
			timelineItem = codexQuestionItem(m.Params, "canceled", nil)
		} else {
			timelineItem = codexQuestionItem(m.Params, "failed", nil)
			if message := str(response["message"]); message != "" {
				timelineItem["error"] = result{"message": message}
			}
		}
		reply = result{"answers": answers}
	}
	s := r.agent
	// A declined request can finish the current turn immediately. Hold
	// pending attachment delivery before acknowledging that decision.
	if !allow {
		q, e := r.a.queueFor(str(s["id"]))
		if e != nil {
			return false
		}
		for _, draft := range q.Items {
			if len(draft.Attachments) > 0 {
				if !q.Held && r.a.changeQueue(q, true, queuedPrompt{}, "") != nil {
					return false
				}
				break
			}
		}
	}
	left := []result{}
	for _, q := range s["pendingPermissions"].([]result) {
		if q["id"] != id {
			left = append(left, q)
		}
	}
	s["pendingPermissions"] = left
	if len(left) == 0 {
		s["attentionReason"], s["requiresAttention"] = nil, false
	}
	if r.a.commitAgent(s, timelineItem, false) != nil {
		return false
	}
	delete(r.pending, id)
	r.permissionEvent("permission_resolved", result{"requestId": id, "resolution": response})
	// Advance to any other pending request, even when the turn stays open.
	r.a.settleWatches()
	if m.Method == "provider/permission" {
		return r.writeNative(reply)
	}
	if m.Method == "approval/requested" {
		r.client.next++
		select {
		case r.client.send <- result{"id": r.client.next, "method": "approval/decide", "params": reply}:
			return true
		default:
			r.client.cancel()
			return false
		}
	}
	if m.Method == "item/tool/call" {
		if allow {
			return r.approvedTool(p, m)
		}
		return r.toolReply(m, nil, "Tool denied")
	}
	return r.writeResult(m.ID, reply)
}
