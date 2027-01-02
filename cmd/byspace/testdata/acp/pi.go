package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func arg(key string) string {
	i := slices.Index(os.Args, key)
	if i < 0 || i+1 >= len(os.Args) {
		return ""
	}
	return os.Args[i+1]
}
func servePi(name string) {
	if name == "omp" && (arg("--mode") != "rpc-ui" || arg("--approval-mode") != "always-ask") || name == "pi" && (arg("--mode") != "rpc" || !strings.HasPrefix(arg("--tools")+",", "read,grep,find,ls,")) {
		return
	}
	enc, dec := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	dir := filepath.Join(os.Getenv("HOME"), "."+name, "agent", "sessions")
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	file := filepath.Join(dir, "session.jsonl")
	if name == "pi" && arg("--extension") != "" {
		enc.Encode(obj{"type": "extension_ui_request", "method": "setStatus", "id": "guard", "statusKey": "byspace.confirm", "statusText": "ready"})
	}
	auto := true
	profiles := false
	if os.WriteFile(file, nil, 0600) != nil {
		return
	}
	for {
		var m obj
		if dec.Decode(&m) != nil || m["jsonrpc"] != nil {
			return
		}
		reply := func(data obj) {
			enc.Encode(obj{"type": "response", "success": true, "id": m["id"], "command": m["type"], "data": data})
		}
		switch m["type"] {
		case "set_host_tools":
			if name != "omp" {
				return
			}
			profiles = false
			for _, v := range m["tools"].([]any) {
				d := v.(obj)
				if d["name"] == "list_profiles" && d["loadMode"] == "essential" && d["parameters"].(obj)["type"] == "object" {
					profiles = true
				}
			}
			reply(nil)
		case "host_tool_result":
			if name != "omp" || m["id"] != "host-id" {
				return
			}
			res := m["result"].(obj)
			if res["isError"] != m["isError"] {
				return
			}
			text := res["content"].([]any)[0].(obj)["text"]
			enc.Encode(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": text}})
			enc.Encode(obj{"type": "agent_end", "isTerminal": true})
		case "get_available_models":
			for i := 0; i < 250; i++ {
				if _, err := os.Stat("fixture-hold-models"); err != nil {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if _, err := os.Stat("fixture-unconfigured"); err == nil {
				reply(obj{"models": []obj{}})
				continue
			}
			reply(obj{"models": []obj{{"id": "fast", "name": "Demo: Fast", "provider": "demo", "reasoning": true, "thinkingLevelMap": obj{"medium": nil, "max": "max"}, "thinking": obj{"efforts": []string{"low", "persistent"}, "defaultLevel": "persistent"}}}})
		case "get_state":
			reply(obj{"sessionId": "private", "sessionFile": file, "isStreaming": false, "isCompacting": false, "messageCount": 0, "queuedMessageCount": 0, "autoCompactionEnabled": auto})
		case "set_auto_compaction":
			auto = m["enabled"].(bool)
			reply(nil)
		case "handoff":
			if name != "omp" || m["customInstructions"] != "implement" {
				return
			}
			reply(nil)
		case "compact":
			if m["customInstructions"] == "slow" {
				continue
			}
			if m["customInstructions"] == nil {
				enc.Encode(obj{"type": "response", "command": "compact", "id": m["id"], "success": false, "error": "Nothing to compact (session too small)"})
				continue
			}
			if m["customInstructions"] != "retain notes" {
				return
			}
			reply(nil)
		case "get_commands", "get_available_commands":
			reply(obj{"commands": []obj{{"name": "example", "description": "Example", "source": "skill"}}})
		case "abort":
			reply(nil)
			enc.Encode(obj{"type": "agent_end"})
		case "steer":
			if m["message"] == "late request" {
				enc.Encode(obj{"type": "extension_ui_request", "id": "request", "method": "confirm", "title": "Continue?"})
				reply(nil)
				continue
			}
			if m["message"] != "adjust" && m["message"] != "deny pending" {
				return
			}
			reply(nil)
			if m["message"] == "adjust" {
				enc.Encode(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "Adjusted"}})
				enc.Encode(obj{"type": "agent_end"})
			}
		case "extension_ui_response":
			if m["id"] == "question-ui" && m["value"] == "" {
				m["value"] = "Skipped"
			}
			if m["id"] == "tool-ui" || m["id"] == "question-ui" {
				enc.Encode(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": m["value"]}})
				enc.Encode(obj{"type": "agent_end"})
				continue
			}
			if m["id"] != "request" || name == "omp" && m["value"] != "Deny" || name == "pi" && m["confirmed"] != false {
				return
			}
			enc.Encode(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "Denied"}})
			enc.Encode(obj{"type": "agent_end"})
		case "prompt":
			if arg("--model") != "fast" && !(arg("--model") == "demo/fast" && (m["message"] == "input" || m["message"] == "editor")) {
				return
			}
			if m["message"] == "now" || m["message"] == "later" {
				if name != "omp" || m["message"] == "now" && m["streamingBehavior"] != "steer" || m["message"] == "later" && m["streamingBehavior"] != "followUp" {
					return
				}
				reply(nil)
				continue
			}
			reply(nil)
			switch m["message"] {
			case "profiles", "cancel profiles":
				if name == "omp" {
					if !profiles {
						enc.Encode(obj{"type": "agent_end", "isTerminal": true})
						continue
					}
					enc.Encode(obj{"type": "host_tool_call", "id": "host-id", "toolCallId": "profiles-call", "toolName": "list_profiles", "arguments": obj{}})
					if m["message"] == "cancel profiles" {
						enc.Encode(obj{"type": "host_tool_cancel", "targetId": "host-id", "id": "cancel-1"})
					}
					continue
				}
				b, e := os.ReadFile(arg("--extension"))
				if e != nil || !strings.Contains(string(b), "list_profiles") || !slices.Contains(strings.Split(arg("--tools"), ","), "list_profiles") {
					enc.Encode(obj{"type": "agent_end"})
					continue
				}
				enc.Encode(obj{"type": "extension_ui_request", "method": "input", "title": "BySpace session tool", "placeholder": `{"callId":"tool-1","tool":"list_profiles","arguments":{}}`, "id": "tool-ui"})
				continue
			case "split":
				for _, mid := range []string{"first", "second"} {
					enc.Encode(obj{"type": "message_start", "message": obj{"role": "assistant"}})
					enc.Encode(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "Reply " + mid}})
				}
				enc.Encode(obj{"type": "agent_end"})
				continue
			case "input", "editor":
				enc.Encode(obj{"type": "extension_ui_request", "id": "question-ui", "method": m["message"], "title": "Notes", "placeholder": "Optional comment"})
				continue
			case "details":
				enc.Encode(obj{"type": "tool_execution_start", "toolName": "read", "args": obj{"path": "sample"}, "toolCallId": "call_example"})
				enc.Encode(obj{"type": "tool_execution_end", "toolName": "read", "result": obj{"content": []obj{{"type": "text", "text": "example"}}}, "toolCallId": "call_example"})
			case "hold":
				continue
			case "exit":
				return
			case "permission":
				if name == "omp" {
					enc.Encode(obj{"type": "extension_ui_request", "id": "request", "method": "select", "options": []string{"Approve Once", "Always Approve", "Deny"}, "title": "Allow tool: write\nfile.txt"})
				} else {
					enc.Encode(obj{"type": "extension_ui_request", "id": "request", "method": "confirm", "title": "Continue?"})
				}
				continue
			}
			text := "Hello"
			if m["message"] == "again" {
				if arg("--session") != file {
					return
				}
				text = "Resumed"
			}
			if name == "omp" {
				enc.Encode(obj{"type": "agent_end", "isTerminal": false, "awaitingAsyncWork": true})
			}
			enc.Encode(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": text}})
			if name == "pi" {
				enc.Encode(obj{"type": "agent_end", "willRetry": false})
				enc.Encode(obj{"type": "agent_settled"})
			} else {
				enc.Encode(obj{"type": "agent_end", "isTerminal": true})
			}
		default:
			return
		}
	}
}
