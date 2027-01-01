// Isolated protocol peer. No actual tool execution, network or credentials.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type obj = map[string]any

func historyDirectory(p obj, key string) any {
	if dir, ok := p[key]; ok {
		return dir
	}
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), "history-cwd"))
	return string(b)
}

func main() {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if len(os.Args) > 1 && os.Args[1] == "--fixture-prefix" {
		if os.Getenv("BYSPACE_TEST_PROFILE") != name {
			os.Exit(77)
		}
		os.Args = append(os.Args[:1], os.Args[2:]...)
	} else if os.Getenv("BYSPACE_TEST_PROFILE") != "" {
		os.Exit(77)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(os.Args[0]), "expect-host-home")); err == nil && os.Getenv("HOME") != filepath.Dir(os.Args[0]) {
		os.Exit(78)
	}
	if len(os.Args) > 1 {
		args := strings.Join(os.Args[1:], " ")
		if args == "auth login" && (name == "claude" || name == "opencode") {
			os.Stdout.WriteString("local login\n")
			return
		}
		if args == "update" || args == "upgrade" || strings.HasPrefix(args, "update ") {
			expected := map[string]string{"pi": "update --self", "omp": "update", "claude": "update", "opencode": "upgrade", "copilot": "update"}
			if expected[name] != args || os.Getenv("HOME") == "" || os.Getenv("HOME") != os.Getenv("USERPROFILE") {
				os.Exit(15)
			}
			return
		}
	}
	if name == "pi" || name == "omp" || name == "claude" {
		flag := "--append-system-prompt"
		if name == "claude" {
			flag += "-file"
		}
		if file := arg(flag); file != "" {
			b, e := os.ReadFile(file)
			if e != nil || !filepath.IsAbs(file) || strings.Contains(strings.Join(os.Args, " "), "Profile rule.") {
				os.Exit(71)
			}
			if string(b) == "Profile rule.\n\nHost rule." {
				if os.WriteFile(filepath.Join(filepath.Dir(os.Args[0]), name+"-prompt-path"), []byte(file), 0600) != nil {
					os.Exit(72)
				}
			}
		}
	}
	if name == "opencode" {
		serveOpenCode()
		return
	}
	if name == "claude" {
		serveClaude()
		return
	}
	if name == "pi" || name == "omp" {
		servePi(name)
		return
	}
	if name == "copilot" && (len(os.Args) == 1 || os.Args[1] == "update") {
		if os.Getenv("HOME") == "" || os.Getenv("HOME") != os.Getenv("USERPROFILE") {
			os.Exit(10)
		}
		if len(os.Args) == 1 {
			os.Stdout.WriteString("local login\n")
		}
		return
	}
	if name == "muse" {
		serveMuse()
		return
	}
	expect := map[string]string{"copilot": "--acp", "agy": "acp", "vibe-acp": "", "fx": "acp", "goose": "acp", "hoplite": "acp", "hermes": "acp", "approved": "acp"}
	if strings.Join(os.Args[1:], " ") != expect[name] || os.Getenv("HOME") == "" {
		os.Exit(2)
	}
	enc, dec := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	send := func(v obj) { v["jsonrpc"] = "2.0"; enc.Encode(v) }
	var prompt any
	resumed := false
	respond := func(text string) {
		send(obj{"method": "session/update", "params": obj{"sessionId": "private-session", "update": obj{"sessionUpdate": "agent_message_chunk", "content": obj{"type": "text", "text": text}}}})
		send(obj{"id": prompt, "result": obj{"stopReason": "end_turn"}})
	}
	for {
		var m obj
		if dec.Decode(&m) != nil {
			return
		}
		if m["jsonrpc"] != "2.0" {
			os.Exit(3)
		}
		p, _ := m["params"].(obj)
		out := obj{}
		switch m["method"] {
		case "initialize":
			if p["protocolVersion"] != float64(1) {
				os.Exit(4)
			}
			out = obj{"protocolVersion": 1, "agentCapabilities": obj{"sessionCapabilities": obj{"list": obj{}}, "loadSession": name != "approved", "promptCapabilities": obj{"image": true}}}
		case "_goose/unstable/providers/list":
			if name != "goose" {
				os.Exit(12)
			}
			out = obj{"entries": []obj{{"providerId": "demo", "providerName": "Demo", "configured": true, "models": []obj{{"id": "fast", "name": "Fast"}}}}}
		case "session/list":
			out = obj{"sessions": []obj{{"sessionId": "past", "title": "Old", "cwd": historyDirectory(p, "cwd"), "updatedAt": "2026-05-01T10:00:00Z"}, {"sessionId": "unlisted", "title": "Other workspace", "cwd": "other", "updatedAt": "2026-05-01T10:00:00Z"}}}
		case "session/new", "session/load":
			if p["sessionId"] == "past" {
				for _, name := range []string{"user_message_chunk", "agent_message_chunk"} {
					send(obj{"method": "session/update", "params": obj{"sessionId": "past", "update": obj{"sessionUpdate": name, "content": obj{"type": "text", "text": name}}}})
				}
				break
			}
			if cwd, _ := os.Getwd(); cwd != p["cwd"] {
				os.Exit(5)
			}
			if m["method"] == "session/load" {
				if p["sessionId"] != "private-session" {
					os.Exit(6)
				}
				resumed = true
			} else {
				out["sessionId"] = "private-session"
			}
			out["configOptions"] = []obj{{"id": "model", "category": "model", "type": "select", "currentValue": "fast", "options": []obj{{"value": "fast", "name": "Fast"}}}}
		case "session/set_config_option":
			if p["configId"] != "model" || p["value"] != "fast" {
				os.Exit(7)
			}
		case "session/prompt":
			prompt = m["id"]
			text := p["prompt"].([]any)[0].(obj)["text"]
			switch text {
			case "details":
				detail := func(u obj) {
					u["toolCallId"] = "example"
					send(obj{"method": "session/update", "params": obj{"sessionId": "private-session", "update": u}})
				}
				content := func(text string) []obj {
					return []obj{{"type": "content", "content": obj{"type": "text", "text": text}}}
				}
				switch name {
				case "hoplite":
					send(obj{"method": "_hoplite/run_phase", "params": obj{"runId": "run", "phase": "provisioning", "label": "Preparing"}})
				case "fx":
					detail(obj{"sessionUpdate": "tool_call", "title": "edit_file", "kind": "edit", "rawInput": obj{"path": "sample", "old_string": "old", "new_string": "new"}, "status": "completed"})
				case "agy":
					detail(obj{"sessionUpdate": "tool_call", "title": "run_command", "kind": "execute", "rawInput": obj{"CommandLine": "example"}, "rawOutput": obj{"output": "result"}, "status": "completed"})
				case "hermes":
					detail(obj{"sessionUpdate": "tool_call", "title": "terminal", "kind": "execute", "content": content("$ example")})
					detail(obj{"sessionUpdate": "tool_call_update", "content": content("done"), "status": "completed"})
				case "vibe-acp":
					detail(obj{"sessionUpdate": "tool_call", "title": "bash", "kind": "execute", "rawInput": obj{"command": "example"}, "content": content("one ")})
					detail(obj{"sessionUpdate": "tool_call_update", "content": content("two"), "status": "completed"})
				}
				respond("done")
			case "describe":
				image := p["prompt"].([]any)[1].(obj)
				if image["type"] != "image" || image["mimeType"] != "image/png" || image["data"] == nil {
					os.Exit(11)
				}
				send(obj{"method": "session/update", "params": obj{"sessionId": "private-session", "update": obj{"sessionUpdate": "available_commands_update", "availableCommands": []obj{{"name": "help", "description": "Help"}}}}})
				send(obj{"method": "session/update", "params": obj{"sessionId": "private-session", "update": obj{"sessionUpdate": "tool_call", "toolCallId": "look", "title": "Look", "status": "in_progress"}}})
				send(obj{"method": "session/update", "params": obj{"sessionId": "private-session", "update": obj{"sessionUpdate": "tool_call_update", "toolCallId": "look", "status": "completed"}}})
				respond("Image received")
			case "exit":
				os.Exit(20)
			case "hold":
				continue
			case "permission":
				send(obj{"id": 41, "method": "session/request_permission", "params": obj{"sessionId": "private-session", "toolCall": obj{"toolCallId": "tool-id", "title": "Review"}, "options": []obj{{"optionId": "yes", "kind": "allow_once", "name": "Yes"}, {"optionId": "never", "kind": "reject_once", "name": "No"}}}})
			default:
				if resumed {
					respond("Resumed")
				} else {
					respond("Hello")
				}
			}
			continue
		case "session/cancel":
			send(obj{"id": prompt, "result": obj{"stopReason": "cancelled"}})
			continue
		case nil:
			if m["id"] != float64(41) || m["result"].(obj)["outcome"].(obj)["optionId"] != "never" {
				os.Exit(8)
			}
			respond("Denied")
			continue
		default:
			os.Exit(9)
		}
		send(obj{"id": m["id"], "result": out})
	}
}
