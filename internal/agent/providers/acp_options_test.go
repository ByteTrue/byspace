package providers

import "testing"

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
	spec, _ := ProviderSpecForLaunch("fake", config)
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
	spec, _ := ProviderSpecForLaunch("fake", config)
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
	if len(catalog.Models[1].ThinkingOptions) != 2 || catalog.Models[1].DefaultThinkingOptionID != "low" || len(catalog.Models[0].ThinkingOptions) != 0 {
		t.Fatalf("model-specific effort: %+v", catalog.Models)
	}
}
