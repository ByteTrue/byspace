package daemon

import (
	"crypto/rand"
	"encoding/json"
	"time"
)

// Approval is bound to the private peer that answered the agent prompt.
// The native window confirms the exact visible target, then asks for a
// final policy check before touching it. Neither frame goes to Expo.
type browserCall struct {
	id        string
	run       *agentRun
	request   codexMessage
	timer     *time.Timer
	confirmed bool
}

func (r *agentRun) offerBrowser(p *peer, m codexMessage) bool {
	if !p.private || p.account != "owner" || !r.a.caller(p).can("workspace.write") {
		return r.toolReply(m, nil, "Approve in the local desktop window with the visible test tab")
	}
	if p.browser != nil {
		return r.toolReply(m, nil, "Workspace browser busy")
	}
	call := &browserCall{id: rand.Text(), run: r, request: m}
	p.browser = call
	call.timer = time.AfterFunc(45*time.Second, func() {
		r.a.mu.Lock()
		defer r.a.mu.Unlock()
		if p.browser == call {
			p.finishBrowser("", "Workspace browser timed out")
		}
	})
	args := object(m.Params["arguments"])
	p.offer(outbound{frame: result{"type": "desktop.browser", "message": result{
		"id": call.id, "serverId": r.a.serverID, "agentId": r.agent["id"], "workspaceId": r.agent["workspaceId"],
		"command": m.Params["tool"], "browserId": args["browserId"], "ref": args["ref"], "value": args["value"],
	}}})
	return true
}
func (p *peer) browserResult(raw json.RawMessage) {
	var v struct {
		ID, Value, Error string
		Ready            bool
	}
	c := p.browser
	if !p.private || c == nil || json.Unmarshal(raw, &v) != nil || v.ID != c.id {
		return
	}
	if v.Ready && !c.confirmed && c.valid(p) {
		c.confirmed = true
		p.offer(outbound{frame: result{"type": "desktop.browser", "message": result{"id": c.id, "execute": true}}})
		return
	}
	if !c.confirmed || v.Error != "" || v.Value == "" || len(v.Value) > 650000 {
		p.finishBrowser("", "Visible test page unavailable or user cancelled")
		return
	}
	p.finishBrowser(v.Value, "")
}

func (c *browserCall) valid(p *peer) bool {
	r := c.run
	a := r.a
	return a.peers[p] && a.sessions.running[str(r.agent["id"])] == r && c.request.Params["turnId"] == object(r.agent["activeTurn"])["turnId"] && r.permitsTool(str(c.request.Params["tool"]))
}
func (p *peer) finishBrowser(value, reason string) {
	c := p.browser
	if c == nil {
		return
	}
	p.browser = nil
	c.timer.Stop()
	r := c.run
	if r.a.sessions.running[str(r.agent["id"])] != r {
		return
	}
	if !c.valid(p) {
		reason = "Browser permission expired"
	}
	name := str(c.request.Params["tool"])
	if reason == "" && name == "browser_screenshot" {
		returnImage := result{"type": "inputImage", "imageUrl": "data:image/png;base64," + value}
		r.writeResult(c.request.ID, result{"success": true, "contentItems": []result{returnImage}})
		return
	}
	key := "result"
	if name == "browser_snapshot" {
		key = "snapshot"
	}
	r.toolReply(c.request, result{key: value}, reason)
}
