// Package idlenative provides a synthetic native peer for idle-runtime tests.
package idlenative

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const envKey = "BYSPACE_IDLE_NATIVE_FIXTURE"

type Control struct {
	State           map[string]any   `json:"state"`
	States          []map[string]any `json:"states,omitempty"`
	Events          []map[string]any `json:"events,omitempty"`
	Disconnect      bool             `json:"disconnect,omitempty"`
	Hang            bool             `json:"hang,omitempty"`
	StopReason      string           `json:"stopReason,omitempty"`
	FastModeError   string           `json:"fastModeError,omitempty"`
	FastModeStarted string           `json:"fastModeStarted,omitempty"`
	FastModeRelease string           `json:"fastModeRelease,omitempty"`
}

func Settled() map[string]any {
	return map[string]any{"sessionId": "idle-native-session", "sessionFile": "idle-native-session.jsonl", "isSettled": true, "hasPendingAsyncWork": false, "isStreaming": false, "isCompacting": false, "queuedMessageCount": 0, "messageCount": 0}
}

func Write(t *testing.T, path string, control Control) {
	t.Helper()
	raw, err := json.Marshal(control)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func Launch(t *testing.T, protocol string) (string, []string, []string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "control.json")
	Write(t, path, Control{State: Settled()})
	return exe, []string{"-test.run=^TestIdleNativePeer$", "--"}, []string{"SystemRoot=" + os.Getenv("SystemRoot"), envKey + "=" + protocol, "BYSPACE_IDLE_NATIVE_CONTROL=" + path}, path
}

// Run is called only by the dedicated test-binary entrypoint. It never launches a provider.
func Run() {
	protocol := os.Getenv(envKey)
	if protocol == "" {
		return
	}
	if protocol == "terminal" {
		for i := 0; i < 3000; i++ {
			if _, err := os.Stat(os.Getenv("BYSPACE_IDLE_TERMINAL_GATE")); err == nil {
				os.Exit(0)
			}
			time.Sleep(10 * time.Millisecond)
		}
		os.Exit(4)
	}
	encoder, decoder := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	if protocol == "omp" {
		_ = encoder.Encode(map[string]any{"type": "ready", "protocolVersion": 1})
	}
	lastControl, stateIndex := "", 0
	for {
		var request map[string]any
		if decoder.Decode(&request) != nil {
			os.Exit(0)
		}
		raw, err := os.ReadFile(os.Getenv("BYSPACE_IDLE_NATIVE_CONTROL"))
		if err != nil {
			os.Exit(2)
		}
		if string(raw) != lastControl {
			lastControl, stateIndex = string(raw), 0
		}
		var control Control
		if json.Unmarshal(raw, &control) != nil {
			os.Exit(3)
		}
		kind := request["type"]
		if protocol == "acp" {
			kind = request["method"]
		}
		data := map[string]any{}
		trigger := kind == "get_state" || kind == "session/set_model" || kind == "session/set_config_option"
		if trigger {
			if control.Disconnect {
				os.Exit(0)
			}
			if control.Hang {
				var ignored any
				_ = decoder.Decode(&ignored)
				os.Exit(0)
			}
			for _, event := range control.Events {
				_ = encoder.Encode(event)
			}
		}
		if protocol == "omp" {
			success := true
			switch kind {
			case "set_fast_mode":
				if control.FastModeStarted != "" {
					if err := os.WriteFile(control.FastModeStarted, nil, 0600); err != nil {
						os.Exit(5)
					}
					deadline := time.Now().Add(30 * time.Second)
					for {
						if _, err := os.Stat(control.FastModeRelease); err == nil {
							break
						}
						if time.Now().After(deadline) {
							os.Exit(6)
						}
						time.Sleep(time.Millisecond)
					}
				}
				success = control.FastModeError == ""
				data["enabled"] = request["enabled"]
			case "get_state":
				data = control.State
				if len(control.States) > 0 {
					data = control.States[min(stateIndex, len(control.States)-1)]
					stateIndex++
				}
			case "get_messages":
				data["messages"] = []any{}
			case "get_subagents":
				data["subagents"] = []any{}
			case "get_session_stats":
				data["tokens"] = map[string]any{}
			case "prompt":
				_ = encoder.Encode(map[string]any{"type": "agent_start"})
				_ = encoder.Encode(map[string]any{"type": "agent_end", "isTerminal": true})
			}
			_ = encoder.Encode(map[string]any{"type": "response", "id": request["id"], "command": kind, "success": success, "error": control.FastModeError, "data": data})
		} else {
			switch kind {
			case "initialize":
				data["agentCapabilities"] = control.State
			case "session/new":
				data["sessionId"] = "idle-native-session"
			case "session/prompt":
				data["stopReason"] = "end_turn"
				if control.StopReason != "" {
					data["stopReason"] = control.StopReason
				}
			}
			if request["id"] != nil {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "result": data})
			}
		}
	}
}
