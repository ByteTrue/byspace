package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"slices"
)

func main() {
	if slices.Contains(os.Args, "--version") {
		fmt.Println("2.1.284 (Claude Code)")
		return
	}
	model := ""
	if i := slices.Index(os.Args, "--model"); i >= 0 && i+1 < len(os.Args) {
		model = os.Args[i+1]
	}
	settings := map[string]any{}
	if i := slices.Index(os.Args, "--settings"); i >= 0 && i+1 < len(os.Args) {
		if err := json.Unmarshal([]byte(os.Args[i+1]), &settings); err != nil {
			panic(err)
		}
	}
	sessionID := fmt.Sprintf("draft-profile-%d", os.Getpid())
	out := json.NewEncoder(os.Stdout)
	out.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": sessionID,
		"models": []map[string]string{{"value": "claude-opus-4-6"}, {"value": "claude-haiku-4-5"}, {"value": "claude-opus-5-5"}}})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			panic(err)
		}
		switch frame["type"] {
		case "control_request":
			out.Encode(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "success", "request_id": frame["request_id"], "response": map[string]any{},
			}})
		case "user":
			text := fmt.Sprintf("Fixture %s; fast %t", model, settings["fastMode"] == true)
			if model == "claude-opus-5-5" {
				args, err := json.Marshal(os.Args[1:])
				if err != nil {
					panic(err)
				}
				message, _ := frame["message"].(map[string]any)
				content, _ := message["content"].([]any)
				block, _ := content[0].(map[string]any)
				prompt, _ := block["text"].(string)
				text = "Native argv " + prompt + " `" + string(args) + "`"
			}
			out.Encode(map[string]any{"type": "assistant", "session_id": sessionID, "message": map[string]any{
				"id": "fixture-reply", "role": "assistant", "model": model,
				"content": []map[string]string{{"type": "text", "text": text}}, "stop_reason": "end_turn",
				"usage": map[string]int{"input_tokens": 1, "output_tokens": 1},
			}})
			out.Encode(map[string]any{"type": "result", "subtype": "success", "session_id": sessionID, "result": text})
		}
	}
	if err := scanner.Err(); err != nil {
		panic(err)
	}
}
