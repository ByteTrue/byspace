package daemon

import "encoding/json"

// Claude multiplexes SDK MCP traffic over the control channel. The outer
// request ID routes the control reply, the inner ID belongs to JSON-RPC.
func (c *codexProcess) isClaudeMCP(p result) bool {
	req := object(p["request"])
	return c.protocol == "claude" && len(c.claudeTools) > 0 && req["subtype"] == "mcp_message" && req["server_name"] == "byspace" && str(p["request_id"]) != ""
}

func claudeMCPResponse(request string, reply result) result {
	body := result{}
	if reply != nil {
		body["mcp_response"] = reply
	}
	return result{"type": "control_response", "response": result{"subtype": "success", "request_id": request, "response": body}}
}

// Claude can ask for discovery before its own initialize response arrives.
// Tool execution is only available in the active turn handler.
func (c *codexProcess) claudeMCPInfo(p result) result {
	request := str(p["request_id"])
	msg := object(object(p["request"])["message"])
	if msg["id"] == nil {
		return claudeMCPResponse(request, nil)
	}
	reply := result{"jsonrpc": "2.0", "id": msg["id"]}
	switch msg["method"] {
	case "initialize":
		reply["result"] = result{"protocolVersion": object(msg["params"])["protocolVersion"], "capabilities": result{"tools": result{}}, "serverInfo": result{"name": "byspace", "version": "1.0.0"}}
	case "tools/list":
		reply["result"] = result{"tools": c.claudeTools}
	case "ping":
		reply["result"] = result{}
	default:
		reply["error"] = result{"code": -32601, "message": "Method unavailable"}
	}
	return claudeMCPResponse(request, reply)
}

func (r *agentRun) claudeMCP(p result) bool {
	msg := object(object(p["request"])["message"])
	if msg["method"] != "tools/call" || msg["id"] == nil {
		return !r.writeNative(r.client.claudeMCPInfo(p))
	}
	params := object(msg["params"])
	args := object(params["arguments"])
	if params["arguments"] == nil {
		args = result{}
	}
	request := str(p["request_id"])
	key, _ := json.Marshal(result{"request": request, "id": msg["id"]})
	return r.nativeSessionTool(string(key), request, str(params["name"]), args)
}

func (r *agentRun) claudeToolResult(id json.RawMessage, reply result) bool {
	var key string
	var route result
	if json.Unmarshal(id, &key) != nil || json.Unmarshal([]byte(key), &route) != nil {
		return false
	}
	out := result{"content": nativeToolContent(reply), "isError": reply["success"] != true}
	return r.writeNative(claudeMCPResponse(str(route["request"]), result{"jsonrpc": "2.0", "id": route["id"], "result": out}))
}
