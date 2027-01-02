package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"strings"
)

type agentInput struct {
	AgentID, InitialPrompt, ClientMessageID string
	Config                                  struct {
		Provider, Cwd, ModeID, Model, ThinkingOptionID, Title, SystemPrompt string
		ProviderOptions, McpServers, ToolPolicy                             result
	}
	Labels               map[string]string
	Metadata             result
	Env                  map[string]string
	Images, Attachments  []result
	Internal, Background bool
}

type creationRequest struct {
	agentInput
	Type, Kind, RequestID, IdempotencyKey, WorkspaceID string
	Agent                                              *agentInput
	Subscribe                                          bool
}

type creation struct {
	owner, kind, key string
	fingerprint      []byte
	snapshot         result
	submitter        *peer
}

func (c creation) topic() string { return "creation/" + c.owner + "/" + c.kind + "/" + c.key }
func (c *creation) read(a *access) error {
	var b []byte
	if err := a.db.QueryRow("SELECT fingerprint,snapshot FROM creations WHERE owner=? AND kind=? AND key=?", c.owner, c.kind, c.key).Scan(&c.fingerprint, &b); err != nil {
		return err
	}
	return json.Unmarshal(b, &c.snapshot)
}
func (c *creation) save(a *access, phase string) error {
	rev, _ := c.snapshot["revision"].(int)
	if saved, ok := c.snapshot["revision"].(float64); ok {
		rev = int(saved)
	}
	c.snapshot["revision"], c.snapshot["phase"] = rev+1, phase
	b, err := json.Marshal(c.snapshot)
	if err != nil {
		return err
	}
	_, err = a.db.Exec("INSERT INTO creations(owner,kind,key,fingerprint,snapshot) VALUES(?,?,?,?,?) ON CONFLICT(owner,kind,key) DO UPDATE SET snapshot=excluded.snapshot", c.owner, c.kind, c.key, c.fingerprint, string(b))
	if err != nil {
		return err
	}
	if p := c.submitter; p != nil && a.peers[p] && a.caller(p).can("workspace.read") {
		var msg result
		json.Unmarshal(b, &msg)
		p.emit(c.kind+".create.update", msg)
	}
	for p := range a.peers {
		if !a.caller(p).can("workspace.read") {
			continue
		}
		for id, topic := range p.subscriptions {
			if topic == c.topic() {
				var msg result
				json.Unmarshal(b, &msg)
				msg["subscriptionId"] = id
				p.emit(c.kind+".create.update", msg)
				if phase == "failed" || phase == "completed" {
					delete(p.subscriptions, id)
				}
			}
		}
	}
	return nil
}

// Only retry a failure known to precede registration and prompt dispatch.
// A lost response or an uncertain provider outcome must never run a turn twice.
func (c creation) retryableAgent(a *access) bool {
	if c.snapshot["phase"] != "failed" || c.snapshot["failedStage"] != "agent" || c.snapshot["agent"] != nil || c.snapshot["outcomeUnknown"] == true {
		return false
	}
	switch c.snapshot["errorCode"] {
	case "provider_unavailable", "invalid_attachment", "provider_options_invalid":
	default:
		return false
	}
	id := str(c.snapshot["agentId"])
	if !agentUUID.MatchString(id) || a.sessions.running[id] != nil || !a.activeWorkspace(c.snapshot) {
		return false
	}
	_, err := a.loadAgent(id)
	return errors.Is(err, sql.ErrNoRows)
}

