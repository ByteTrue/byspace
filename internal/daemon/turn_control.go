package daemon

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// The process reader is the sole consumer of both notifications and replies.
// An interrupt reply acknowledges the request, never the end of a turn.
type turnControl struct {
	id    string
	steer bool
	timer *time.Timer
	done  func(string)
}

func (r *agentRun) controlTurn(text string, done func(string)) {
	turn := str(object(r.agent["activeTurn"])["turnId"])
	if turn == "" || r.control != nil || r.client == nil {
		done("Agent busy")
		return
	}
	params := result{"threadId": object(r.agent["persistence"])["sessionId"]}
	method := "turn/interrupt"
	if text != "" {
		method = "turn/steer"
		params["expectedTurnId"] = turn
		params["input"] = []result{{"type": "text", "text": text}}
	} else {
		params["turnId"] = turn
	}
	r.client.next++
	c := &turnControl{id: fmt.Sprint(r.client.next), steer: text != "", done: done}
	frame := result{"method": method, "params": params, "id": r.client.next}
	switch r.client.protocol {
	case "opencode":
		if text != "" {
			done("OpenCode steering unavailable")
			return
		}
		frame = result{"path": "/session/" + r.client.openCode.id + "/abort", "body": result{}}
		if r.client.openCode.v2 {
			frame["path"] = "/api/session/" + r.client.openCode.id + "/interrupt"
		}
	case "pi", "omp":
		frame = result{"id": c.id, "type": "abort"}
		if text != "" {
			frame["type"], frame["message"] = "steer", text
		}
	case "claude":
		if text != "" {
			frame = result{"type": "user", "session_id": params["threadId"], "uuid": newAgentID(), "priority": "next", "parent_tool_use_id": nil,
				"message": result{"role": "user", "content": []result{{"type": "text", "text": text}}}}
			select {
			case r.client.send <- frame:
				done("")
			default:
				done("Provider unavailable")
			}
			return
		}
		frame = result{"type": "control_request", "request_id": c.id, "request": result{"subtype": "interrupt"}}
	}
	if r.client.protocol == "MSP" {
		params["sessionId"], params["commandId"] = params["threadId"], museCommandID()
		delete(params, "threadId")
		if text != "" {
			frame["method"] = "turn/start"
			params["ifBusy"], params["displayText"] = "steer", text
			delete(params, "expectedTurnId")
		}
	}
	if r.client.protocol == "ACP" {
		if text != "" {
			done("ACP does not support steering")
			return
		}
		frame = result{"method": "session/cancel", "params": result{"sessionId": params["threadId"]}}
	}
	select {
	case r.client.send <- frame:
	default:
		done("Provider unavailable")
		return
	}
	r.control = c
	c.timer = time.AfterFunc(4500*time.Millisecond, func() {
		r.a.mu.Lock()
		defer r.a.mu.Unlock()
		if r.control == c {
			r.finishControl(method + " timed out")
		}
	})
}
func (r *agentRun) finishControl(reason string) {
	if c := r.control; c != nil {
		if c.timer != nil {
			c.timer.Stop()
		}
		r.control = nil
		c.done(reason)
	}
}

// A command that requires a fresh turn must wait for interruption to settle.
// Dismissing an OpenCode question also ends the current execution.
func (r *agentRun) replaceNativeSteer(m prompt) bool {
	if r.client == nil || len(m.Attachments) > 0 {
		return false
	}
	switch r.client.protocol {
	case "pi", "omp":
		name, _ := slashCommandParts(m.Text)
		return len(name) > 1 && name[0] == '/' && !strings.Contains(name[1:], "/")
	case "claude":
		name, _ := slashCommandParts(m.Text)
		switch name {
		case "/rewind", "/clear", "/compact", "/context", "/debug", "/extra-usage", "/heapdump", "/init", "/loop", "/schedule", "/usage":
			return true
		}
	}
	if r.client.openCode == nil || !r.client.openCode.v2 {
		return false
	}
	_, _, cmd := r.client.openCode.commandInput(m.Text)
	return cmd || len(r.pending) > 0
}

