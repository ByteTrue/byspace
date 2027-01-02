// Offline stdio boundary fixture. No tools, shell, credentials, or network.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type obj = map[string]any

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--fixture-prefix" {
		if os.Getenv("BYSPACE_TEST_PROFILE") != "qa" || filepath.Base(os.Getenv("CODEX_HOME")) != "codex-lab" {
			os.Exit(1)
		}
		os.Args = os.Args[1:]
	} else if os.Getenv("BYSPACE_TEST_PROFILE") != "" {
		os.Exit(1)
	}
	if len(os.Args) == 2 && os.Args[1] == "login" {
		if filepath.Base(os.Getenv("CODEX_HOME")) == "codex-lab" {
			fmt.Println("lab login")
			return
		}
		if os.Getenv("CODEX_HOME") != filepath.Join(os.Getenv("HOME"), "codex-home") {
			os.Exit(1)
		}
		fmt.Println("isolated login")
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "app-server" {
		b, _ := os.ReadFile(filepath.Join("config", "local.sample"))
		dir := os.Getenv("CODEX_HOME")
		if dir == "" {
			dir = filepath.Join(os.Getenv("HOME"), ".codex")
		}
		if os.MkdirAll(dir, 0700) != nil || os.WriteFile(filepath.Join(dir, "started"), b, 0600) != nil {
			os.Exit(1)
		}
	}
	var launch obj
	var instructions string
	var behavior string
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
		case "initialize":
			out["result"] = obj{"userAgent": "codex-cli/0.172.0-alpha.2 (Linux) originator"}
		case "skills/list":
			cwd, _ := os.Getwd()
			out["result"] = obj{"data": []obj{{"cwd": cwd, "skills": []obj{{"name": "local-review", "path": "review/SKILL.md", "description": "Review a sample", "enabled": true}, {"name": "disabled", "description": "Unavailable", "enabled": false}}}}}
		case "getUserSavedConfig":
			if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "fixture-defaults")); err == nil {
				out["result"] = obj{"config": obj{"model": " chosen "}}
			}
		case "model/list":
			if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "fixture-defaults")); err == nil {
				out["result"] = obj{"data": []obj{
					{"id": "plain", "model": "plain", "isDefault": true, "defaultReasoningEffort": "high", "supportedReasoningEfforts": []obj{}},
					{"id": "chosen", "model": "alias", "displayName": "gpt QA", "supportedReasoningEfforts": []obj{{"reasoningEffort": "low"}, {"reasoningEffort": "high"}, {"reasoningEffort": "high"}}},
					{"id": "legacy", "model": "legacy"},
					{"id": "limited", "model": "limited", "defaultReasoningEffort": "low", "supportedReasoningEfforts": []obj{{"reasoningEffort": "default"}, {"reasoningEffort": "low"}}},
				}}
				break
			}
			if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "fixture-incomplete")); err == nil {
				break
			}
			if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "fixture-empty")); err == nil {
				out["result"] = obj{"data": []obj{}}
				break
			}
			model, label := "isolated", "Isolated"
			switch filepath.Base(os.Getenv("CODEX_HOME")) {
			case "codex-lab":
				model, label = "lab-only", "Lab only"
			case "codex-broken":
				return
			case "codex":
				model, label = "managed-only", "Managed only"
			}
			out["result"] = obj{"data": []obj{{"id": model, "model": model, "displayName": label, "isDefault": true}}}
		case "initialized":
			continue
		case "thread/compact/start", "thread/goal/clear", "thread/goal/set":
			if req.Params["threadId"] != "test-thread" || req.Method == "thread/goal/set" && req.Params["status"] != "paused" {
				return
			}
		case "config/read":
			if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "fixture-defaults")); err == nil && req.Params["cwd"] == nil {
				out["result"] = obj{"config": obj{"model": "plain", "model_reasoning_effort": " high "}}
				break
			}
			cwd, _ := os.Getwd()
			if req.Params["cwd"] == cwd {
				out["result"] = obj{"config": obj{"developer_instructions": "Configured locally."}}
			}
		case "thread/resume":
			instructions, _ = req.Params["developerInstructions"].(string)
			out["result"] = obj{"thread": obj{"id": req.Params["threadId"]}}
			if req.Params["threadId"] == "0d396364-6d69-4d42-9139-5d2fc4a2899b" {
				out["result"] = obj{"thread": obj{"id": req.Params["threadId"], "name": "Native Codex title"}, "model": "qa-import", "reasoningEffort": "high"}
			}
		case "thread/start":
			launch = req.Params
			instructions, _ = req.Params["developerInstructions"].(string)
			out["result"] = obj{"thread": obj{"id": "test-thread"}}
		case "":
			if req.ID == float64(71) {
				b, _ := json.Marshal(req.Result)
				enc.Encode(obj{"method": "item/agentMessage/delta", "params": obj{"itemId": "reply", "delta": string(b)}})
				enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": "tools", "status": "completed"}}})
				continue
			}
			if req.ID == float64(21) {
				if behavior == "ask multiple" {
					answers := req.Result["answers"].(obj)
					if fmt.Sprint(answers["q"].(obj)["answers"]) != "[Green Blue]" || fmt.Sprint(answers["other"].(obj)["answers"]) != "[Purple]" {
						return
					}
					enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": "turn", "status": "completed"}}})
					continue
				}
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
		case "thread/list":
			cwd, _ := os.Getwd()
			if req.Params["cwd"] == nil {
				path, _ := os.ReadFile(filepath.Join(os.Getenv("CODEX_HOME"), "history-cwd"))
				if req.Params["sortKey"] != "updated_at" || len(path) == 0 {
					out["result"] = obj{"data": []obj{}}
					break
				}
				if req.Params["cursor"] != "older" {
					out["result"] = obj{"data": []obj{{"id": "dd46d36d-08ef-41b3-bda7-ce6f3d324687", "cwd": string(path) + "-unknown"}}, "nextCursor": "older"}
					break
				}
				cwd = string(path)
			}
			out["result"] = obj{"data": []obj{{"id": "0d396364-6d69-4d42-9139-5d2fc4a2899b", "cwd": cwd, "preview": "history prompt", "updatedAt": 1711000000}}}
		case "thread/read":
			if req.Params["threadId"] == "0d396364-6d69-4d42-9139-5d2fc4a2899b" {
				cwd, _ := os.Getwd()
				turns := []obj{{"id": "prior", "items": []obj{{"type": "userMessage", "id": "prompt", "content": []obj{{"type": "text", "text": "history prompt"}}}, {"type": "agentMessage", "id": "reply", "text": "history reply"}}}}
				if _, err := os.Stat(filepath.Join(os.Getenv("CODEX_HOME"), "extra-turn")); err == nil {
					turns = append(turns, obj{"id": "later", "items": []obj{{"type": "userMessage", "id": "prompt2", "content": []obj{{"type": "text", "text": "next prompt"}}}, {"type": "agentMessage", "id": "reply2", "text": "next reply"}}})
				}
				out["result"] = obj{"thread": obj{"id": req.Params["threadId"], "cwd": cwd, "turns": turns}}
				break
			}

			out["result"] = obj{"thread": obj{"id": req.Params["threadId"], "turns": []obj{}}}
		case "thread/fork":
			if req.Params["beforeTurnId"] == "uncertain" {
				return
			}
			if req.Params["beforeTurnId"] != "turn" {
				return
			}
			out["result"] = obj{"thread": obj{"id": "forked", "turns": []obj{}}}
		case "thread/backgroundTerminals/list":
			data := []obj{}
			if behavior == "background" {
				data = append(data, obj{"processId": "local fixture", "command": "fixture", "itemId": "cmd"})
			}
			out["result"] = obj{"data": data, "nextCursor": nil}
		case "thread/backgroundTerminals/terminate":
			if req.Params["processId"] != "local fixture" || req.Params["threadId"] != "test-thread" {
				return
			}
			behavior = ""
			out["result"] = obj{"terminated": true}
		case "turn/steer":
			if req.Params["expectedTurnId"] != "turn" {
				return
			}
			out["result"] = obj{"turnId": "turn"}
		case "turn/interrupt":
			if behavior == "interrupt-reject" {
				out = obj{"id": req.ID, "error": obj{"code": -32000, "message": "busy"}}
				break
			}
			enc.Encode(out)
			if behavior != "ignore" {
				enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": req.Params["turnId"], "status": "interrupted"}}})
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

			blocks := req.Params["input"].([]any)
			if len(blocks) == 2 && blocks[0].(obj)["type"] == "skill" && blocks[0].(obj)["name"] == "local-review" && blocks[0].(obj)["path"] == "review/SKILL.md" && blocks[1].(obj)["text"] == "$local-review, $local-review /disabled /local-review/api" {
				blocks = []any{obj{"text": "child observation"}}
			}
			if len(blocks) == 4 && blocks[0].(obj)["text"] == "review" && strings.Contains(blocks[1].(obj)["text"].(string), "Base: trunk\n\nComment 1: app/example.txt:new:1\nexplain\n@@ -1 +1 @@\n>  -  1 +two") && strings.HasPrefix(blocks[2].(obj)["text"].(string), "GitLab MR !15: Demo") && blocks[3].(obj)["text"] == "Workspace file: app/example.txt" {
				enc.Encode(obj{"id": req.ID, "error": obj{"code": -32602, "message": "Review received"}})
				continue
			}
			if len(blocks) > 1 && !strings.HasPrefix(blocks[0].(obj)["text"].(string), "<chat-history-summary>") {
				return
			}
			behavior, _ = blocks[len(blocks)-1].(obj)["text"].(string)
			if strings.HasPrefix(behavior, "Schedule fired (") && strings.Contains(behavior, "\ncomplete\n\n<paseo-message kind=\"schedule\"") {
				behavior = "complete"
			}
			if behavior == "child observation" {
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "collab"}}})
				for _, item := range []obj{
					{"id": "native-call", "tool": "spawnAgent", "prompt": "Review only", "receiverThreadIds": []string{"native-review"}},
					{"id": "wait", "tool": "wait", "agentsStates": obj{"native-review": obj{"status": "completed", "message": "Reviewed."}}},
					{"id": "close", "tool": "closeAgent", "receiverThreadIds": []string{"native-review"}, "agentsStates": obj{"native-review": obj{"status": "shutdown"}}},
				} {
					item["type"], item["status"], item["senderThreadId"] = "collabAgentToolCall", "completed", "test-thread"
					enc.Encode(obj{"method": "item/completed", "params": obj{"threadId": "test-thread", "turnId": "collab", "item": item}})
				}
				enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": "collab", "status": "completed"}}})
				continue
			}
			if strings.HasPrefix(behavior, "<spoken-input>\nsynthetic spoken input\n</spoken-input>") {
				behavior = `tool:{"tool":"speak","arguments":{"text":"Synthetic reply"}}`
			}
			if strings.HasPrefix(behavior, "tool:") {
				var args obj
				if json.Unmarshal([]byte(behavior[5:]), &args) != nil {
					return
				}
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "tools"}}})
				if launch != nil {
					b, _ := json.Marshal(launch)
					enc.Encode(obj{"method": "item/agentMessage/delta", "params": obj{"itemId": "launch", "delta": string(b)}})
				}
				args["threadId"] = "test-thread"
				args["turnId"] = "tools"
				args["callId"] = "local-call"
				enc.Encode(obj{"id": 71, "method": "item/tool/call", "params": args})
				continue
			}
			if behavior == "check instructions" {
				reply := "missing instructions"
				if strings.HasPrefix(instructions, "Configured locally.") && strings.Contains(instructions, "Fresh host setting.") && strings.Count(instructions, "Assigned profile.") == 1 && !strings.Contains(instructions, "Old host setting.") {
					reply = "instructions preserved"
				}
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "verify"}}})
				enc.Encode(obj{"method": "item/agentMessage/delta", "params": obj{"itemId": "verified", "delta": reply}})
				enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": "verify", "status": "completed"}}})
				continue
			}
			if behavior == "background" || behavior == "complete" || behavior == "long" {
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "completed"}}})
				if behavior == "background" {
					enc.Encode(obj{"method": "item/started", "params": obj{"item": obj{"type": "commandExecution", "id": "cmd", "command": "fixture"}}})
				}
				if behavior == "long" {
					for i := 0; i < 205; i++ {
						enc.Encode(obj{"method": "item/agentMessage/delta", "params": obj{"itemId": fmt.Sprint(i), "delta": "Text"}})
					}
				}
				enc.Encode(obj{"method": "turn/completed", "params": obj{"turn": obj{"id": "completed", "status": "completed"}}})
				continue
			}
			if behavior == "isolated followup" {
				if len(blocks) != 2 || filepath.Base(os.Getenv("CODEX_HOME")) != "codex-work" {
					return
				}
				out["result"] = obj{"turn": obj{"id": "isolated-turn"}}
				break
			}
			if behavior == "delayed" {
				time.Sleep(time.Second)
				out["result"] = obj{"turn": obj{"id": "delayed"}}
				break
			}
			if behavior == "uncertain" {
				out["result"] = obj{"turn": obj{"id": "uncertain"}}
				break
			}
			if behavior == "hold" || behavior == "Resume working." || behavior == "ignore" || behavior == "interrupt-reject" {
				out["result"] = obj{"turn": obj{"id": "turn"}}
				break
			}
			if behavior == "ask multiple" {
				enc.Encode(obj{"id": req.ID, "result": obj{"turn": obj{"id": "turn"}}})
				questions := []obj{
					{"id": "q", "header": "Color", "question": "Favorites?", "multiSelect": true, "options": []obj{{"label": "Green"}, {"label": "Blue"}}},
					{"id": "other", "header": "Color", "question": "Another?", "options": nil},
				}
				enc.Encode(obj{"id": 21, "method": "item/tool/requestUserInput", "params": obj{"threadId": "test-thread", "turnId": "turn", "itemId": "question1", "questions": questions}})
				continue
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
