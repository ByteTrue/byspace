// Offline stdio boundary fixture. No tools, shell, credentials, or network.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type obj = map[string]any

func main() {
	if len(os.Args) == 2 && os.Args[1] == "login" {
		if os.Getenv("CODEX_HOME") != os.Getenv("HOME") || filepath.Base(os.Getenv("HOME")) != "codex" {
			os.Exit(1)
		}
		fmt.Println("isolated login")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "app-server" {
		b, _ := os.ReadFile(filepath.Join("config", "local.sample"))
		if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "started"), b, 0600); err != nil {
			os.Exit(1)
		}
	}
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req struct {
			Method string
			ID     any
			Params obj
			Result obj
		}
		if dec.Decode(&req) != nil {
			return
		}
		out := obj{"id": req.ID, "result": obj{}}
		switch req.Method {
		case "model/list":
			out["result"] = obj{"data": []obj{{"id": "isolated", "model": "isolated", "displayName": "Isolated", "isDefault": true}}}
		case "initialized":
			continue
		case "thread/start", "thread/resume":
			out["result"] = obj{"thread": obj{"id": "test-thread"}}
		case "":
			if req.ID == float64(21) {
				answers := req.Result["answers"].(obj)["q"].(obj)["answers"].([]any)
				if answers[0] != "Green" {
					return
				}
				enc.Encode(obj{"method": "item/completed", "params": obj{"item": obj{"type": "fileChange", "id": "f", "status": "completed"}}})
				enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": "turn", "status": "completed"}}})
				continue
			}
			if req.Result["decision"] != "decline" {
				return
			}
			for _, ev := range []obj{
				{"method": "item/agentMessage/delta", "params": obj{"itemId": "item1", "delta": "Den"}},
				{"method": "item/agentMessage/delta", "params": obj{"itemId": "item1", "delta": "ied"}},
				{"method": "thread/tokenUsage/updated", "params": obj{"tokenUsage": obj{"last": obj{"outputTokens": 5}}}},
				{"method": "turn/completed", "params": obj{"turn": obj{"id": "turn", "status": "completed"}}},
			} {
				enc.Encode(ev)
			}
			continue
		case "turn/start":
			if a := req.Params["input"].([]any); len(a) == 2 && a[0].(obj)["text"] == "check image" && a[1].(obj)["type"] == "localImage" {
				name := a[1].(obj)["path"].(string)
				if filepath.Base(name) == "image.png" && strings.HasPrefix(filepath.Base(filepath.Dir(name)), "upload_") {
					if b, e := os.ReadFile(name); e == nil && len(b) > 4 && string(b[1:4]) == "PNG" {
						enc.Encode(obj{"id": req.ID, "error": obj{"code": -32602, "message": "Image received"}})
						continue
					}
				}
			}

			if a := req.Params["input"].([]any); len(a) == 3 && a[0].(obj)["text"] == "verify" && a[2].(obj)["text"] == "context 660" {
				_, rest, _ := strings.Cut(a[1].(obj)["text"].(string), "Path: ")
				name, _, _ := strings.Cut(rest, "\n")
				if filepath.Base(name) == "note.txt" && strings.HasPrefix(filepath.Base(filepath.Dir(name)), "upload_") {
					if b, e := os.ReadFile(name); e == nil && string(b) == "proof" {
						enc.Encode(obj{"id": req.ID, "error": obj{"code": -32602, "message": "Received proof and context"}})
						continue
					}
				}
			}

			if req.Params["input"].([]any)[0].(obj)["text"] == "ask" {
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "turn"}}})
				enc.Encode(obj{"method": "item/started", "params": obj{"item": obj{"type": "fileChange", "id": "f", "status": "inProgress"}}})
				enc.Encode(obj{"id": 21, "method": "item/tool/requestUserInput", "params": obj{"threadId": "test-thread", "turnId": "turn", "itemId": "question1", "questions": []obj{{"id": "q", "header": "Color", "question": "Favorite color?"}}}})
				continue
			}
			if req.Params["input"].([]any)[0].(obj)["text"] == "wait for approval" {
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "turn"}}})
				enc.Encode(obj{"id": 20, "method": "item/commandExecution/requestApproval", "params": obj{"threadId": "test-thread", "turnId": "turn", "itemId": "cmd", "command": "fixture"}})
				continue
			}
			delete(out, "result")
			out["error"] = obj{"code": -32602, "message": "Prompt rejected"}
		}
		enc.Encode(out)
	}
}
