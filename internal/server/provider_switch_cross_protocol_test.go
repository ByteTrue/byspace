package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func newNativeSwitchFixture(t *testing.T) (switchPeerFixture, string, string) {
	f := newSwitchPeerFixture(t)
	node, err := exec.LookPath("node")
	if err != nil || strings.TrimSpace(node) == "" {
		t.Fatal("controlled node launcher unavailable", err)
	}
	script, err := filepath.Abs("testdata/provider-switch-codex.mjs")
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(f.home, "native.log")
	gate := filepath.Join(f.home, "native.gate")
	cfg := f.server.store.LoadDaemonConfig()
	cfg["providers"].(map[string]any)["native"] = map[string]any{"extends": "codex", "command": []any{node, script, log, filepath.Join(f.home, "native.json"), gate}}
	if _, err := f.server.store.SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	return f, log, gate
}

func TestProviderSwitchNativeFirstTurnContext(t *testing.T) {
	f, log, _ := newNativeSwitchFixture(t)
	if ok, problem := f.send(t, "source", "private source", nil, ""); !ok {
		t.Fatal(problem)
	}
	f.finish(t)
	if ok, problem := f.send(t, "switch", "new user request", map[string]any{"provider": "native", "providerOptions": map[string]any{"sandbox_mode": "read-only"}}, ""); !ok {
		t.Fatal(problem)
	}
	f.finish(t)
	assertNative := func(wantPrompts int) {
		t.Helper()
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		prompts := 0
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var msg struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal([]byte(line), &msg); err != nil {
				t.Fatal(err)
			}
			if msg.Method != "turn/start" {
				if strings.Contains(line, "private source") {
					t.Fatalf("context transmitted during %s", msg.Method)
				}
				continue
			}
			prompts++
			input := msg.Params["input"].([]any)
			if prompts == 1 {
				if len(input) != 2 || !strings.Contains(input[0].(map[string]any)["text"].(string), "private source") {
					t.Fatalf("missing first-turn private context: %#v", input)
				}
				if input[1].(map[string]any)["text"] != "new user request" {
					t.Fatal("changed user request")
				}
			} else if len(input) != 1 || strings.Contains(line, "private source") {
				t.Fatal("repeated private context")
			}
			if instructions, _ := msg.Params["developerInstructions"].(string); strings.Contains(instructions, "private source") {
				t.Fatal("history gained developer privilege")
			}
		}
		if prompts != wantPrompts {
			t.Fatalf("prompts=%d want %d", prompts, wantPrompts)
		}
	}
	assertNative(1)
	rec, err := f.server.store.GetAgent(f.id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.ProviderHistory.ContextPending {
		t.Fatal("native admission did not consume handoff")
	}
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	f.server = newAgentCreateTestServerAt(t, f.home)
	if ok, problem := f.send(t, "resume", "resumed user request", nil, ""); !ok {
		t.Fatal(problem)
	}
	f.finish(t)
	assertNative(2)
	read, err := f.server.historyForRead(f.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range read.rows {
		if row.Item.Type == "user_message" && strings.Contains(row.Item.Text, "chat history") {
			t.Fatalf("private native replay: %s", row.Item.Text)
		}
	}
}
