package providers

import (
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type acpReasoningEffort struct {
	ID          string
	Value       string
	Label       string
	Description string
	IsDefault   bool
}

func acpPerModelThinking(providerID string) bool {
	return providerID == "antigravity" || providerID == "agy" || providerID == "kimi"
}

func acpModelConfigMetadata(options []any) map[string]map[string]any {
	out := make(map[string]map[string]any)
	modelOption := acpOption(options, "model")
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		category, _ := option["category"].(string)
		if category == "" {
			category, _ = option["id"].(string)
		}
		if category != "model" || option["id"] != modelOption.id {
			continue
		}
		choices, _ := option["options"].([]any)
		collectACPModelMetadata(choices, out)
	}
	return out
}

func collectACPModelMetadata(options []any, out map[string]map[string]any) {
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		if nested, ok := option["options"].([]any); ok {
			collectACPModelMetadata(nested, out)
			continue
		}
		id, _ := option["value"].(string)
		if id == "" {
			id, _ = option["id"].(string)
		}
		metadata, _ := option["_meta"].(map[string]any)
		if id != "" && metadata != nil {
			out[id] = metadata
		}
	}
}

func acpThinkingFromMetadata(metadata map[string]any, active bool, sessionChoices []ModeDefinition, current string) ([]sdk.ThinkingOption, string) {
	if metadata == nil {
		return acpThinkingOptions(sessionChoices, current)
	}
	if supports, ok := metadata["supportsReasoningEffort"].(bool); ok && !supports {
		return nil, ""
	}

	efforts, hasEfforts := metadata["reasoningEfforts"].([]any)
	levels, hasLevels := metadata["thinking_levels"].([]any)
	if hasEfforts && len(efforts) == 0 || hasLevels && len(levels) == 0 {
		return nil, ""
	}
	var parsed []acpReasoningEffort
	if hasEfforts {
		for _, raw := range efforts {
			entry, _ := raw.(map[string]any)
			id, _ := entry["id"].(string)
			value, _ := entry["value"].(string)
			label, _ := entry["label"].(string)
			description, _ := entry["description"].(string)
			isDefault, _ := entry["default"].(bool)
			if id == "" {
				return fallbackACPThinking(metadata, sessionChoices, current)
			}
			parsed = append(parsed, acpReasoningEffort{ID: id, Value: value, Label: label, Description: description, IsDefault: isDefault})
		}
	} else if hasLevels {
		for _, raw := range levels {
			level, _ := raw.(string)
			level = strings.TrimSpace(level)
			if level == "" {
				return fallbackACPThinking(metadata, sessionChoices, current)
			}
			parsed = append(parsed, acpReasoningEffort{ID: level, Label: strings.ToUpper(level[:1]) + level[1:]})
		}
	} else {
		return fallbackACPThinking(metadata, sessionChoices, current)
	}

	seen := make(map[string]struct{}, len(parsed))
	ids := make([]string, len(parsed))
	defaultID := ""
	for i, effort := range parsed {
		id := effort.Value
		if id == "" {
			id = effort.ID
		}
		if _, exists := seen[id]; exists {
			return fallbackACPThinking(metadata, sessionChoices, current)
		}
		seen[id] = struct{}{}
		ids[i] = id
		if effort.IsDefault {
			defaultID = id
		}
	}
	suggested, _ := metadata["reasoningEffort"].(string)
	_, currentSupported := seen[current]
	_, suggestedSupported := seen[suggested]
	if active && currentSupported {
		defaultID = current
	} else if suggested != "" && suggestedSupported {
		defaultID = suggested
	} else if hasLevels && currentSupported {
		defaultID = current
	}
	options := make([]sdk.ThinkingOption, 0, len(parsed))
	for i, effort := range parsed {
		options = append(options, sdk.ThinkingOption{ID: ids[i], Label: effort.Label, Description: effort.Description, IsDefault: ids[i] == defaultID})
	}
	return options, defaultID
}

func fallbackACPThinking(metadata map[string]any, sessionChoices []ModeDefinition, current string) ([]sdk.ThinkingOption, string) {
	if supports, ok := metadata["supportsReasoningEffort"].(bool); ok && !supports {
		return nil, ""
	}
	return acpThinkingOptions(sessionChoices, current)
}

func acpThinkingOptions(choices []ModeDefinition, current string) ([]sdk.ThinkingOption, string) {
	options := make([]sdk.ThinkingOption, 0, len(choices))
	defaultID := ""
	for _, choice := range choices {
		selected := choice.ID == current
		if selected {
			defaultID = choice.ID
		}
		options = append(options, sdk.ThinkingOption{ID: choice.ID, Label: choice.Label, Description: choice.Description, IsDefault: selected})
	}
	return options, defaultID
}
