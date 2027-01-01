package daemon

func (r *agentRun) acceptClaude(m codexMessage) bool {
	p := m.Params
	if id := str(p["session_id"]); id != "" && id != object(r.agent["persistence"])["sessionId"] {
		r.fail("Claude session mismatch")
		return true
	}
	switch m.Method {
	case "rate_limit_event":
		r.observeQuota("claude", DecodeUsageObservation("claude", p))
	case "control_request":
		if r.client.isClaudeMCP(p) {
			return r.claudeMCP(p)
		}
		req := object(p["request"])
		if req["subtype"] != "can_use_tool" {
			return !r.writeNative(result{"type": "control_response", "response": result{"subtype": "error", "request_id": p["request_id"], "error": "Unsupported request"}})
		}
		input := object(req["input"])
		// Only our own registered SDK tools are routed back here for approval.
		// No permission is carried over to the subsequent tools/call request.
		for _, tool := range r.client.claudeTools {
			name := str(tool["name"])
			if req["tool_name"] == "mcp__byspace__"+name {
				decision := "deny"
				if r.allowed[name] && r.permitsTool(name) {
					decision = "allow"
				}
				return !r.writeNative(r.nativeAnswer(result{"request": p["request_id"], "name": req["tool_name"], "input": input}, result{"behavior": decision}))
			}
		}
		var questions []any
		if req["tool_name"] == "AskUserQuestion" {
			// The shared form supplies Other. Keep the original tool input for Claude.
			for _, item := range array(input["questions"]) {
				questions = append(questions, combineProvider(object(item), result{"allowOther": true}))
			}
		}
		return r.nativePermission(str(p["request_id"]), str(req["tool_name"]), input, questions, "")
	case "stream_event":
		event := object(p["event"])
		if event["type"] == "message_start" {
			r.nativeMessageID = str(object(event["message"])["id"])
			if r.nativeMessageID == "" {
				r.nativeMessageID = newAgentID()
			}
		}
		if event["type"] == "content_block_delta" {
			delta := object(event["delta"])
			switch delta["type"] {
			case "text_delta":
				return r.nativeText(str(delta["text"]), false)
			case "thinking_delta":
				return r.nativeText(str(delta["thinking"]), true)
			}
		}
	case "assistant", "user":
		id := str(object(p["message"])["id"])
		if id == "" {
			id = r.nativeMessageID
		}
		if id == "" {
			id = str(object(r.agent["activeTurn"])["turnId"])
		}
		streamed := r.streamed[id]
		for _, raw := range array(object(p["message"])["content"]) {
			b := object(raw)
			if b["type"] == "tool_use" && r.nativeTool(str(b["id"]), str(b["name"]), b["input"], nil, "running") {
				return true
			}
			if b["type"] == "tool_result" {
				status := "completed"
				if b["is_error"] == true {
					status = "failed"
				}
				if r.nativeTool(str(b["tool_use_id"]), "", nil, b["content"], status) {
					return true
				}
			}
			if m.Method == "assistant" && !streamed && b["type"] == "text" && r.nativePart(id, str(b["text"]), false) {
				return true
			}
		}
	case "result":
		if (p["is_error"] == true || p["subtype"] != "success") && r.control == nil {
			r.fail("Claude turn failed: " + str(p["subtype"]))
			return true
		}
		return r.nativeEnd("completed")
	}
	return false
}
