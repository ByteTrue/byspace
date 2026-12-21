// Package codexfixture runs a controlled app-server peer, never a provider CLI.
package codexfixture

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type Peer struct {
	Command  []string
	Capture  string
	Home     string
	Scenario string
}

func New(t *testing.T, savedProvider string, rows []map[string]any) Peer {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("fixture source path unavailable")
	}
	script := filepath.Join(filepath.Dir(file), "peer.mjs")
	for _, path := range append(make([]string, 0), node, script) {
		if !filepath.IsAbs(path) {
			t.Fatalf("fixture path must be absolute: %q", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("fixture path is not a regular file: %q", path)
		}
	}
	home := t.TempDir()
	capture := filepath.Join(home, "requests.jsonl")
	scenario := filepath.Join(home, "scenario.json")
	raw, err := json.Marshal(map[string]any{"capture": capture, "savedProvider": savedProvider, "rows": rows})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(scenario, raw, 0600); err != nil {
		t.Fatal(err)
	}
	command := append(make([]string, 0), node, script, scenario, "codex-identity-fixture")
	for _, arg := range command {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank fixture argv")
		}
	}
	if info, err := os.Stat(scenario); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("invalid scenario file: %v", err)
	}
	return Peer{Command: command, Capture: capture, Home: home, Scenario: scenario}
}

func (p Peer) Config(id string) map[string]any {
	command := make([]any, len(p.Command))
	for i, arg := range p.Command {
		command[i] = arg
	}
	return map[string]any{"extends": "codex", "label": "Fixture " + id, "command": command, "env": map[string]any{"OPENAI_BASE_URL": "https://gateway.invalid/v1/responses/", "CODEX_HOME": p.Home}}
}

func (p Peer) NativeScope(t *testing.T, provider string) {
	t.Helper()
	p.setScenario(t, "nativeProvider", provider)
}

func (p Peer) RespondWithProvider(t *testing.T, method, provider string) {
	t.Helper()
	p.setScenario(t, "resultProviders", map[string]any{method: provider})
}

func (p Peer) ExpectEnvironment(t *testing.T, values map[string]any) {
	t.Helper()
	p.setScenario(t, "expectedEnvironment", values)
}

func (p Peer) RespondWithProviderSequence(t *testing.T, method string, providers []string) {
	t.Helper()
	p.setScenario(t, "resultProviders", map[string]any{method: providers})
}

func (p Peer) setScenario(t *testing.T, key string, value any) {
	t.Helper()
	raw, err := os.ReadFile(p.Scenario)
	if err != nil {
		t.Fatal(err)
	}
	var scenario map[string]any
	if err := json.Unmarshal(raw, &scenario); err != nil {
		t.Fatal(err)
	}
	scenario[key] = value
	raw, err = json.Marshal(scenario)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.Scenario, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func (p Peer) Requests(t *testing.T) []map[string]any {
	t.Helper()
	raw, err := os.ReadFile(p.Capture)
	if err != nil {
		t.Fatal(err)
	}
	var requests []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var request map[string]any
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, request)
	}
	return requests
}
