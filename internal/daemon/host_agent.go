package daemon

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
)

type hostRequest struct {
	Action, Parent, Agent, Workspace, Model, Text, Message string
	Permissions                                            []string
}
type hostReply struct {
	Agent, Workspace, Status, Error, Stamp string
}
type hostGrant struct{ origin, key, workspace, account string }

var hostPermissions = []string{"daemon.read", "workspace.read", "workspace.write"}

func (a *access) grant(ws *sessionSocket, h hello, req hostRequest) (hostGrant, bool) {
	g := hostGrant{origin: h.HostOrigin, key: h.Device.PublicKeyB64}
	if ws.link != nil && ws.link != a.relay.link || a.db.QueryRow("SELECT workspace,account FROM host_grants WHERE origin=? AND public=?", g.origin, g.key).Scan(&g.workspace, &g.account) != nil {
		return g, false
	}
	acct := a.data.account(g.account)
	return g, acct != nil && acct.permits(hostPermissions) && (account{Permissions: req.Permissions}).permits(hostPermissions) && a.activeWorkspace(result{"workspaceId": g.workspace})
}
func (a *access) serveHost(ws *sessionSocket, h hello) {
	var req hostRequest
	if !readHelloFrame(ws, &req) {
		return
	}
	ch := make(chan hostReply, 1)
	a.mu.Lock()
	g, ok := a.grant(ws, h, req)
	if ok && agentUUID.MatchString(req.Parent) && agentUUID.MatchString(req.Agent) {
		a.acceptHost(ws, h, g, req, func(reply hostReply) { ch <- reply })
	} else {
		ch <- hostReply{Error: "permission_denied"}
	}
	a.mu.Unlock()
	select {
	case answer := <-ch:
		ws.SetWriteDeadline(time.Now().Add(2 * time.Second))
		ws.WriteJSON(answer)
	case <-time.After(10 * time.Second):
	}
}
func (a *access) acceptHost(ws *sessionSocket, h hello, g hostGrant, q hostRequest, done func(hostReply)) {
	deny := hostReply{Error: "request_declined"}
	if q.Action == "send_agent_prompt" || q.Action == "get_agent_status" || q.Action == "subscribe_agent" {
		a.followHost(ws, h, g, q, done)
		return
	}
	if q.Action != "create_agent" || q.Workspace != g.workspace || q.Text == "" || q.Model == "" || strings.HasPrefix(strings.TrimSpace(q.Text), "/") {
		done(deny)
		return
	}
	var raw []byte
	var workspace result
	if a.db.QueryRow("SELECT descriptor FROM workspaces WHERE id=? AND archived IS NULL", g.workspace).Scan(&raw) != nil || json.Unmarshal(raw, &workspace) != nil {
		done(deny)
		return
	}
	in := agentInput{AgentID: q.Agent, InitialPrompt: q.Text, Labels: map[string]string{parentHostLabel: g.origin, parentAgentLabel: q.Parent}}
	in.Config.Provider, in.Config.Model, in.Config.ModeID = "codex", q.Model, "read-only"
	if in.validate() != nil {
		done(deny)
		return
	}
	s := agentSnapshot(&in, workspace)
	run := &agentRun{a: a, owner: *a.data.account(g.account), agent: s, text: q.Text, delegated: true}
	run.registered = func() error {
		_, err := a.db.Exec("INSERT INTO host_children VALUES(?,?,?,?,?)", q.Agent, g.origin, g.key, q.Parent, g.account)
		return err
	}
	run.authorized = func() bool {
		current, ok := a.grant(ws, h, q)
		return ok && g == current && (&agentRun{a: a, owner: run.owner, agent: s}).permitsTool(q.Action)
	}
	if !run.authorized() {
		done(deny)
		return
	}
	a.runAgent(run, true, func(err error) {
		if err != nil {
			done(hostReply{Error: "outcome_unknown"})
			return
		}
		done(hostReply{Agent: q.Agent, Workspace: g.workspace, Status: str(s["status"])})
	})
}
func (a *access) currentHost(h host) bool {
	var stored host
	return stored.scan(a.db.QueryRow("SELECT * FROM hosts WHERE id=? AND enabled=1", h.id)) == nil && stored.server == h.server && stored.pin == h.pin && stored.addr == h.addr && stored.transport == h.transport && bytes.Equal(stored.seed, h.seed)
}

