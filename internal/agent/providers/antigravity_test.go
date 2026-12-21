package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// Controlled native ACP peer. Fixtures are synthetic shapes from pinned a657c855;
// the helper never reads a provider installation, account, or production home.
type agyStep struct {
	Message      map[string]any `json:"message,omitempty"`
	Result       map[string]any `json:"result,omitempty"`
	WantResult   map[string]any `json:"wantResult,omitempty"`
	CancelBefore bool           `json:"cancelBefore,omitempty"`
	Gate         string         `json:"gate,omitempty"`
}

func TestAntigravityPeer(t *testing.T) {
	path := os.Getenv("BYSPACE_AGY_SCRIPT")
	if path == "" {
		return
	}
	if err := runAntigravityPeer(path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runAntigravityPeer(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var steps []agyStep
	if err := json.Unmarshal(data, &steps); err != nil {
		return err
	}
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var message map[string]any
		if err := dec.Decode(&message); err != nil {
			return err
		}
		result := map[string]any{}
		switch message["method"] {
		case "initialize":
			result["protocolVersion"] = 1
		case "session/new":
			result["sessionId"] = "agy-test"
			result["modes"] = map[string]any{"currentModeId": "default", "availableModes": []any{map[string]any{"id": "default", "name": "Default"}}}
		case "session/set_mode":
			params := message["params"].(map[string]any)
			if params["modeId"] != "default" {
				return fmt.Errorf("unexpected native mode: %v", params["modeId"])
			}
			if err := enc.Encode(agyUpdate(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": "default"}).Message); err != nil {
				return err
			}
		case "session/prompt":
			replied := false
			for _, step := range steps {
				if step.Gate != "" {
					for {
						_, err := os.Stat(filepath.Join(filepath.Dir(path), step.Gate))
						if err == nil {
							break
						}
						if !os.IsNotExist(err) {
							return err
						}
						time.Sleep(time.Millisecond)
					}
				}
				frame := step.Message
				if step.Result != nil {
					frame = map[string]any{"jsonrpc": "2.0", "id": message["id"], "result": step.Result}
					replied = true
				}
				if frame != nil {
					if err := enc.Encode(frame); err != nil {
						return err
					}
				}
				if step.WantResult != nil {
					var reply map[string]any
					if err := dec.Decode(&reply); err != nil {
						return err
					}
					if step.CancelBefore {
						if reply["method"] != "session/cancel" {
							return fmt.Errorf("expected cancel, got %v", reply)
						}
						if err := dec.Decode(&reply); err != nil {
							return err
						}
					}
					got, _ := json.Marshal(reply["result"])
					want, _ := json.Marshal(step.WantResult)
					if reply["id"] != frame["id"] || string(got) != string(want) {
						return enc.Encode(map[string]any{"jsonrpc": "2.0", "id": message["id"], "error": map[string]any{"code": -32000, "message": fmt.Sprintf("unexpected native reply: %v", reply)}})
					}
				}
			}
			if replied {
				continue
			}
			result["stopReason"] = "end_turn"
		case "session/cancel":
			continue
		default:
			return fmt.Errorf("unexpected ACP method: %v", message["method"])
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": message["id"], "result": result}); err != nil {
			return err
		}
	}
}

func agyUpdate(update map[string]any) agyStep {
	return agyStep{Message: map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "agy-test", "update": update}}}
}

func startAntigravityTest(t *testing.T, provider string, steps []agyStep, autoAccept ...bool) (*ACPSession, context.Context, <-chan map[string]any, func(string)) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "script.json")
	data, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	t.Cleanup(cancel)
	enabled := true
	if len(autoAccept) > 0 {
		enabled = autoAccept[0]
	}
	mode := "default"
	if enabled && isAntigravity(provider) {
		mode = "full-access"
	}
	s, err := StartACPSession(LaunchConfig{Provider: provider, Cwd: dir, ModeID: mode, Env: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "HOME=" + dir, "USERPROFILE=" + dir, "BYSPACE_AGY_SCRIPT=" + path}, FeatureValues: map[string]any{"auto_accept": enabled}, MCPServers: map[string]sdk.MCPServerConfig{"docs_ref": {Command: "fixture-only"}}}, ProviderSpec{ID: provider, Binary: exe, DefaultArgs: []string{"-test.run=^TestAntigravityPeer$"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.CloseAndWait(); err != nil {
			t.Error(err)
		}
	})
	events := make(chan map[string]any, 256)
	s.OnEvent(func(event map[string]any) { events <- event })
	if err := s.Prompt(ctx, "Exercise native Antigravity behavior", nil); err != nil {
		t.Fatal(err)
	}
	return s, ctx, events, func(gate string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, gate), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func awaitAntigravityEvent(t *testing.T, ctx context.Context, events <-chan map[string]any, kind string) map[string]any {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event["type"] == kind {
				return event
			}
			if event["type"] == "process_exit" || event["type"] == "byspace_turn_failed" {
				t.Fatalf("unexpected fixture event: %v", event)
			}
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", kind, ctx.Err())
		}
	}
}

func TestAntigravityFramedExecutorErrors(t *testing.T) {
	cases := []struct {
		name   string
		chunks []string
		want   string
		stop   string
	}{
		{"framed", []string{"Working.", "\n⚠ agent executor error: execution failed\n"}, "agent executor error: execution failed", "end_turn"},
		{"split", []string{"⚠ failed to construct ", "executor: no model"}, "failed to construct executor: no model", "end_turn"},
		{"quoted", []string{"The log said ", "⚠ agent executor error: example only"}, "", "end_turn"},
		{"recovered", []string{"\n⚠ agent executor error: failed\n", "Recovered."}, "", "end_turn"},
		{"not-end-turn", []string{"⚠ agent executor error: ignored"}, "", "max_tokens"},
	}
	for _, provider := range []string{"agy", "antigravity", "generic-acp"} {
		for _, tc := range cases {
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				var steps []agyStep
				for _, text := range tc.chunks {
					steps = append(steps, agyUpdate(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text}}))
				}
				steps = append(steps, agyStep{Result: map[string]any{"stopReason": tc.stop}})
				s, ctx, events, _ := startAntigravityTest(t, provider, steps)
				err := s.WaitForFinish(ctx)
				want := tc.want
				if provider == "generic-acp" {
					want = ""
				}
				if want != "" {
					if err == nil || err.Error() != want {
						t.Fatalf("turn failure = %v, want %q", err, want)
					}
					terminal := awaitAntigravityEvent(t, ctx, events, "byspace_turn_failed")
					if terminal["error"] != want {
						t.Fatalf("terminal error: %v", terminal)
					}
					if s.LastError() != want {
						t.Fatalf("last error = %q", s.LastError())
					}
				} else if err != nil {
					t.Fatal(err)
				} else {
					awaitAntigravityEvent(t, ctx, events, "agent_end")
				}
				rows := s.Timeline()
				var text string
				for _, row := range rows {
					if row.Item.Type == "assistant_message" {
						text += row.Item.Text
					}
				}
				if text != strings.Join(tc.chunks, "") {
					t.Fatalf("assistant text = %q", text)
				}
			})
		}
	}
}
