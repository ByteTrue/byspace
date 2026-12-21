// Deterministic Claude CLI boundary for live permission-mode tests.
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
	capture, err := os.OpenFile(os.Getenv("BYSPACE_CLAUDE_CAPTURE"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	defer capture.Close()
	log := json.NewEncoder(capture)
	out := json.NewEncoder(os.Stdout)
	log.Encode(map[string]any{"args": os.Args[1:], "pid": os.Getpid()})
	out.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "262-native-session", "slash_commands": []string{"fixture"}})
	out.Encode(map[string]any{"type": "result", "subtype": "success", "session_id": "262-native-session"})
	var heldModeResponse map[string]any
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var frame map[string]any
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			panic(err)
		}
		log.Encode(frame)
		if frame["type"] == "user" {
			continue
		}
		req, ok := frame["request"].(map[string]any)
		if !ok {
			continue
		}
		response := map[string]any{"subtype": "success", "request_id": frame["request_id"], "response": map[string]any{}}
		switch req["subtype"] {
		case "set_permission_mode":
			mode, ok := req["mode"].(string)
			if mode == "default" && heldModeResponse != nil {
				out.Encode(map[string]any{"type": "control_response", "response": heldModeResponse})
				heldModeResponse = nil
			}
			if mode == "bypassPermissions" {
				if i := slices.Index(os.Args, "--settings"); i >= 0 && i+1 < len(os.Args) {
					var settings map[string]any
					if err := json.Unmarshal([]byte(os.Args[i+1]), &settings); err != nil {
						panic(err)
					}
					if settings["disableBypassPermissionsMode"] == "disable" {
						response["subtype"] = "error"
						response["error"] = "bypass disabled by policy"
					}
				}
			}
			if !ok || len(req) != 2 {
				response["subtype"] = "error"
				response["error"] = "invalid set_permission_mode wire request"
			}
			if mode == os.Getenv("BYSPACE_CLAUDE_REJECT_MODE") {
				response["subtype"] = "error"
				response["error"] = "permission mode refused by policy"
			}
			if mode == os.Getenv("BYSPACE_CLAUDE_BAD_ACK_MODE") {
				response["subtype"] = "invalid"
			}
			if mode == "bypassPermissions" && !slices.Contains(os.Args, "--allow-dangerously-skip-permissions") {
				response["subtype"] = "error"
				response["error"] = "bypass capability not enabled"
			}
			if mode == os.Getenv("BYSPACE_CLAUDE_HOLD_MODE") {
				heldModeResponse = response
				out.Encode(map[string]any{"type": "system", "subtype": "fixture_mode_pending"})
				continue
			}
		case "set_model":
			if req["model"] == "reject-model" {
				response["subtype"] = "error"
				response["error"] = "model refused by policy"
			}
			if req["model"] == "release-mode" && heldModeResponse != nil {
				out.Encode(map[string]any{"type": "control_response", "response": heldModeResponse})
				heldModeResponse = nil
			}
			if req["model"] == "observe-default" {
				out.Encode(map[string]any{"type": "system", "subtype": "status", "permissionMode": "default"})
			}
		case "apply_flag_settings":
			settings, ok := req["settings"].(map[string]any)
			if !ok || len(settings) == 0 {
				panic("invalid flag settings")
			}
			if settings["fastMode"] == false && os.Getenv("BYSPACE_CLAUDE_HOLD_FLAG_DISABLE") == "1" {
				heldModeResponse = response
				out.Encode(map[string]any{"type": "system", "subtype": "fixture_flags_pending"})
				continue
			}
			if settings["fastMode"] == false && os.Getenv("BYSPACE_CLAUDE_REJECT_FLAG_DISABLE") == "1" {
				response["subtype"] = "error"
				response["error"] = "flag disable refused by policy"
			}
			if settings["effortLevel"] == "low" || os.Getenv("BYSPACE_CLAUDE_REJECT_FLAGS") == "1" {
				response["subtype"] = "error"
				response["error"] = "flag settings refused by policy"
			}
		default:
			response["subtype"] = "error"
			response["error"] = "unsupported control"
		}
		out.Encode(map[string]any{"type": "control_response", "response": response})
	}
}
