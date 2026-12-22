package providers

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// The same native catalog drives the picker and the tier sent on the next turn.
func (s *CodexSession) selectedControlModelLocked() *sdk.CatalogModel {
	for i := range s.controlModels {
		model := &s.controlModels[i]
		if model.ID == s.model {
			return model
		}
		for _, alias := range model.Aliases {
			if alias == s.model {
				return model
			}
		}
	}
	if s.model == "" {
		for i := range s.controlModels {
			if s.controlModels[i].IsDefault {
				return &s.controlModels[i]
			}
		}
		if len(s.controlModels) > 0 {
			return &s.controlModels[0]
		}
	}
	return nil
}

func (s *CodexSession) resolveTierLocked(requested string) (string, bool) {
	return resolveCodexTier(requested, s.selectedControlModelLocked(), s.supportsUnadvertisedFlex)
}

func resolveCodexTier(requested string, model *sdk.CatalogModel, supportsUnadvertisedFlex bool) (string, bool) {
	if requested == "default" || requested == "" {
		return "default", true
	}
	if model != nil {
		for _, feature := range ProviderFeaturesForModel(GetProviderSpec("codex"), "codex", *model) {
			if feature.ID != "service_tier" {
				continue
			}
			for _, option := range feature.Options {
				if option.ID == requested {
					return option.ID, true
				}
			}
			if requested == "fast" {
				for _, option := range feature.Options {
					if strings.EqualFold(option.Label, "Fast") {
						return option.ID, true
					}
				}
			}
		}
	}
	if requested == "flex" && supportsUnadvertisedFlex {
		return "flex", true
	}
	return "default", false
}

// NormalizeCodexFeatureValues upgrades saved profile speeds without changing the
// saved profile. An unavailable paid tier becomes explicit Normal on this launch.
func NormalizeCodexFeatureValues(values map[string]any, model sdk.CatalogModel) (map[string]any, error) {
	values = resetCodexControls(values)
	next := maps.Clone(values)
	if next == nil {
		next = map[string]any{}
	}
	requested := ""
	if value, exists := values["service_tier"]; exists {
		var ok bool
		requested, ok = value.(string)
		if !ok {
			return nil, fmt.Errorf("Codex service_tier must be a string")
		}
	} else if value, exists := values["fast_mode"]; exists {
		fast, ok := value.(bool)
		if !ok {
			return nil, fmt.Errorf("Codex fast_mode must be a boolean")
		}
		if fast {
			requested = "fast"
		}
	}
	if value, exists := values["plan_mode"]; exists {
		if _, ok := value.(bool); !ok {
			return nil, fmt.Errorf("Codex plan_mode must be a boolean")
		}
	}
	_, hasTier := values["service_tier"]
	_, hasLegacy := values["fast_mode"]
	if !hasTier && !hasLegacy {
		return next, nil
	}
	tier, _ := resolveCodexTier(requested, &model, false)
	next["service_tier"] = tier
	delete(next, "fast_mode")
	return next, nil
}

func (s *CodexSession) normalizeTierLocked() {
	requested, selected := s.featureValues["service_tier"].(string)
	if !selected {
		if fast, _ := s.featureValues["fast_mode"].(bool); fast {
			requested = "fast"
		}
	}
	tier, available := s.resolveTierLocked(requested)
	if !available {
		if s.featurePreferenceUpdates == nil {
			s.featurePreferenceUpdates = map[string]any{}
		}
		s.featurePreferenceUpdates["service_tier"] = "default"
	}
	values := maps.Clone(s.featureValues)
	if values == nil {
		values = map[string]any{}
	}
	values["service_tier"] = tier
	s.featureValues = values
}

