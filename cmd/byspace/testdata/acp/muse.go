package main

import (
	"encoding/json"
	"os"
)

func serveMuse() {
	if len(os.Args) != 2 || os.Args[1] != "serve" {
		os.Exit(2)
	}
	enc, dec := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	send := func(v obj) { v["jsonrpc"] = "2.0"; enc.Encode(v) }
	resumed := false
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
			if p["capabilities"].(obj)["experimentalApi"] != true {
				os.Exit(4)
			}
			out = obj{"schema": obj{"fingerprint": "sha256:e0e163db6ccf00dbe68402ce55d6319b3edc33c421f31e9583b587b2de8a118f"}}
		case "initialized":
			continue
		case "model/list":
			out = obj{"models": []obj{{"modelId": "msp-local", "providerId": "demo", "displayLabel": "Demo model", "isDefault": true, "variants": []string{"medium"}}}}
		case "session/list":
			out = obj{"sessions": []obj{{"sessionId": "past", "workspaceRoot": historyDirectory(p, "workspaceRoot"), "title": "Past", "updatedAt": "2026-05-01T10:00:00Z", "modelId": "fast"}}, "nextCursor": nil}
		case "session/start", "session/resume":
			if p["sessionId"] == "past" {
				out = obj{"viewCursor": "ok", "session": obj{"sessionId": "past", "providerId": "demo", "modelId": "fast"}, "history": obj{"mode": "full", "items": []obj{{"kind": "userMessage", "text": "Hello", "itemId": "a", "status": "completed", "revision": 1}, {"kind": "agentMessage", "text": "World", "itemId": "b", "status": "completed", "revision": 1}}}}
				break
			}
			if p["commandId"] == nil || p["config"].(obj)["mcpServers"] == nil {
				os.Exit(5)
			}
			if m["method"] == "session/resume" {
				if p["sessionId"] != "native" {
					os.Exit(6)
				}
				resumed = true
			} else if cwd, _ := os.Getwd(); p["workspaceRoot"] != cwd || p["approvalMode"] != "onRequest" {
				os.Exit(7)
			}
			out = obj{"session": obj{"sessionId": "native", "providerId": "demo", "modelId": "fast", "approvalMode": obj{"mode": "onRequest"}}, "viewCursor": "ok"}
		case "approval/decide":
			if p["choiceId"] != "no" || p["sessionId"] != "native" || p["approvalId"] != "choice" || p["commandId"] == nil {
				os.Exit(10)
			}
			send(obj{"id": m["id"], "result": obj{}})
			send(obj{"method": "item/delta", "params": obj{"itemId": "reply", "delta": "Denied"}})
			send(obj{"method": "turn/completed", "params": obj{"turnId": "t", "terminal": "completed"}})
			continue
		case "turn/interrupt":
			if p["turnId"] != "t" || p["sessionId"] != "native" || p["commandId"] == nil {
				os.Exit(11)
			}
			send(obj{"id": m["id"], "result": obj{}})
			send(obj{"method": "turn/completed", "params": obj{"turnId": "t", "terminal": "cancelled"}})
			continue
		case "turn/start":
			if p["commandId"] == nil || p["sessionId"] != "native" || p["input"].([]any)[0].(obj)["text"] != p["displayText"] {
				os.Exit(8)
			}
			text := "Hello"
			if resumed {
				text = "Resumed"
			}
			send(obj{"id": m["id"], "result": obj{"turnId": "t", "disposition": "started"}})
			switch p["displayText"] {
			case "permission":
				send(obj{"method": "approval/requested", "params": obj{"approvalId": "choice", "toolName": "Review", "subject": obj{"kind": "command", "command": "review"}, "availableChoices": []obj{{"decision": "denied", "choiceId": "no", "scope": "once", "label": "No"}}}})
				continue
			case "hold":
				continue
			case "exit":
				os.Exit(20)
			}
			send(obj{"method": "item/delta", "params": obj{"itemId": "response", "delta": text}})
			send(obj{"method": "turn/completed", "params": obj{"turnId": "t", "terminal": "completed"}})
			continue
		default:
			os.Exit(9)
		}
		send(obj{"id": m["id"], "result": out})
	}
}
