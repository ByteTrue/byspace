package server

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

// Controlled Muse fixture: the first turn completes on the skill/list probe.
// The second turn/start is acknowledged without turn/started, and the next
// skill/list exits the process so the provider reports the failure for that
// accepted turn.
func TestMusePromptAdmissionFixtureHelper(t *testing.T) {
	if os.Getenv("BYSPACE_MUSE_PROMPT_ADMISSION_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	turn := 0
	turnID := ""
	commandID := ""
	for scanner.Scan() {
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"schema": map[string]any{"fingerprint": "test"}}
		case "session/start", "session/resume":
			result = map[string]any{
				"session":         map[string]any{"sessionId": "muse-fixture", "modelId": "default", "providerId": "muse"},
				"viewCursor":      "cursor",
				"pendingRequests": []any{},
				"history":         map[string]any{"mode": "inline", "items": []any{}},
			}
		case "session/list":
			result = map[string]any{"sessions": []any{}}
		case "view/page":
			result = map[string]any{"events": []any{}, "nextCursor": nil}
		case "turn/start":
			turn++
			turnID = "turn-two"
			if turn == 1 {
				turnID = "turn-one"
			}
			commandID, _ = req.Params["commandId"].(string)
			result = map[string]any{"turnId": turnID, "disposition": "started", "commandId": commandID}
		case "skill/list":
			if turn >= 2 {
				os.Exit(1)
			}
			_ = encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "method": "turn/started",
				"params": map[string]any{"sessionId": "muse-fixture", "turnId": turnID, "commandId": commandID},
			})
			_ = encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "method": "turn/completed",
				"params": map[string]any{"sessionId": "muse-fixture", "turnId": turnID, "commandId": commandID},
			})
			result = map[string]any{"skills": []any{}}
		}
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		if req.Method == "turn/start" && turn == 1 {
			_ = encoder.Encode(map[string]any{
				"jsonrpc": "2.0", "method": "turn/started",
				"params": map[string]any{"sessionId": "muse-fixture", "turnId": turnID, "commandId": commandID},
			})
		}
	}
	os.Exit(0)
}

func TestAcceptedPromptFailureBeforeTurnStartedSettlesTurn(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	providerID := "muse-prompt-admission"
	config := srv.store.LoadDaemonConfig()
	providers, _ := config["providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
		config["providers"] = providers
	}
	providers[providerID] = map[string]any{
		"enabled": true,
		"extends": "muse",
		"command": []any{exe, "-test.run=^TestMusePromptAdmissionFixtureHelper$", "--"},
		"env":     map[string]any{"BYSPACE_MUSE_PROMPT_ADMISSION_HELPER": "1"},
	}
	if _, err := srv.store.SaveDaemonConfigChecked(config); err != nil {
		t.Fatal(err)
	}
	const parentID = "muse-notify-parent"
	rec := store.AgentRecord{
		ID:         parentID,
		Provider:   providerID,
		Cwd:        t.TempDir(),
		LastStatus: "idle",
		Config:     &store.AgentConfig{},
	}
	child := store.AgentRecord{
		ID:            "muse-notify-child",
		Provider:      "mock",
		Cwd:           rec.Cwd,
		LastStatus:    "idle",
		ParentAgentID: &rec.ID,
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.UpsertAgent(child); err != nil {
		t.Fatal(err)
	}

	first := deliveryRequest(t, srv, `{"type":"agent.message.send.request","requestId":"first","agentId":"muse-notify-parent","text":"first"}`, "agent.message.send.response")
	if first["accepted"] != true {
		t.Fatalf("first send: %v", first)
	}
	_ = deliveryRequest(t, srv, `{"type":"agent.commands.list.request","requestId":"finish-first","agentId":"muse-notify-parent"}`, "agent.commands.list.response")
	firstDone := deliveryRequest(t, srv, `{"type":"agent.wait_for_finish.request","requestId":"wait-first","agentId":"muse-notify-parent","turn":{},"timeoutMs":5000}`, "agent.wait_for_finish.response")
	if firstDone["state"] != "completed" || firstDone["status"] != "idle" {
		t.Fatalf("first turn did not complete: %v", firstDone)
	}

	// The notification prompt is accepted, promptSession returns and the caller
	// releases its admission, but the fixture has not delivered turn/started yet.
	srv.notifyParentChildFinished(context.Background(), child.ID, "build", finishReasonFinished)
	_ = deliveryRequest(t, srv, `{"type":"agent.commands.list.request","requestId":"crash-second","agentId":"muse-notify-parent"}`, "agent.commands.list.response")
	secondDone := deliveryRequest(t, srv, `{"type":"agent.wait_for_finish.request","requestId":"wait-second","agentId":"muse-notify-parent","turn":{},"timeoutMs":5000}`, "agent.wait_for_finish.response")
	if secondDone["state"] != "failed" || secondDone["status"] != "error" {
		t.Fatalf("accepted prompt failure was not settled: %v", secondDone)
	}
	errText, _ := secondDone["error"].(string)
	if !strings.Contains(errText, "exit status 1") {
		t.Fatalf("turn failure error = %q, want process exit", errText)
	}
	agent := deliveryRequest(t, srv, `{"type":"agent.get.request","requestId":"fetch","agentId":"muse-notify-parent"}`, "agent.get.response")
	snapshot, _ := agent["agent"].(map[string]any)
	lastError, _ := snapshot["lastError"].(string)
	if !strings.Contains(lastError, "exit status 1") {
		t.Fatalf("turn failure was not durable: %v", agent)
	}
}