// ApplyFeatureValues accepts only live composer controls. Native policy stays in
// ProviderOptions and requires an explicit restart, never a toggle-shaped patch.
func (s *CodexSession) ApplyFeatureValues(_ context.Context, patch map[string]any) error {
	patch = resetCodexControls(patch)
	s.mu.Lock()
	defer s.mu.Unlock()
	values := maps.Clone(s.featureValues)
	if values == nil {
		values = map[string]any{}
	}
	for key, value := range patch {
		switch key {
		case "service_tier":
			tier, ok := value.(string)
			if !ok {
				return fmt.Errorf("Codex service_tier must be a string")
			}
			resolved, available := s.resolveTierLocked(tier)
			if !available {
				return fmt.Errorf("Codex speed %q is not available for model %q", tier, s.model)
			}
			values[key] = resolved
		case "plan_mode":
			enabled, ok := value.(bool)
			if !ok {
				return fmt.Errorf("Codex plan_mode must be a boolean")
			}
			if _, available := pickCodexCollaborationMode(s.collaborationModes, true); enabled && !available {
				return fmt.Errorf("Codex Plan is not available in this session")
			}
			values[key] = enabled
		case "fast_mode":
			enabled, ok := value.(bool)
			if !ok {
				return fmt.Errorf("Codex fast_mode must be a boolean")
			}
			if _, explicit := patch["service_tier"]; !explicit {
				tier := "default"
				if enabled {
					tier = "fast"
				}
				resolved, available := s.resolveTierLocked(tier)
				if !available {
					return fmt.Errorf("Codex Fast is not available for model %q", s.model)
				}
				values["service_tier"] = resolved
			}
			values[key] = enabled
		default:
			return fmt.Errorf("%w: Codex option %q is not a live control", ErrSettingNeedsRestart, key)
		}
	}
	s.featureValues = values
	if s.featurePreferenceUpdates == nil {
		s.featurePreferenceUpdates = map[string]any{}
	}
	for key := range patch {
		if key == "fast_mode" {
			key = "service_tier"
		}
		s.featurePreferenceUpdates[key] = values[key]
	}
	return nil
}

// FeaturePreferenceUpdates contains only acknowledged changes and safety corrections. It never
// materializes a configured default as Agent intent merely because a session was opened.
func (s *CodexSession) FeaturePreferenceUpdates() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.featurePreferenceUpdates)
}

func resetCodexControls(values map[string]any) map[string]any {
	next := maps.Clone(values)
	for _, key := range []string{"service_tier", "plan_mode", "fast_mode"} {
		if value, present := next[key]; present && value == nil {
			if key == "service_tier" {
				next[key] = "default"
			} else {
				next[key] = false
			}
		}
	}
	return next
}

func validateCodexMode(mode string) error {
	if mode == "" {
		return nil
	}
	if _, ok := codexModePresets[mode]; !ok {
		return fmt.Errorf("unknown Codex mode %q", mode)
	}
	return nil
}

func (s *CodexSession) validateThinkingLocked(level string) error {
	if level == "" || level == "default" {
		return nil
	}
	model := s.selectedControlModelLocked()
	if model != nil {
		for _, option := range model.ThinkingOptions {
			if option.ID == level {
				return nil
			}
		}
	}
	return fmt.Errorf("Codex thinking %q is not available for model %q", level, s.model)
}

// ModeDefinitions keeps Auto-review out of the picker on older native processes.
func (s *CodexSession) ModeDefinitions() []ModeDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	modes := make([]ModeDefinition, 0, len(GetProviderSpec("codex").Modes))
	for _, mode := range GetProviderSpec("codex").Modes {
		if mode.ID != "auto-review" || s.autoReviewEnabled {
			modes = append(modes, mode)
		}
	}
	return modes
}

// FeatureDefinitions belongs to the running native catalog, not static provider defaults.
func (s *CodexSession) FeatureDefinitions() []FeatureDefinition {
	s.mu.Lock()
	defer s.mu.Unlock()
	model := s.selectedControlModelLocked()
	if model == nil {
		model = &sdk.CatalogModel{}
		if s.supportsUnadvertisedFlex {
			model.Metadata = map[string]any{"serviceTiers": []any{map[string]any{"id": "flex", "name": "Flex", "description": "Slower processing, reduced usage"}}}
		}
	}
	features := ProviderFeaturesForModel(GetProviderSpec("codex"), "codex", *model)
	if _, available := pickCodexCollaborationMode(s.collaborationModes, true); !available {
		out := make([]FeatureDefinition, 0, len(features))
		for _, feature := range features {
			if feature.ID != "plan_mode" {
				out = append(out, feature)
			}
		}
		features = out
	}
	return features
}

// EffectiveFeatureValues reports normalized next-turn controls, not a native in-flight mutation.
func (s *CodexSession) EffectiveFeatureValues() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.featureValues)
}
