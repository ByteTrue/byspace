// Package idlenative provides a synthetic native peer for idle-runtime tests.
package idlenative

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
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
	ReplaceSession  bool             `json:"replaceSession,omitempty"`
	LoadSessionID   any              `json:"loadSessionId,omitempty"`
	NullLoadResult  bool             `json:"nullLoadResult,omitempty"`
	FastModeError   string           `json:"fastModeError,omitempty"`
	FastModeStarted string           `json:"fastModeStarted,omitempty"`
	FastModeRelease string           `json:"fastModeRelease,omitempty"`
}

func Settled() map[string]any {
	return map[string]any{"sessionId": "idle-native-session", "sessionFile": "idle-native-session.jsonl", "isSettled": true, "hasPendingAsyncWork": false, "isStreaming": false, "isCompacting": false, "queuedMessageCount": 0, "messageCount": 0}
}

func Write(t *testing.T, path string, control Control) {
	t.Helper()
	WriteWithPublishBarrier(t, path, control, nil)
}

// WriteWithPublishBarrier publishes a complete control snapshot atomically, so the peer never
// observes a truncated file and exits while a test updates its next response. On Windows a
// concurrent reader can hold the destination open briefly; rename is retried until it closes.
// beforePublish runs after the snapshot is staged but before it replaces the live control.
func WriteWithPublishBarrier(t *testing.T, path string, control Control, beforePublish func()) {
	t.Helper()
	raw, err := json.Marshal(control)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".idle-control-*")
	if err != nil {
		t.Fatal(err)
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if _, err := file.Write(raw); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if beforePublish != nil {
		beforePublish()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err = os.Rename(temporary, path)
		if err == nil {
			return
		}
		if runtime.GOOS != "windows" || time.Now().After(deadline) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func Launch(t *testing.T, protocol string) (string, []string, []string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestIdleNativePeer$", "--"}
	ValidateExecutable(t, exe, args)
	path := filepath.Join(t.TempDir(), "control.json")
	Write(t, path, Control{State: Settled()})
	return exe, args, []string{"GOMAXPROCS=2", "GOFLAGS=-p=1", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "SystemRoot=" + os.Getenv("SystemRoot"), envKey + "=" + protocol, "BYSPACE_IDLE_NATIVE_CONTROL=" + path}, path
}

// ValidateExecutable runs before any fixture launch configuration is persisted or constructed.
// PATH discovery alone cannot establish that a test will run the controlled executable.
func ValidateExecutable(t *testing.T, executable string, args []string) {
	t.Helper()
	if !filepath.IsAbs(executable) {
		t.Fatalf("fixture executable is not absolute: %q", executable)
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("fixture executable is not a regular file: %q (%v)", executable, err)
	}
	for _, arg := range args {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("fixture argv contains a blank argument")
		}
	}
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
	history := loadPeerHistory()
	if protocol == "omp" && history != nil {
		handle := ""
		for i, arg := range os.Args {
			if arg == "--session" && i+1 < len(os.Args) {
				handle = os.Args[i+1]
			}
		}
		if !history.open(handle, false) {
			os.Exit(8)
		}
	}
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
				if history != nil {
					if control.ReplaceSession {
						history.open("", true)
					}
					data["sessionId"] = history.sessions[history.handle].ID
					data["sessionFile"] = history.handle
					data["messageCount"] = len(history.sessions[history.handle].Messages)
				}
			case "get_messages":
				messages := []any{}
				if history != nil {
					for _, msg := range history.sessions[history.handle].Messages {
						messages = append(messages, map[string]any{"role": msg.Role, "content": []any{map[string]any{"type": "text", "text": msg.Text}}})
					}
				}
				data["messages"] = messages
			case "get_subagents":
				data["subagents"] = []any{}
			case "get_session_stats":
				data["tokens"] = map[string]any{}
			case "prompt":
				_ = encoder.Encode(map[string]any{"type": "agent_start"})
				if history != nil {
					text, _ := request["message"].(string)
					reply := history.prompt(text)
					_ = encoder.Encode(map[string]any{"type": "message_update", "assistantMessageEvent": map[string]any{"type": "text_delta", "delta": reply}})
				}
				_ = encoder.Encode(map[string]any{"type": "agent_end", "isTerminal": true})
			}
			_ = encoder.Encode(map[string]any{"type": "response", "id": request["id"], "command": kind, "success": success, "error": control.FastModeError, "data": data})
		} else {
			switch kind {
			case "initialize":
				data["agentCapabilities"] = control.State
			case "session/new":
				data["sessionId"] = "idle-native-session"
				if history != nil {
					history.open("", true)
					data["sessionId"] = history.sessions[history.handle].ID
				}
			case "session/load", "session/resume":
				params, _ := request["params"].(map[string]any)
				handle, _ := params["sessionId"].(string)
				if history != nil {
					if !history.open(handle, control.ReplaceSession) {
						_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": request["id"], "error": map[string]any{"code": -32602, "message": "unknown native session"}})
						continue
					}
					data["sessionId"] = history.sessions[history.handle].ID
					history.replay(encoder)
				}
				if control.LoadSessionID != nil {
					data["sessionId"] = control.LoadSessionID
				}
				if control.NullLoadResult {
					data = nil
				}
			case "session/prompt":
				if history != nil {
					params, _ := request["params"].(map[string]any)
					if params["sessionId"] != history.sessions[history.handle].ID {
						os.Exit(9)
					}
					blocks, _ := params["prompt"].([]any)
					text := ""
					for _, raw := range blocks {
						block, _ := raw.(map[string]any)
						if value, ok := block["text"].(string); ok {
							text += value
						}
					}
					reply := history.prompt(text)
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": history.sessions[history.handle].ID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": reply}}}})
				}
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
