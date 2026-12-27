package providers

import "testing"

func TestCopilotInitialModelAlwaysUsesNegotiatedDefault(t *testing.T) {
	if got := copilotInitialModel("default", "gpt-5"); got != "gpt-5" {
		t.Fatalf("default selection = %q", got)
	}
	if got := copilotInitialModel("gpt-5-mini", "gpt-5"); got != "gpt-5-mini" {
		t.Fatalf("explicit selection = %q", got)
	}
}

func TestCopilotToolUpdateMapsConfiguredMCPNames(t *testing.T) {
	session := &ACPSession{provider: "copilot", preset: "copilot", mcpServerNames: []string{"workspace"}}
	update := map[string]any{"kind": "other", "title": "workspace-find_symbol", "toolCallId": "call-1"}
	transformed := session.transformCopilotToolUpdate(update)
	if transformed["title"] != "find_symbol" {
		t.Fatalf("title = %v", transformed["title"])
	}
	mcp, _ := transformed["mcp"].(map[string]any)
	if mcp["server"] != "workspace" || mcp["tool"] != "find_symbol" {
		t.Fatalf("mcp = %+v", mcp)
	}
}

func TestCopilotCatalogNormalizesAutoPilotAndAllowAll(t *testing.T) {
	session := &ACPSession{
		provider: "copilot", preset: "copilot",
		modeID: copilotAutopilotModeID,
		nativeModes: []ModeDefinition{
			{ID: copilotAgentModeID, Label: "Agent"},
			{ID: copilotAutopilotModeID, Label: "Autopilot"},
			{ID: "https://agentclientprotocol.com/protocol/session-modes#plan", Label: "Plan"},
		},
		configOptions: []any{
			map[string]any{
				"id": "mode", "type": "select", "category": "mode", "currentValue": copilotAutopilotModeID,
				"options": []any{
					map[string]any{"value": copilotAgentModeID, "name": "Agent"},
					map[string]any{"value": copilotAutopilotModeID, "name": "Autopilot"},
				},
			},
			map[string]any{"id": copilotAllowAllConfigID, "type": "select", "currentValue": "on"},
		},
	}

	session.normalizeCopilotCatalogLocked()
	if session.modeID != copilotAllowAllModeID {
		t.Fatalf("mode = %q", session.modeID)
	}
	if len(session.nativeModes) != 3 || session.nativeModes[2].ID != copilotAllowAllModeID {
		t.Fatalf("modes = %+v", session.nativeModes)
	}
	modeOption := session.configOptions[0].(map[string]any)
	if modeOption["currentValue"] != copilotAllowAllModeID {
		t.Fatalf("mode current value = %v", modeOption["currentValue"])
	}
	choices := acpChoices(modeOption["options"].([]any))
	if len(choices) != 2 || choices[1].ID != copilotAllowAllModeID {
		t.Fatalf("mode options = %+v", choices)
	}
}

func TestCopilotAutoPilotMapsToAgent(t *testing.T) {
	if got := copilotModeID(copilotAutopilotModeID); got != copilotAgentModeID {
		t.Fatalf("mode = %q", got)
	}
}
