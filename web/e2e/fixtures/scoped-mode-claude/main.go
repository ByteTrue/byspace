// Deterministic native Claude boundary for the derived-provider mode journey.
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
	mode := "default"
	if i := slices.Index(os.Args, "--permission-mode"); i >= 0 && i+1 < len(os.Args) {
		mode = os.Args[i+1]
	}
	sessionID := fmt.Sprintf("scoped-mode-%d", os.Getpid())
	out := json.NewEncoder(os.Stdout)
	out.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": sessionID, "models": []map[string]string{{"value": "claude-opus-4-6"}}})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			panic(err)
		}
		switch frame["type"] {
		case "control_request":
			out.Encode(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": frame["request_id"], "response": map[string]any{}}})
		case "user":
			text := "Native mode " + mode
			out.Encode(map[string]any{"type": "assistant", "session_id": sessionID, "message": map[string]any{"id": "scoped-mode-reply", "role": "assistant", "model": "claude-opus-4-6", "content": []map[string]string{{"type": "text", "text": text}}, "stop_reason": "end_turn", "usage": map[string]int{"input_tokens": 1, "output_tokens": 1}}})
			out.Encode(map[string]any{"type": "result", "subtype": "success", "session_id": sessionID, "result": text})
		}
	}
	if err := scanner.Err(); err != nil {
		panic(err)
	}
}
