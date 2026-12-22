// Controlled Codex app-server peer. It never reads provider state or opens a network connection.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

func main() {
	for _, arg := range os.Args[1:] {
		if arg == "--version" {
			fmt.Println("codex-cli 0.156.0")
			return
		}
	}
	capture, err := os.OpenFile(os.Getenv("CODEX_CONTROL_CAPTURE"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		panic(err)
	}
	defer capture.Close()
	version := os.Getenv("CODEX_CONTROL_VERSION")
	if version == "" {
		version = "0.156.0"
	}
	send := func(v any) {
		if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
			panic(err)
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			panic(err)
		}
		if _, err := capture.Write(append(append([]byte{}, scanner.Bytes()...), '\n')); err != nil {
			panic(err)
		}
		method, _ := req["method"].(string)
		result := map[string]any{}
		switch method {
		case "initialize":
			result["userAgent"] = "codex-cli/" + version
		case "model/list":
			models := []any{}
			for _, id := range []string{"vendor/model-a", "vendor/model-b", "vendor/slow", "vendor/exact-fast"} {
				tiers := []any{}
				if !strings.HasSuffix(id, "slow") {
					tiers = append(tiers, map[string]any{"id": "priority", "name": "Fast", "description": "Faster"})
				}
				if strings.HasSuffix(id, "exact-fast") {
					tiers = append(tiers, map[string]any{"id": "fast", "name": "Exact fast"})
				}
				models = append(models, map[string]any{"id": id, "model": id, "displayName": id, "isDefault": strings.HasSuffix(id, "model-a"), "serviceTiers": tiers, "defaultReasoningEffort": "low", "supportedReasoningEfforts": []any{map[string]any{"reasoningEffort": "low"}, map[string]any{"reasoningEffort": "high"}}})
			}
			result["data"] = models
		case "collaborationMode/list":
			result["data"] = []any{map[string]any{"name": "Code", "mode": "default", "model": "vendor/model-a"}, map[string]any{"name": "Plan", "mode": "plan", "model": "vendor/model-a"}}
			if version == "no-plan" {
				result["data"] = []any{}
			}
		case "thread/start", "thread/resume":
			result["thread"] = map[string]any{"id": "controlled-thread", "turns": []any{}}
		case "thread/read":
			result["thread"] = map[string]any{"id": "controlled-thread", "turns": []any{}}
		case "turn/start":
			result["turn"] = map[string]any{"id": "controlled-turn"}
		}
		if req["id"] != nil {
			send(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
		}
		if method == "turn/interrupt" {
			send(map[string]any{"jsonrpc": "2.0", "method": "turn/completed", "params": map[string]any{"threadId": "controlled-thread", "turn": map[string]any{"id": "controlled-turn", "status": "interrupted"}}})
		}
		if method == "turn/start" {
			params := req["params"].(map[string]any)
			if params["input"] == nil {
				panic("missing input")
			}
			send(map[string]any{"jsonrpc": "2.0", "method": "turn/started", "params": map[string]any{"threadId": "controlled-thread", "turn": map[string]any{"id": "controlled-turn", "status": "inProgress"}}})
		}
	}
}
