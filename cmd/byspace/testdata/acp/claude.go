package main

import (
	"encoding/json"
	"os"
	"slices"
)

func serveClaude() {
	if arg("--input-format") != "stream-json" || arg("--output-format") != "stream-json" || !slices.Contains(os.Args, "--permission-prompt-tool=stdio") || arg("--permission-mode") != "default" {
		return
	}
	id := arg("--session-id")
	if id == "" {
		id = arg("--resume")
	}
	enc, dec := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	finish := func(text string) {
		enc.Encode(obj{"type": "assistant", "session_id": id, "message": obj{"role": "assistant", "content": []obj{{"type": "text", "text": text}}}})
		enc.Encode(obj{"type": "result", "subtype": "success", "result": text, "session_id": id})
	}
	for {
		var m obj
		if dec.Decode(&m) != nil || m["jsonrpc"] != nil {
			return
		}
		switch m["type"] {
		case "control_request":
			if m["request"].(obj)["subtype"] == "interrupt" {
				enc.Encode(obj{"type": "result", "subtype": "error_during_execution", "is_error": true, "session_id": id})
				continue
			}
			enc.Encode(obj{"type": "control_response", "response": obj{"subtype": "success", "request_id": m["request_id"], "response": obj{"commands": []obj{{"name": "example", "description": "Example"}}, "models": []obj{{"value": "fast", "displayName": "Fast"}}}}})
		case "control_response":
			response := m["response"].(obj)
			if response["request_id"] == "ask" {
				choice := response["response"].(obj)
				if choice["behavior"] == "deny" {
					finish(choice["message"].(string))
					continue
				}
				input := choice["updatedInput"].(obj)
				for _, question := range input["questions"].([]any) {
					if _, ok := question.(obj)["allowOther"]; ok {
						return
					}
				}
				raw, _ := json.Marshal(input["answers"])
				finish(string(raw))
				continue
			}
			if response["request_id"] != "request" || response["response"].(obj)["behavior"] != "deny" {
				return
			}
			finish("Denied")
		case "user":
			if arg("--model") != "fast" || id == "" {
				return
			}
			text := m["message"].(obj)["content"].([]any)[0].(obj)["text"]
			switch text {
			case "adjust":
				if m["priority"] != "next" || m["uuid"] == nil {
					return
				}
				finish("Adjusted")
				continue
			case "deny pending":
				if m["priority"] != "next" || m["uuid"] == nil {
					return
				}
				continue
			case "split":
				for _, mid := range []string{"first", "second"} {
					enc.Encode(obj{"type": "stream_event", "session_id": id, "event": obj{"type": "message_start", "message": obj{"id": mid}}})
					enc.Encode(obj{"type": "stream_event", "session_id": id, "event": obj{"type": "content_block_delta", "delta": obj{"type": "text_delta", "text": "Reply " + mid}}})
					enc.Encode(obj{"type": "assistant", "session_id": id, "message": obj{"id": mid, "role": "assistant", "content": []obj{{"type": "text", "text": "Reply " + mid}}}})
				}
				enc.Encode(obj{"type": "result", "subtype": "success", "session_id": id})
				continue
			case "details":
				enc.Encode(obj{"type": "assistant", "session_id": id, "message": obj{"role": "assistant", "content": []obj{{"type": "tool_use", "id": "call_example", "name": "read", "input": obj{"path": "sample"}}}}})
				enc.Encode(obj{"type": "user", "session_id": id, "message": obj{"role": "user", "content": []obj{{"type": "tool_result", "tool_use_id": "call_example", "content": "example"}}}})
			case "hold":
				continue
			case "exit":
				return
			case "questions":
				enc.Encode(obj{"type": "control_request", "request_id": "ask", "request": obj{"subtype": "can_use_tool", "tool_name": "AskUserQuestion", "input": obj{"questions": questions("multiSelect")}, "tool_use_id": "test"}})
				continue
			case "permission":
				enc.Encode(obj{"type": "control_request", "request_id": "request", "request": obj{"subtype": "can_use_tool", "tool_name": "Write", "input": obj{"file_path": "note.txt"}, "tool_use_id": "test"}})
				continue
			}
			if text == "again" {
				if arg("--resume") != id {
					return
				}
				finish("Resumed")
			} else {
				finish("Hello")
			}
		default:
			return
		}
	}
}