// Unlike interrupt, a v2 steer is acknowledged by the HTTP response. It
// must not terminate the SSE reader, even when the provider rejects it.
func (r *agentRun) steerOpenCode(m prompt, done func(string)) {
	if r.control != nil || str(object(r.agent["activeTurn"])["turnId"]) == "" {
		done("Agent busy")
		return
	}
	o := r.client.openCode
	text, skills := o.skillContent(m.Text, 0, true)
	body := result{"text": text, "delivery": "steer", "metadata": result{"paseoClientMessageId": m.MessageID}}
	if len(skills) > 0 {
		body["skills"] = skills
	}
	ctrl := &turnControl{steer: true, done: done}
	r.control = ctrl
	r.a.sessions.group.Add(1)
	go func() {
		defer r.a.sessions.group.Done()
		ctx, cancel := context.WithTimeout(o.ctx, 4500*time.Millisecond)
		defer cancel()
		response, err := o.requestMethod(ctx, http.MethodPost, "/api/session/"+o.id+"/prompt", body)
		if response != nil {
			response.Body.Close()
		}
		r.a.mu.Lock()
		defer r.a.mu.Unlock()
		if r.control != ctrl {
			return
		}
		switch {
		case r.disposed:
			r.finishControl("Agent unavailable")
		case err != nil:
			r.finishControl(err.Error())
		default:
			r.finishControl("")
		}
	}()
}
func (a *access) hold(id string, hold bool) error {
	q, e := a.queueFor(id)
	if e != nil || q.Held == hold {
		return e
	}
	return a.changeQueue(q, hold, queuedPrompt{}, "")
}
func (a *access) cancelAgent(p *peer, r agentRead) {
	id := r.AgentID
	reply := func(reason string) {
		if !a.peers[p] || !a.caller(p).can("workspace.write") {
			return
		}
		s, _ := a.loadAgent(id)
		p.emit("cancel_agent_response", result{"agentId": id, "requestId": r.RequestID, "agent": s, "error": nullable(reason)})
	}
	if e := a.hold(id, true); e != nil {
		reply("Agent unavailable")
		return
	}
	if run := a.sessions.running[id]; run != nil {
		// A resumed prompt is visible before the provider returns a turn ID.
		// Stop before submission where possible. If turn/start is already in
		// flight, interrupt that exact run when its response arrives.
		if run.agent["status"] == "running" && run.agent["activeTurn"] == nil {
			if run.client == nil {
				run.agent["status"] = "idle"
				if err := a.commitAgent(run.agent, nil, false); err != nil {
					run.agent["status"] = "running"
					reply("Agent unavailable")
					return
				}
				run.disposed = true
				run.cancel()
				delete(a.sessions.running, id)
				a.settleWatches()
				reply("")
				return
			}
			run.replies = append(run.replies, func(reason string) {
				if reason != "" || a.sessions.running[id] != run {
					reply(reason)
					return
				}
				run.controlTurn("", reply)
			})
			return
		}
		run.controlTurn("", reply)
		return
	}
	reply("")
}
func (a *access) dispatchPrompt(id, owner string, m prompt, done func(string)) {
	acct := a.data.account(owner)
	if acct == nil || !acct.can("workspace.write") || a.sessions.ctx.Err() != nil {
		done("Dispatch cancelled")
		return
	}
	s, e := a.loadAgent(id)
	if e != nil || s["archivedAt"] != nil || !a.activeWorkspace(s) || a.rewindPending(id) {
		done("Agent unavailable")
		return
	}

	// Delivery can be much later than approval. A provider switch, archive,
	// mode change or policy revocation must leave the original item held.
	if m.SourceAgentID != "" {
		source, err := a.loadAgent(m.SourceAgentID)
		origin := agentRun{a: a, owner: *acct, agent: source}
		if err != nil || !origin.permitsTool("send_agent_prompt") || s["currentModeId"] != "read-only" || s["provider"] != source["provider"] || m.ProviderSwitch != nil || m.ActiveTurnBehavior != "queue" {
			done("Delegation no longer allowed")
			return
		}
	}
	if !a.attachmentsAvailable(m.Attachments, owner, m.Device, str(s["workspaceId"])) {
		done("Invalid attachment")
		return
	}
	run := &agentRun{delegated: m.SourceAgentID != "", a: a, agent: s, text: m.Text, receipt: m.Receipt, attachments: m.Attachments, messageID: m.MessageID, owner: *acct}
	if active := a.sessions.running[id]; active != nil {
		if active.liveCommand(m) {
			active.sendLiveCommand(run, done)
			return
		}
		if m.ActiveTurnBehavior == "steer" && !active.replaceNativeSteer(m) {
			if len(m.Attachments) > 0 || m.ProviderSwitch != nil {
				done("Steer cannot change provider context")
				return
			}
			// Capture only the requests visible when the user sent the
			// message. The provider can ask a new question before its ack.
			var superseded []string
			if active.client != nil {
				switch active.client.protocol {
				case "pi", "omp", "claude":
					for requestID, request := range active.pending {
						if request.Method == "provider/permission" {
							superseded = append(superseded, requestID)
						}
					}
				}
			}
			ack := func(reason string) {
				if reason == "" {
					item := run.userMessage()
					if a.commitAgent(active.agent, item, false) != nil {
						done("Steer outcome unknown")
						return
					}
					// Deny only after admission. A rejected steer leaves all
					// existing approval requests available to the user.
					for _, requestID := range superseded {
						if _, pending := active.pending[requestID]; pending && !active.answer(nil, requestID, result{"behavior": "deny", "message": "The user sent a message instead of approving."}) {
							done("Steer accepted but permission dismissal failed")
							return
						}
					}
				}
				done(reason)
			}
			if active.client != nil && active.client.openCode != nil && active.client.openCode.v2 {
				active.steerOpenCode(m, ack)
			} else {
				active.controlTurn(m.Text, ack)
			}
		} else {
			active.controlTurn("", func(reason string) {
				if reason != "" {
					done(reason)
					return
				}
				a.dispatchPrompt(id, owner, m, done)
			})
		}
		return
	}
	if s["status"] == "running" {
		done("Agent busy")
		return
	}
	if m.ProviderSwitch != nil {
		if e = a.switchInstance(s, m.ProviderSwitch); e != nil {
			done(e.Error())
			return
		}
	}
	if s["persistence"] == nil {
		ctx, e := a.forkContext(agentRead{AgentID: id}, s)
		if e != nil {
			done("History unavailable")
			return
		}
		if ctx["itemCount"] != 0 {
			run.attachments = append([]result{object(ctx["attachment"])}, run.attachments...)
		}
	}
	if run.prompt() != nil {
		done("Message not saved")
		return
	}
	a.runAgent(run, false, func(err error) {
		if err != nil {
			if s["status"] != "error" {
				run.fail(err.Error())
			}
			done(err.Error())
			return
		}
		done("")
	})
}
func (a *access) drain(id string) {
	if a.sessions.running[id] != nil || a.sessions.ctx.Err() != nil {
		return
	}
	q, e := a.queueFor(id)
	if e != nil || q.Held || len(q.Items) == 0 || q.Items[0].State != "queued" {
		return
	}
	a.dispatchQueued(q, q.Items[0], "queue", func(string) {})
}
func (a *access) dispatchQueued(q agentQueue, m queuedPrompt, behavior string, done func(string)) {
	if e := a.changeQueue(q, false, m, "dispatching"); e != nil {
		done("Queue unavailable")
		return
	}
	m.ActiveTurnBehavior = behavior
	a.dispatchPrompt(q.ID, m.Owner, m.prompt, func(reason string) {
		q, e := a.queueFor(q.ID)
		if e == nil {
			state := "delivered"
			if reason != "" {
				var count int
				e = a.db.QueryRow("SELECT count(*) FROM agent_messages WHERE agent=? AND message=?", q.ID, m.MessageID).Scan(&count)
				if count == 0 {
					state = "queued"
				}
			}
			if e == nil {
				e = a.changeQueue(q, q.Held || reason != "", m, state)
			}
		}
		if e != nil {
			reason = "Queue outcome unknown"
		}
		done(reason)
	})
}
func (a *access) promote(p *peer, r agentRead) {
	out := result{"agentId": r.AgentID, "requestId": r.RequestID, "messageId": r.MessageID, "promoted": false, "error": nil}
	reply := func(reason string) {
		if !a.peers[p] || !a.caller(p).can("workspace.write") {
			return
		}
		out["error"] = nullable(reason)
		if reason == "" && out["reason"] == nil {
			out["promoted"] = true
			out["dispatchedIds"] = []string{r.MessageID}
		}
		p.emit("agent.queue.promote.response", out)
	}
	q, e := a.queueFor(r.AgentID)
	if e != nil || r.ActiveTurnBehavior != "steer" && r.ActiveTurnBehavior != "interrupt" {
		reply("Invalid promotion")
		return
	}
	for _, m := range q.Items {
		if m.MessageID != r.MessageID {
			continue
		}
		if m.State == "dispatching" {
			out["reason"] = "already_dispatching"
			reply("")
			return
		}
		a.dispatchQueued(q, m, r.ActiveTurnBehavior, reply)
		return
	}
	out["reason"] = "not_found"
	reply("")
}
