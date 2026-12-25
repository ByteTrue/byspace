package providers

import (
	"strings"
	"testing"
)

func fakeACPOptions(model, mode, effort string) []any {
	choice := func(id, label string) any { return map[string]any{"value": id, "name": label} }
	return []any{
		map[string]any{"id": "engine", "type": "select", "category": "model", "currentValue": model, "options": []any{
			map[string]any{"group": "local", "name": "Local", "options": []any{choice("a", "Alpha"), choice("b", "Beta")}},
		}},
		map[string]any{"id": "behavior", "type": "select", "category": "mode", "currentValue": mode, "options": []any{choice("run", "Run"), choice("plan", "Plan")}},
		map[string]any{"id": "budget", "type": "select", "category": "thought_level", "currentValue": effort, "options": []any{choice("low", "Low"), choice("high", "High")}},
	}
}

func TestACPConfigRefresh(t *testing.T) {
	config := fakeACPConformanceConfig(t, "config,continuation,remove-effort,modes", "")
	spec := requireProviderSpec(t, "fake", config)
	s, err := startACPSession(t.Context(), LaunchConfig{
		Provider: "fake", ProviderConfig: config, Cwd: t.TempDir(), Env: acpConformanceEnvironment(config),
		SessionHandle: "acp-conformance-session", Model: "a", ModeID: "mode-b", ThinkingOptionID: "high",
	}, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, _ := s.GetState(t.Context())
	if state.Model == nil || state.Model.ID != "b" || state.ThinkingLevel != "low" || s.modeID != "mode-a" {
		t.Fatalf("loaded state: %+v, mode %q", state, s.modeID)
	}
	if !s.Capabilities().CanSelectModel {
		t.Error("missing model selector")
	}
	if err := s.SetMode(t.Context(), "mode-b"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetModel(t.Context(), "fake", "a"); err != nil {
		t.Fatal(err)
	}
	state, _ = s.GetState(t.Context())
	if state.ThinkingLevel != "" || s.Capabilities().CanSelectThinking || s.modeID != "mode-b" {
		t.Errorf("stale effort or overwritten native mode: %+v, mode %q", state, s.modeID)
	}
	if err := s.SetThinkingLevel(t.Context(), "low"); err == nil {
		t.Error("accepted removed effort")
	}
}

func TestACPConfigUpdateRejectsAmbiguousAndUnsupportedOptions(t *testing.T) {
	var events []map[string]any
	s := newACPUpdateTestSession(&events)
	defer s.frames.Stop()
	update := func(options []any) {
		acpUpdate(s, map[string]any{"sessionUpdate": "config_option_update", "configOptions": options})
	}
	update(fakeACPOptions("b", "plan", "high"))
	if !s.Capabilities().SupportsDynamicModes || s.modeID != "plan" || s.thinking != "high" {
		t.Fatal("config selections missing")
	}
	events = nil
	update([]any{
		map[string]any{"id": "primary", "category": "model", "currentValue": "x", "options": []any{"x", "y"}},
		map[string]any{"id": "secondary", "category": "model", "currentValue": "y", "options": []any{"x", "y"}},
		map[string]any{"id": "mode", "type": "boolean", "currentValue": true},
		map[string]any{"id": "thought_level", "currentValue": "high", "options": []any{false, true}},
	})
	caps := s.Capabilities()
	if caps.CanSelectModel || caps.SupportsDynamicModes || caps.CanSelectThinking || s.thinking != "" {
		t.Fatalf("unsupported controls: %+v, effort %q", caps, s.thinking)
	}
	if len(events) != 1 || events[0]["type"] != "thinking_option_changed" || events[0]["thinkingOptionId"] != "" {
		t.Fatalf("unexpected selection events: %+v", events)
	}
}

func TestACPConfigLegacyWithoutOptions(t *testing.T) {
	config := fakeACPConformanceConfig(t, "", "thinking-unacknowledged")
	spec := requireProviderSpec(t, "fake", config)
	s, err := startACPSession(t.Context(), LaunchConfig{
		Provider: "fake", ProviderConfig: config, Cwd: t.TempDir(), Env: acpConformanceEnvironment(config),
		Model: "a", ModeID: "run",
	}, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, _ := s.GetState(t.Context())
	if state.Model == nil || state.Model.ID != "a" || state.ThinkingLevel != "" || s.modeID != "run" {
		t.Fatalf("legacy state: %+v, mode %q", state, s.modeID)
	}
	if s.Capabilities().CanSelectThinking {
		t.Error("advertised thinking without config options")
	}
	if err := s.SetThinkingLevel(t.Context(), "high"); err == nil {
		t.Error("sent an unadvertised thought_level")
	}
}

func TestACPConfigSelection(t *testing.T) {
	report := runFakeACPConformance(t, fakeACPConformanceConfig(t, "config", ""))
	for _, kind := range []string{"model", "mode", "thinking"} {
		requireACPConformanceStatus(t, report, kind, ACPCheckPass)
	}
}

func TestCursorAdvertisesParameterizedModelPicker(t *testing.T) {
	caps := acpProviderClientCapabilities("cursor", nil)
	meta, _ := caps["_meta"].(map[string]any)
	if meta["parameterizedModelPicker"] != true {
		t.Fatalf("client capability metadata = %+v", meta)
	}
}

func TestCursorCatalogMapsExtensionModelsAndFastFeature(t *testing.T) {
	entries := []any{map[string]any{
		"value": "claude-4.8", "name": "Claude 4.8",
		"configOptions": []any{map[string]any{
			"id": "thought_level", "category": "thought_level", "type": "select", "currentValue": "high",
			"options": []any{map[string]any{"value": "low", "name": "Low"}, map[string]any{"value": "high", "name": "High"}},
		}},
	}}
	models := mapCursorACPModels("work", entries, "claude-4.8")
	if len(models) != 1 || models[0].Provider != "work" || !models[0].IsDefault || models[0].DefaultThinkingOptionID != "high" || len(models[0].ThinkingOptions) != 2 {
		t.Fatalf("Cursor models = %+v", models)
	}
	features := acpFeaturesForProvider("cursor", []any{map[string]any{
		"id": "fast", "category": "fast", "type": "select", "currentValue": "on",
		"options": []any{map[string]any{"value": "on", "name": "On"}, map[string]any{"value": "off", "name": "Off"}},
	}})
	if len(features) != 1 || features[0].ID != "fast" || features[0].Kind != "select" || features[0].DefaultValue != "on" {
		t.Fatalf("Cursor features = %+v", features)
	}
}

func TestACPProviderFeaturesExposeCopilotCustomAgents(t *testing.T) {
	features := acpFeaturesForProvider("copilot", []any{map[string]any{
		"id": "agent", "category": "_agent", "type": "select", "currentValue": "review",
		"options": []any{
			map[string]any{"value": "review", "name": "Review", "description": "Review code"},
			map[string]any{"value": "default", "name": "Default"},
		},
	}})
	if len(features) != 1 || features[0].ID != "agent" || features[0].Kind != "select" || features[0].DefaultValue != "review" || len(features[0].Options) != 2 {
		t.Fatalf("features = %+v", features)
	}
	if got := acpFeaturesForProvider("cursor", []any{map[string]any{"id": "agent", "category": "_agent", "type": "select", "options": []any{map[string]any{"value": "review"}}}}); len(got) != 0 {
		t.Fatalf("non-Copilot features = %+v", got)
	}
}

func TestACPConfigCatalog(t *testing.T) {
	catalog, err := FetchACPProviderCatalog(t.Context(), "fake", fakeACPConformanceConfig(t, "config", ""), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Models) != 2 || catalog.Models[0].ID != "a" || catalog.Models[1].Label != "Beta" || !catalog.Models[1].IsDefault || !catalog.Models[1].IsSelectable {
		t.Fatalf("models: %+v", catalog.Models)
	}
	if len(catalog.Modes) != 2 || catalog.Modes[1].ID != "plan" || catalog.Modes[1].Label != "Plan" {
		t.Fatalf("modes: %+v", catalog.Modes)
	}
	if len(catalog.Models[1].ThinkingOptions) != 2 || catalog.Models[1].DefaultThinkingOptionID != "low" || len(catalog.Models[0].ThinkingOptions) != 2 || catalog.Models[0].DefaultThinkingOptionID != "low" {
		t.Fatalf("per-model effort fallback: %+v", catalog.Models)
	}
}

func TestGenericACPFeaturesExposeAutoAccept(t *testing.T) {
	features := acpFeaturesForProvider("custom-acp", nil)
	if len(features) != 1 || features[0].ID != "auto_accept" || features[0].Kind != "toggle" || features[0].DefaultValue != false {
		t.Fatalf("generic ACP features = %+v", features)
	}
}

func TestCopilotCustomAgentIncludesSelectableDefault(t *testing.T) {
	options := []any{map[string]any{
		"id": "agent", "category": "_agent", "type": "select", "currentValue": "review",
		"options": []any{map[string]any{"value": "review", "name": "Review"}, map[string]any{"value": "", "name": "Default"}},
	}}
	features := acpFeaturesForProvider("copilot", options)
	if len(features) != 1 || len(features[0].Options) != 2 || features[0].Options[0].ID != "review" || features[0].Options[1].ID != "" || features[0].Options[1].Label != "Default" {
		t.Fatalf("Copilot Agent options = %+v", features)
	}
	if option := acpOption(options, "_agent"); !option.contains("") {
		t.Fatal("Copilot Agent cannot restore its default")
	}
}

func TestCursorUnsupportedModelCatalogErrorIsActionable(t *testing.T) {
	err := cursorCatalogError(&acpRPCError{Code: -32601, Message: "method not found"})
	if err == nil || !strings.Contains(err.Error(), "Update Cursor CLI") || !strings.Contains(err.Error(), "cursor/list_available_models") {
		t.Fatalf("catalog error = %v", err)
	}
}

func TestACPAutoAcceptProviderOptionOverridesFeatureValue(t *testing.T) {
	if !acpAutoAcceptEnabled(LaunchConfig{FeatureValues: map[string]any{"auto_accept": true}}) {
		t.Fatal("feature fallback did not enable Auto Accept")
	}
	if acpAutoAcceptEnabled(LaunchConfig{
		ProviderOptions: map[string]any{"auto_accept": false},
		FeatureValues:   map[string]any{"auto_accept": true},
	}) {
		t.Fatal("feature value overrode explicit provider option")
	}
}

func TestCopilotSessionNormalizesMissingEmptyAgentToDefault(t *testing.T) {
	session := &ACPSession{provider: "copilot", preset: "copilot", configOptions: []any{map[string]any{
		"id": "agent", "category": "_agent", "type": "select", "currentValue": "review",
		"options": []any{map[string]any{"value": "review", "name": "Review"}},
	}}}
	session.normalizeCopilotCatalogLocked()
	agent := acpOption(session.configOptions, "_agent")
	if !agent.contains("") || len(agent.choices) != 2 {
		t.Fatalf("normalized Copilot Agent option = %+v", agent)
	}
}
