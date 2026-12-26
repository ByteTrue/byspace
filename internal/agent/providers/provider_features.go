package providers

import "github.com/ByteTrue/byspace/internal/agent/sdk"

// ProviderFeaturesFor returns a provider's features, filtered to what the chosen model supports.
func ProviderFeaturesFor(provider, modelID string) []FeatureDefinition {
	return ProviderFeaturesForSpec(GetProviderSpec(provider), modelID)
}

// ProviderFeaturesForSpec resolves the controls offered by a provider model.
func ProviderFeaturesForSpec(spec ProviderSpec, modelID string) []FeatureDefinition {
	if len(spec.Features) == 0 {
		return spec.Features
	}
	switch spec.Protocol {
	case "claude-stream":
		out := make([]FeatureDefinition, 0, len(spec.Features))
		for _, feature := range spec.Features {
			if (feature.ID == "fast" || feature.ID == "fast_mode") && !ClaudeModelSupportsFastMode(modelID) {
				continue
			}
			out = append(out, feature)
		}
		return out
	case "codex-rpc":
		return filterCodexFeatures(spec.Features)
	default:
		return spec.Features
	}
}

// ProviderFeaturesForModel adds model-specific controls discovered from a live catalog entry.
func ProviderFeaturesForModel(spec ProviderSpec, model sdk.CatalogModel) []FeatureDefinition {
	features := ProviderFeaturesForSpec(spec, model.ID)
	if spec.Protocol == "claude-stream" {
		independent, _ := model.Metadata["independentUltracode"].(bool)
		if independent && ClaudeModelSupportsUltracode(model.ID) {
			features = append(features, FeatureDefinition{
				ID: "ultracode", Label: "Ultracode", Description: "Let Claude plan workflows for substantive tasks",
				Kind: "toggle", DefaultValue: false,
			})
		}
		return features
	}
	if spec.Protocol == "codex-rpc" {
		return codexModelFeatures(features, model)
	}
	return features
}

// ProviderFeaturesForModelSpec also resolves aliases when the model came from a merged catalog.
func ProviderFeaturesForModelSpec(spec ProviderSpec, modelID string, models []sdk.CatalogModel) []FeatureDefinition {
	for _, model := range models {
		matches := model.ID == modelID
		if !matches {
			for _, alias := range model.Aliases {
				if alias == modelID {
					matches = true
					break
				}
			}
		}
		if matches {
			return ProviderFeaturesForModel(spec, model)
		}
	}
	return ProviderFeaturesForSpec(spec, modelID)
}