// Called under access.mu. All network I/O runs outside the session lock.
func (a *access) requestHost(h host, q hostRequest, authorized func() bool, done func(hostReply)) {
	a.sessions.group.Add(1)
	go func() {
		defer a.sessions.group.Done()
		ws, reason := h.connect(a.sessions.ctx, a.serverID)
		out := hostReply{Error: reason}
		if ws != nil {
			defer ws.Close()
			a.mu.Lock()
			ok := a.currentHost(h) && authorized()
			a.mu.Unlock()
			out.Error = "permission_denied"
			if ok {
				var reply hostReply
				out.Error = "outcome_unknown"
				if ws.WriteJSON(q) == nil && readHelloFrame(ws, &reply) {
					if reply.Error == "permission_denied" || reply.Error == "request_declined" {
						out.Error = reply.Error
					} else if reply.Error == "" && reply.Agent == q.Agent && len(reply.Workspace) <= 128 && relayID.MatchString(reply.Workspace) && len(reply.Stamp) <= 40 && validHostState(reply.Status) {
						out = reply
					}
				}
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.currentHost(h) || !authorized() {
			done(hostReply{Error: "authorization_changed"})
			return
		}
		status := "offline"
		if out.Error == "" {
			status = "online"
			a.db.Exec("UPDATE hosts SET last=? WHERE id=?", nowISO(), h.id)
		} else if out.Error != "offline" && out.Error != "outcome_unknown" {
			status = "error"
		}
		a.db.Exec("UPDATE hosts SET status=? WHERE id=?", status, h.id)
		a.hostsChanged()
		done(out)
	}()
}
func validHostState(status string) bool {
	switch status {
	case "running", "idle", "error", "closed", "permission":
		return true
	}
	return false
}
func (r *agentRun) remoteTool(p *peer, m codexMessage, server, name string, args result) bool {
	a := r.a
	var h host
	parent := str(r.agent["id"])
	approved := func() bool {
		return a.sessions.running[parent] == r && r.owner.ID == "owner" && a.peers[p] && a.caller(p).ID == "owner" && a.caller(p).permits(hostPermissions) && r.permitsTool(name)
	}
	if !approved() || h.scan(a.db.QueryRow("SELECT * FROM hosts WHERE server=? AND enabled=1", server)) != nil {
		return r.toolReply(m, nil, "Destination unavailable")
	}
	if h.linkPublicKey() != m.hostIdentity {
		return r.toolReply(m, nil, "Destination changed, approval required again")
	}
	q := hostRequest{Action: name, Parent: parent, Agent: str(args["agentId"]), Permissions: hostPermissions}
	subscribe := name == "create_agent" && args["subscribe"] != false
	switch name {
	case "unsubscribe_agent":
		change, err := a.db.Exec("DELETE FROM host_watches WHERE host=? AND parent=? AND child=?", h.id, parent, q.Agent)
		if err != nil {
			return r.toolReply(m, nil, "Subscription unavailable")
		}
		count, _ := change.RowsAffected()
		a.settleWatches(parent)
		return r.toolReply(m, result{"serverId": server, "agentId": q.Agent, "removed": count > 0}, "")
	case "subscribe_agent", "get_agent_status":
		if !agentUUID.MatchString(q.Agent) {
			return r.toolReply(m, nil, "Invalid remote agent")
		}
	case "send_agent_prompt":
		if !agentUUID.MatchString(q.Agent) || args["activeTurnBehavior"] != nil {
			return r.toolReply(m, nil, "Remote delivery requires an idle target")
		}
		q.Text = str(args["prompt"])
		q.Message = newAgentID()
	case "create_agent":
		provider, model, _ := strings.Cut(str(args["provider"]), "/")
		if provider != "codex" || r.agent["provider"] != provider || model == "" || str(args["workspaceId"]) == "" || args["settings"] != nil || args["detached"] == true || args["background"] == true || args["title"] != nil {
			return r.toolReply(m, nil, "Explicit remote workspace, read-only Codex model and prompt required")
		}
		q.Agent, q.Workspace, q.Model, q.Text = newAgentID(), str(args["workspaceId"]), model, str(args["initialPrompt"])
	default:
		return r.toolReply(m, nil, "Unsupported host operation")
	}
	// A missing response must remain inspectable even after caller restart.
	mutation := name == "create_agent" || name == "send_agent_prompt"
	if mutation {
		if _, err := a.db.Exec("INSERT INTO host_receipts VALUES(?,?,?,?,?,?,'outcome_unknown')", h.id, parent, q.Agent, q.Message, name, nowISO()); err != nil {
			return r.toolReply(m, nil, "Receipt unavailable")
		}
	}
	a.requestHost(h, q, approved, func(out hostReply) {
		if mutation && out.Error != "authorization_changed" {
			outcome := out.Error
			if outcome == "" {
				outcome = "accepted"
			}
			a.db.Exec("UPDATE host_receipts SET outcome=? WHERE host=? AND agent=? AND message=?", outcome, h.id, q.Agent, q.Message)
		}
		if r.disposed || a.sessions.running[parent] != r {
			return
		}
		if out.Error != "" {
			r.toolReply(m, nil, out.Error+" serverId="+server+" agentId="+q.Agent+" messageId="+q.Message)
			return
		}
		if name == "send_agent_prompt" {
			a.trackHost(h.id, parent, q.Agent, out.Status)
			r.toolReply(m, result{"success": true, "serverId": server, "agentId": q.Agent, "messageId": q.Message, "status": out.Status, "deliveryStatus": "sent"}, "")
			return
		}
		reply := result{"serverId": server, "agentId": q.Agent, "workspaceId": out.Workspace, "status": out.Status, "currentModeId": "read-only"}
		if name == "create_agent" {
			reply["created"] = true
			reply["subscribed"] = false
		}
		save := func(check hostReply) {
			if r.disposed || a.sessions.running[parent] != r {
				return
			}
			if check.Error != "" {
				reply["subscriptionError"] = check.Error
			} else if !r.permitsTool("subscribe_agent") || !r.allowed["subscribe_agent"] {
				reply["subscriptionError"] = "permission_denied"
			} else if _, e := a.db.Exec("INSERT INTO host_watches(host,parent,child,created) VALUES(?,?,?,?) ON CONFLICT DO NOTHING", h.id, parent, q.Agent, nowISO()); e != nil {
				reply["subscriptionError"] = "storage_unavailable"
			} else {
				reply["subscribed"] = true
				a.trackHost(h.id, parent, q.Agent, check.Status)
			}
			r.toolReply(m, reply, "")
		}
		if subscribe {
			if !r.permitsTool("subscribe_agent") || !r.allowed["subscribe_agent"] {
				save(hostReply{Error: "permission_denied"})
				return
			}
			a.requestHost(h, hostRequest{Action: "subscribe_agent", Parent: parent, Agent: q.Agent, Permissions: hostPermissions}, approved, save)
		} else if name == "subscribe_agent" {
			save(out)
		} else {
			r.toolReply(m, reply, "")
		}
	})
	return true
}

// Follow-ups never enqueue for later execution under a stale grant. Only
// the same parent, link, account and remote read-only workspace can resume.
func (a *access) followHost(ws *sessionSocket, h hello, g hostGrant, q hostRequest, done func(hostReply)) {
	deny := hostReply{Error: "request_declined"}
	var bound bool
	if a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM host_children WHERE agent=? AND origin=? AND public=? AND parent=? AND account=?)", q.Agent, g.origin, g.key, q.Parent, g.account).Scan(&bound) != nil || !bound {
		done(deny)
		return
	}
	s, e := a.loadAgent(q.Agent)
	if e != nil || s["workspaceId"] != g.workspace || s["archivedAt"] != nil || s["provider"] != "codex" || s["currentModeId"] != "read-only" || a.rewindPending(q.Agent) {
		done(deny)
		return
	}
	run := &agentRun{a: a, owner: *a.data.account(g.account), agent: s, text: q.Text, delegated: true, messageID: q.Message}
	run.authorized = func() bool {
		current, ok := a.grant(ws, h, q)
		return ok && g == current && (&agentRun{a: a, owner: run.owner, agent: s}).permitsTool(q.Action)
	}
	if q.Action != "send_agent_prompt" {
		if !run.authorized() {
			done(deny)
			return
		}
		queue, err := a.queueFor(q.Agent)
		if err != nil {
			done(hostReply{Error: "status_unavailable"})
			return
		}
		status := str(s["status"])
		if len(queue.Items) > 0 || waitingCount(s["localWaitingOn"]) > 0 || a.sessions.running[q.Agent] != nil {
			status = "running"
		}
		if len(array(s["pendingPermissions"])) > 0 {
			status = "permission"
		}
		done(hostReply{Agent: q.Agent, Workspace: g.workspace, Status: status, Stamp: str(s["lastUserMessageAt"])})
		return
	}
	queue, e := a.queueFor(q.Agent)
	if !run.authorized() || e != nil || queue.Held || len(queue.Items) != 0 || s["status"] != "idle" || a.sessions.running[q.Agent] != nil || s["persistence"] == nil || !agentUUID.MatchString(q.Message) || strings.TrimSpace(q.Text) == "" || strings.HasPrefix(strings.TrimSpace(q.Text), "/") {
		done(deny)
		return
	}
	if run.prompt() != nil {
		done(deny)
		return
	}
	a.runAgent(run, false, func(err error) {
		if err != nil {
			run.fail("Remote delivery failed")
			done(hostReply{Error: "outcome_unknown"})
			return
		}
		done(hostReply{Agent: q.Agent, Workspace: g.workspace, Status: str(s["status"])})
	})
}
