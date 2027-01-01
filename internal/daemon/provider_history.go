package daemon

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// Re-check the requested handle against the tool's own workspace-scoped list.
// A handle alone never authorizes reading a different project's history.
func (c *codexProcess) toolHistory(cwd, handle string) (result, []historyItem, error) {
	msp := c.protocol == "MSP"
	field := "cwd"
	if msp {
		if e := c.initMSP(); e != nil {
			return nil, nil, e
		}
		field = "workspaceRoot"
	} else {
		if e := c.initACP(); e != nil {
			return nil, nil, e
		}
		if object(c.caps["sessionCapabilities"])["list"] == nil {
			return nil, nil, errors.New("ACP session listing unavailable")
		}
	}
	params := result{}
	if cwd != "" {
		params[field] = cwd
	}
	if msp {
		params["limit"], params["cursor"] = 200, nil
	}
	var sessions []any
	for page := 0; page < 32; page++ {
		reply, e := c.request("session/list", params, nil)
		if e != nil {
			return nil, nil, e
		}
		for _, raw := range array(reply["sessions"]) {
			v := object(raw)
			id := str(v["sessionId"])
			dir := str(v[field])
			if dir == "" || cwd != "" && dir != cwd || id == "" || len(id) > 1024 {
				continue
			}
			if handle != "" && handle == id {
				return c.importToolSession(cwd, id)
			}
			when, _ := time.Parse(time.RFC3339Nano, str(v["updatedAt"]))
			sessions = append(sessions, result{"cwd": dir, "id": id, "preview": str(v["title"]), "updatedAt": float64(when.Unix())})
		}
		if str(reply["nextCursor"]) == "" {
			break
		}
		params["cursor"] = reply["nextCursor"]
	}
	if handle != "" {
		return nil, nil, errors.New("Provider session not found in this workspace")
	}
	slices.SortStableFunc(sessions, func(a, b any) int { return int(object(b)["updatedAt"].(float64) - object(a)["updatedAt"].(float64)) })
	return result{"data": sessions}, nil, nil
}
func (c *codexProcess) importToolSession(cwd, id string) (result, []historyItem, error) {
	var items []historyItem
	turn := newAgentID()
	add := func(kind, text string) {
		if text == "" {
			return
		}
		if kind == "user_message" {
			turn = newAgentID()
		}
		items = append(items, historyItem{turn: turn, id: newAgentID(), kind: kind, text: text})
	}
	if c.protocol == "MSP" {
		out, e := c.request("session/resume", result{"sessionId": id, "commandId": museCommandID(), "config": result{"mcpServers": result{}}}, nil)
		if e != nil {
			return nil, nil, e
		}
		if object(out["session"])["sessionId"] != id {
			return nil, nil, errors.New("Muse session mismatch")
		}
		for _, raw := range array(object(out["history"])["items"]) {
			item := object(raw)
			switch item["kind"] {
			case "userMessage":
				add("user_message", str(item["text"]))
			case "agentMessage":
				add("assistant_message", str(item["text"]))
			}
		}
	} else {
		if c.caps["loadSession"] != true {
			return nil, nil, errors.New("Provider lacks session/load")
		}
		var kind string
		var text strings.Builder
		_, e := c.request("session/load", result{"cwd": cwd, "sessionId": id, "mcpServers": []result{}}, func(m codexMessage) {
			if m.ID != nil {
				c.cancel()
				return
			}
			if m.Method != "session/update" || m.Params["sessionId"] != id {
				return
			}
			v := object(m.Params["update"])
			content := object(v["content"])
			if content["type"] != "text" {
				return
			}
			next := ""
			switch v["sessionUpdate"] {
			case "user_message_chunk":
				next = "user_message"
			case "agent_message_chunk":
				next = "assistant_message"
			default:
				return
			}
			if kind != next {
				add(kind, text.String())
				text.Reset()
				kind = next
			}
			text.WriteString(str(content["text"]))
		})
		if e != nil {
			return nil, nil, e
		}
		add(kind, text.String())
	}
	return nil, items, nil
}