func (c creation) respond(p *peer, r creationRequest) {
	var s result
	b, _ := json.Marshal(c.snapshot)
	json.Unmarshal(b, &s)
	out := result{"requestId": r.RequestID, "error": s["error"], "creation": s}
	if s["kind"] == nil {
		delete(out, "creation")
	}
	if c.kind == "workspace" {
		out["workspace"] = s["workspace"]
		if s["agent"] != nil {
			out["agent"] = s["agent"]
		}
		out["setupTerminalId"] = nil
	} else {
		out["agent"] = s["agent"]
	}
	if s["errorCode"] != nil {
		out["errorCode"] = s["errorCode"]
	}
	if r.Type == "create_agent_request" {
		out["status"] = "agent_created"
		if s["error"] != nil {
			out["status"] = "agent_create_failed"
		}
		out["agentId"] = s["agentId"]
		p.emit("status", out)
		return
	}
	p.emit(c.kind+".create.response", out)
}
func newAgentID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func (a *access) createFrame(p *peer, raw []byte) bool {
	var h struct{ Type, RequestID string }
	json.Unmarshal(raw, &h)
	switch h.Type {
	case "agent.create.request", "create_agent_request", "workspace.create.request", "creation.subscribe.request":
	default:
		return false
	}
	var r creationRequest
	caller := a.caller(p)
	fail := func(code string) {
		p.emit("rpc_error", result{"requestId": h.RequestID, "requestType": h.Type, "error": code, "code": code})
	}
	if json.Unmarshal(raw, &r) != nil || r.RequestID == "" || len(r.IdempotencyKey) > 512 {
		fail("invalid_request")
		return true
	}
	if r.Type == "creation.subscribe.request" && (r.Kind != "workspace" && r.Kind != "agent" || r.IdempotencyKey == "") {
		fail("invalid_request")
		return true
	}
	if r.Type == "workspace.create.request" && r.Agent == nil && r.IdempotencyKey == "" {
		return false
	}
	if r.Type != "creation.subscribe.request" {
		r.Kind = "agent"
		if r.Type == "workspace.create.request" {
			r.Kind = "workspace"
			if !caller.can("workspace.manage") {
				fail("permission_denied")
				return true
			}
		}
		if (r.Kind == "agent" || r.Agent != nil) && !caller.can("workspace.write") {
			fail("permission_denied")
			return true
		}
	} else if !caller.can("workspace.read") {
		fail("permission_denied")
		return true
	}
	if r.IdempotencyKey == "" {
		r.IdempotencyKey = rand.Text()
	}
	c := creation{owner: p.account, kind: r.Kind, key: r.IdempotencyKey}
	err := c.read(a)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		fail("storage_error")
		return true
	}
	if r.Type == "creation.subscribe.request" {
		out := result{"requestId": r.RequestID, "error": nil, "snapshot": c.snapshot}
		if r.Subscribe {
			p.subscribe(out, c.topic())
		}
		p.emit("creation.subscribe.response", out)
		return true
	}
	var intent result
	json.Unmarshal(raw, &intent)
	for _, k := range []string{"type", "requestId", "subscribe"} {
		delete(intent, k)
	}
	b, _ := json.Marshal(intent)
	hash := sha256.Sum256(b)
	retry := err == nil && string(c.fingerprint) == string(hash[:]) && c.retryableAgent(a)
	if err == nil && !retry {
		if string(c.fingerprint) != string(hash[:]) {
			c.snapshot = result{"error": r.Kind + "_request_key_conflict"}
		}
		if phase := c.snapshot["phase"]; phase != nil && phase != "completed" && phase != "failed" {
			if run := a.sessions.running[str(c.snapshot["agentId"])]; run != nil {
				if len(run.creationReplies) >= 100 {
					fail("too_many_requests")
					return true
				}
				run.creationReplies = append(run.creationReplies, func(final creation) {
					if a.peers[p] && a.caller(p).can("workspace.write") {
						final.respond(p, r)
					}
				})
				return true
			}
			fail("creation_outcome_unknown")
			return true
		}
		if c.snapshot["phase"] == "completed" {
			if id := str(c.snapshot["agentId"]); id != "" {
				if agent, e := a.loadAgent(id); e == nil {
					c.snapshot["agent"] = agent
				}
			}
		}
		c.respond(p, r)
		return true
	}
	c.fingerprint = hash[:]
	in := &r.agentInput
	if r.Kind == "workspace" {
		in = r.Agent
		if r.WorkspaceID == "" && !retry {
			r.WorkspaceID = opaque("wks")
		}
	}
	if retry {
		r.WorkspaceID = str(c.snapshot["workspaceId"])
		in.AgentID = str(c.snapshot["agentId"])
	}
	var id any
	if in != nil {
		if in.AgentID == "" {
			in.AgentID = newAgentID()
		}
		id = in.AgentID
	}
	if retry {
		delete(c.snapshot, "failedStage")
		delete(c.snapshot, "errorCode")
		c.snapshot["error"] = nil
	} else {
		c.snapshot = result{"kind": r.Kind, "idempotencyKey": c.key, "workspaceId": nullable(r.WorkspaceID), "agentId": id, "error": nil}
	}
	if r.Subscribe {
		c.submitter = p
	}
	save := func(phase string) bool {
		if c.save(a, phase) != nil {
			fail("storage_error")
			return false
		}
		return true
	}
	finish := func(stage, code, msg string) {
		phase := "completed"
		if msg != "" {
			phase = "failed"
			c.snapshot["failedStage"], c.snapshot["errorCode"], c.snapshot["error"] = stage, code, msg
		}
		if save(phase) && a.peers[p] && (in == nil && a.caller(p).can("workspace.manage") || in != nil && a.caller(p).can("workspace.write")) {
			c.respond(p, r)
		}
	}
	if !retry && !save("accepted") {
		return true
	}
	d := directoryRequest{Type: "fetch_workspace_request", WorkspaceID: r.WorkspaceID}
	if r.Kind == "workspace" && !retry {
		if json.Unmarshal(raw, &d) != nil {
			finish("workspace", "invalid_request", "Invalid workspace")
			return true
		}
		d.Agent = nil
		d.WorkspaceID = r.WorkspaceID
	} else if r.WorkspaceID == "" {
		if !caller.can("workspace.manage") {
			finish("workspace", "permission_denied", "Workspace management required")
			return true
		}
		// Creating an agent without an explicit workspace provisions a new
		// one. Reusing an existing checkout here can mix background and
		// foreground work, even when the directory is identical.
		d.Type = "workspace.create.request"
		d.Source.Kind, d.Source.Path = "directory", in.Config.Cwd
		d.Background = &in.Background
	}
	w, e := a.directory(p, d)
	if e != nil && d.Type == "workspace.create.request" && d.Source.Kind == "worktree" && e != denied {
		if code, msg, ok := strings.Cut(e.Error(), ": "); ok && !strings.ContainsAny(code, " /\\") {
			finish("workspace", code, msg)
			return true
		}
	}
	if e != nil || w["workspace"] == nil {
		finish("workspace", "workspace_not_found", "Workspace not found")
		return true
	}
	ws := w["workspace"].(result)
	c.snapshot["workspace"], c.snapshot["workspaceId"] = ws, ws["id"]
	if !save("workspace_ready") {
		return true
	}
	if in == nil {
		finish("", "", "")
		return true
	}
	if _, e = a.providerLaunch(in.Config.Provider); e != nil {
		finish("agent", "provider_unavailable", e.Error())
		return true
	}
	if mode := in.Config.ModeID; a.codexInstance(in.Config.Provider) && mode != "" && mode != "auto" && mode != "read-only" {
		finish("agent", "provider_options_invalid", "Unsupported Codex approval mode")
		return true
	}
	if in.Labels[parentAgentLabel] != "" || in.Labels[parentHostLabel] != "" {
		finish("agent", "invalid_request", "Parent is managed by delegation")
		return true
	}
	if e = in.validate(); e != nil {
		finish("agent", "provider_options_invalid", e.Error())
		return true
	}
	if _, e = a.loadAgent(in.AgentID); !errors.Is(e, sql.ErrNoRows) {
		finish("agent", "agent_exists", "Agent already exists")
		return true
	}
	run := &agentRun{systemPrompt: in.Config.SystemPrompt, a: a, owner: caller, agent: agentSnapshot(in, ws), text: in.InitialPrompt, messageID: in.ClientMessageID}
	var valid bool
	run.attachments, valid = a.prepareAttachments(p, str(ws["id"]), in.Attachments, in.Images)
	if !valid {
		finish("agent", "invalid_attachment", "Invalid attachment")
		return true
	}
	run.receipt = messageContent(run.text, in.Attachments, in.Images)
	run.registered = func() error {
		c.snapshot["agent"] = run.agent
		return c.save(a, "agent_ready")
	}
	a.runAgent(run, true, func(err error) {
		defer func() {
			if c.snapshot["phase"] == "completed" || c.snapshot["phase"] == "failed" {
				for _, reply := range run.creationReplies {
					reply(c)
				}
			}
			run.creationReplies = nil
		}()
		if run.agent["persistence"] == nil {
			finish("agent", "unknown", err.Error())
			return
		}
		if err != nil && run.agent["status"] != "error" {
			run.fail(err.Error())
		}
		if err == nil && run.text != "" && !save("prompt_started") {
			return
		}
		finish("", "", "")
	})
	return true
}
