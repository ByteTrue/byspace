package providers

import (
	"encoding/json"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// codexFastModeModels are the models that accept Codex's fast mode.
//
// Ported from codex-feature-definitions.ts, which cites developers.openai.com/codex/speed. Fast mode is
// priority inference at increased usage — a per-model product tier, not a client-side flag — so offering
// it on an unsupported model makes the provider reject the turn.
var codexFastModeModels = map[string]bool{
	"gpt-6-astra":   true,
	"gpt-5.6":       true,
	"gpt-5.6-sol":   true,
	"gpt-5.6-terra": true,
	"gpt-5.6-luna":  true,
	"gpt-5.5":       true,
	"gpt-5.4":       true,
}

// CodexModelSupportsFastMode reports whether a model accepts fast mode.
//
// An unknown or empty model returns false: the toggle is hidden rather than offered and then rejected.
func CodexModelSupportsFastMode(modelID string) bool {
	normalized := strings.TrimSpace(modelID)
	if normalized == "" {
		return false
	}
	return codexFastModeModels[normalized]
}

func validateCodexProviderOptions(spec ProviderSpec, options map[string]any) error {
	for _, key := range []string{"fast_mode", "plan_mode"} {
		if value := options[key]; value != nil {
			if _, ok := value.(bool); !ok {
				return invalidProviderOption(spec.ID, key, "a boolean")
			}
		}
	}
	if value := options["service_tier"]; value != nil {
		if _, ok := value.(string); !ok {
			return invalidProviderOption(spec.ID, "service_tier", "a string")
		}
	}
	if value := options["sandbox_mode"]; value != nil {
		if value != "read-only" && value != "workspace-write" && value != "danger-full-access" {
			return invalidProviderOption(spec.ID, "sandbox_mode", "a native sandbox mode")
		}
	}
	for _, key := range []string{"sandbox_workspace_write", "features"} {
		if value := options[key]; value != nil {
			if _, ok := value.(map[string]any); !ok {
				return invalidProviderOption(spec.ID, key, "an object")
			}
		}
	}
	return nil
}

// filterCodexFeatures keeps accepting fast_mode at runtime for saved sessions,
// but stops offering the legacy toggle: Speed comes from each model's serviceTiers.
func filterCodexFeatures(features []FeatureDefinition) []FeatureDefinition {
	filtered := make([]FeatureDefinition, 0, len(features))
	for _, feature := range features {
		if feature.ID == "fast_mode" {
			continue
		}
		filtered = append(filtered, feature)
	}
	return filtered
}

// codexModelFeatures builds the Speed selector from the selected model's live service tiers.
func codexModelFeatures(features []FeatureDefinition, model sdk.CatalogModel) []FeatureDefinition {
	var tiers []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if raw, exists := model.Metadata["serviceTiers"]; exists {
		if encoded, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(encoded, &tiers)
		}
	}
	options := []sdk.ThinkingOption{{ID: "default", Label: "Normal", IsDefault: true}}
	seen := map[string]bool{"default": true}
	for _, tier := range tiers {
		if tier.ID == "" || seen[tier.ID] {
			continue
		}
		seen[tier.ID] = true
		label := tier.Name
		if label == "" {
			label = tier.ID
		}
		options = append(options, sdk.ThinkingOption{ID: tier.ID, Label: label, Description: tier.Description})
	}
	if len(options) == 1 {
		return features
	}
	feature := FeatureDefinition{
		ID: "service_tier", Label: "Speed", Description: "Choose processing speed. Faster tiers increase usage.",
		Kind: "select", DefaultValue: "default", Options: options,
	}
	insertAt := len(features)
	for i, existing := range features {
		if existing.ID == "plan_mode" {
			insertAt = i
			break
		}
	}
	features = append(features, FeatureDefinition{})
	copy(features[insertAt+1:], features[insertAt:])
	features[insertAt] = feature
	return features
}

func normalizeCodexOptions(options map[string]any) map[string]any {
	legacy, present := options["fast_mode"]
	if !present {
		return options
	}
	fast, valid := legacy.(bool)
	if legacy != nil && !valid {
		return options
	}
	normalized := mergeProviderOptions(nil, options)
	delete(normalized, "fast_mode")
	if _, present := normalized["service_tier"]; !present {
		switch {
		case legacy == nil:
			normalized["service_tier"] = nil
		case fast:
			normalized["service_tier"] = "fast"
		default:
			normalized["service_tier"] = "default"
		}
	}
	return normalized
}
