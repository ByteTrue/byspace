package daemon

import (
	"encoding/json"
	"strings"
)

// Both native protocols identify the call, but the daemon owns the
// association between the provider process, session and current turn.
func (r *agentRun) nativeSessionTool(id, callID, name string, args result) bool {
	key, _ := json.Marshal(id)
	thread := str(object(r.agent["persistence"])["sessionId"])
	turn := str(object(r.agent["activeTurn"])["turnId"])
	m := codexMessage{Method: "item/tool/call", ID: key, Params: result{"callId": callID, "tool": name, "arguments": args, "threadId": thread, "turnId": turn}}
	if id == "" || thread == "" || turn == "" {
		return !r.toolReply(m, nil, "No active tool request")
	}
	for _, pending := range r.pending {
		if string(pending.ID) == string(key) {
			return false
		}
		if pending.Params["callId"] == callID {
			return !r.toolReply(m, nil, "Duplicate tool call")
		}
	}
	return !r.ask(m)
}

func (c *codexProcess) setOmpTools(tools []result) error {
	defs := make([]result, 0, len(tools))
	for _, tool := range tools {
		defs = append(defs, result{"name": tool["name"], "description": tool["description"], "parameters": tool["inputSchema"], "loadMode": "essential"})
	}
	_, err := c.exchange(result{"type": "set_host_tools", "tools": defs})
	return err
}

func (r *agentRun) ompTool(method string, p result) bool {
	if method == "host_tool_call" {
		return r.nativeSessionTool(str(p["id"]), str(p["toolCallId"]), str(p["toolName"]), object(p["arguments"]))
	}
	return r.cancelSessionTool(str(p["targetId"]))
}
func (r *agentRun) cancelSessionTool(targetID string) bool {
	target, _ := json.Marshal(targetID)
	for id, m := range r.pending {
		if m.Method == "item/tool/call" && string(m.ID) == string(target) {
			return !r.answer(nil, id, result{"behavior": "deny", "message": "Provider cancelled the request"})
		}
	}
	return false
}

func nativeToolContent(reply result) []result {
	items, _ := reply["contentItems"].([]result)
	content := make([]result, 0, len(items))
	for _, item := range items {
		if item["type"] == "inputImage" {
			content = append(content, result{"type": "image", "mimeType": "image/png", "data": strings.TrimPrefix(str(item["imageUrl"]), "data:image/png;base64,")})
		} else {
			content = append(content, result{"type": "text", "text": item["text"]})
		}
	}
	return content
}
func (r *agentRun) ompToolResult(id json.RawMessage, reply result) bool {
	content := nativeToolContent(reply)
	failed := reply["success"] != true
	return r.writeNative(result{"type": "host_tool_result", "id": id, "result": result{"content": content, "isError": failed}, "isError": failed})
}
