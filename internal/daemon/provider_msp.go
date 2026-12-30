package daemon

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Muse uses UUIDv7 command IDs for idempotency, distinct from JSON-RPC IDs.
func museCommandID() string {
	var b [16]byte
	rand.Read(b[:])
	binary.BigEndian.PutUint64(b[:8], uint64(time.Now().UnixMilli())<<16|uint64(b[6])<<8|uint64(b[7]))
	b[6] = b[6]&15 | 0x70
	b[8] = b[8]&63 | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func (c *codexProcess) openMuse(s result) (string, error) {
	if e := c.initMSP(); e != nil {
		return "", e
	}
	mode := str(s["currentModeId"])
	if mode == "auto" || mode == "" {
		mode = "onRequest"
	}
	if mode != "onRequest" && mode != "promptUnmatched" && mode != "denyUnmatched" {
		return "", errors.New("Unsupported Muse approval mode")
	}
	id := str(object(s["persistence"])["sessionId"])
	method := "session/start"
	params := result{"commandId": museCommandID(), "config": result{"mcpServers": result{}}}
	if id != "" {
		method = "session/resume"
		params["sessionId"] = id
	} else {
		params["workspaceRoot"], params["approvalMode"] = s["cwd"], mode
		if s["model"] != nil {
			params["modelId"] = s["model"]
		}
	}
	out, e := c.request(method, params, nil)
	if e != nil {
		return "", e
	}
	session := object(out["session"])
	native := str(session["sessionId"])
	if native == "" || str(out["viewCursor"]) == "" || id != "" && id != native {
		return "", errors.New("Invalid Muse session identity")
	}
	if prev := object(session["approvalMode"])["mode"]; prev != mode && prev != nil {
		if _, e = c.request("session/setApprovalMode", result{"commandId": museCommandID(), "sessionId": native, "mode": mode}, nil); e != nil {
			return "", e
		}
	}
	if s["model"] != nil && s["model"] != session["modelId"] {
		if _, e = c.request("session/setModel", result{"commandId": museCommandID(), "sessionId": native, "model": result{"providerId": session["providerId"], "modelId": s["model"]}}, nil); e != nil {
			return "", e
		}
	} else {
		s["model"] = session["modelId"]
	}
	s["availableModes"], s["currentModeId"] = museModes, mode
	s["capabilities"] = result{"supportsStreaming": true, "supportsSessionPersistence": true, "supportsDynamicModes": true, "supportsMcpServers": false, "supportsReasoningStream": true, "supportsToolInvocations": true}
	return native, nil
}
func (c *codexProcess) musePrompt(id string, blocks []result, input result) (result, error) {
	var lines []string
	for _, block := range blocks {
		if block["type"] == "text" {
			lines = append(lines, str(block["text"]))
		}
	}
	params := result{"commandId": museCommandID(), "sessionId": id, "input": blocks, "displayText": strings.Join(lines, "\n"), "ifBusy": "queue"}
	if input["effort"] != nil {
		params["reasoningEffort"] = input["effort"]
	}
	out, e := c.request("turn/start", params, func(m codexMessage) { c.buffered = append(c.buffered, m) })
	if e != nil {
		return nil, e
	}
	if str(out["turnId"]) == "" || out["disposition"] != "started" {
		return nil, errors.New("Muse did not start the turn")
	}
	return result{"turn": result{"id": out["turnId"]}}, nil
}
func (r *agentRun) acceptMuse(m codexMessage) bool {
	p := m.Params
	if p["sessionId"] != nil && p["sessionId"] != object(r.agent["persistence"])["sessionId"] {
		return false
	}
	if m.Method == "" {
		if m.Error != nil && (r.control == nil || r.control.id != string(m.ID)) {
			r.fail(m.Error.Message)
			return true
		}
		return r.accept(m)
	}
	switch m.Method {
	case "approval/requested", "approval/updated":
		if str(p["approvalId"]) == "" {
			r.fail("Invalid Muse approval")
			return true
		}
		if _, ok := r.pending["permission-"+str(p["approvalId"])]; ok {
			r.clearMuseApproval(p)
		}
		m.Method = "approval/requested"
		if !r.ask(m) {
			r.fail("Could not request Muse approval")
			return true
		}
	case "approval/resolved":
		r.clearMuseApproval(p)
	case "item/delta":
		method := "item/agentMessage/delta"
		if p["field"] == "reasoning" {
			method = "item/reasoning/textDelta"
		}
		return r.accept(codexMessage{Method: method, Params: p})
	case "item/completed":
		v := object(p["item"])
		if v["kind"] == "agentMessage" {
			return r.accept(codexMessage{Method: m.Method, Params: result{"item": result{"type": "agentMessage", "id": v["itemId"], "text": v["text"]}}})
		}
	case "turn/completed":
		status := "completed"
		if p["terminal"] == "cancelled" {
			status = "interrupted"
		} else if p["error"] != nil || p["terminal"] == "failed" {
			status = "failed"
		}
		return r.accept(codexMessage{Method: m.Method, Params: result{"turn": result{"id": p["turnId"], "status": status, "error": p["error"]}}})
	}
	return false
}

func (c *codexProcess) initMSP() error {
	hello, e := c.request("initialize", result{"clientInfo": result{"name": "byspace", "version": "1"}, "capabilities": result{"experimentalApi": true, "requestedCapabilities": []string{"sessionMcp", "sessionListStream"}}}, nil)
	if e != nil {
		return e
	}
	if str(object(hello["schema"])["fingerprint"]) == "" {
		return errors.New("Invalid MSP handshake")
	}
	c.send <- result{"method": "initialized", "params": result{}}
	return nil
}

func museChoice(params result, allow bool) string {
	for _, decision := range []string{"approved", "denied", "abort"} {
		if (decision == "approved") != allow {
			continue
		}
		for _, v := range array(params["availableChoices"]) {
			choice := object(v)
			if choice["scope"] == "once" && choice["decision"] == decision {
				return str(choice["choiceId"])
			}
		}
	}
	return ""
}
func (r *agentRun) clearMuseApproval(p result) {
	id := "permission-" + str(p["approvalId"])
	if _, ok := r.pending[id]; !ok {
		return
	}
	delete(r.pending, id)
	pending := []result{}
	for _, item := range r.agent["pendingPermissions"].([]result) {
		if item["id"] != id {
			pending = append(pending, item)
		}
	}
	r.agent["pendingPermissions"] = pending
	if len(pending) == 0 {
		r.agent["requiresAttention"], r.agent["attentionReason"] = false, nil
	}
	if r.a.commitAgent(r.agent, nil, false) != nil {
		r.client.cancel()
	}
}
