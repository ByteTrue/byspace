package providers

import (
	"slices"
	"strings"
)

type acpConfigOption struct {
	id, current string
	choices     []ModeDefinition
	hasChoices  bool
}

// Category identifies the control, while id is the opaque key for writes.
// A canonical model ID disambiguates agents that group other controls under "model".
func acpOption(options []any, category string) acpConfigOption {
	if category == "model" {
		for _, raw := range options {
			option, _ := raw.(map[string]any)
			if option["id"] == "model" && (option["category"] == "model" || option["category"] == nil || option["category"] == "") {
				options = []any{option}
				break
			}
		}
	}
	var match map[string]any
	for _, raw := range options {
		option, _ := raw.(map[string]any)
		kind, _ := option["category"].(string)
		if kind == "" {
			kind, _ = option["id"].(string)
		}
		if kind != category {
			continue
		}
		if match != nil {
			return acpConfigOption{}
		}
		match = option
	}
	typ, _ := match["type"].(string)
	current, ok := match["currentValue"].(string)
	if typ != "" && typ != "select" || !ok && match["currentValue"] != nil {
		return acpConfigOption{}
	}
	id, _ := match["id"].(string)
	option := acpConfigOption{id: id, current: current}
	if strings.TrimSpace(id) != "" {
		if values, ok := match["options"].([]any); ok {
			option.hasChoices = true
			option.choices = acpChoices(values)
			if !option.contains(current) {
				option.current = ""
			}
		}
	}
	return option
}

// The config selector is authoritative when both ACP catalog forms are advertised.
func (s *ACPSession) modelChoicesLocked() []ModeDefinition {
	option := acpOption(s.configOptions, "model")
	if option.hasChoices {
		return option.choices
	}
	choices := make([]ModeDefinition, 0, len(s.nativeModels))
	for _, model := range s.nativeModels {
		choices = append(choices, ModeDefinition{ID: model.ID, Label: model.Name})
	}
	return choices
}

// RestoreACPSelection reports whether native load needs the saved model controls.
func (spec ProviderSpec) RestoreACPSelection() bool {
	return acpPresetFor(spec.acpPreset).restoreSavedSelection
}

func (spec ProviderSpec) ResolveModelSelection(modelID string, modelIDs []string) (string, string) {
	return resolveACPModelSelection(spec.acpPreset, modelID, modelIDs)
}

// resolveACPModelSelection recognizes saved Antigravity stream-json selections only when
// the negotiated catalog has the base model but not the exact suffix-bearing ID.
// The caller must select the base before checking whether the returned thinking level exists.
func resolveACPModelSelection(providerID, modelID string, modelIDs []string) (string, string) {
	if !acpPresetFor(providerID).suffixModelSelection || slices.Contains(modelIDs, modelID) {
		return modelID, ""
	}
	index := strings.LastIndexByte(modelID, '-')
	if index < 0 {
		return modelID, ""
	}
	base, level := modelID[:index], modelID[index+1:]
	if !slices.Contains(modelIDs, base) {
		return modelID, ""
	}
	switch level {
	case "xhigh", "high", "medium", "low", "minimal":
		return base, level
	default:
		return modelID, ""
	}
}

func (option acpConfigOption) contains(value string) bool {
	return slices.ContainsFunc(option.choices, func(choice ModeDefinition) bool { return choice.ID == value })
}

func acpChoices(values []any) []ModeDefinition {
	var choices []ModeDefinition
	for _, raw := range values {
		entry, _ := raw.(map[string]any)
		if group, ok := entry["options"].([]any); ok {
			choices = append(choices, acpChoices(group)...)
			continue
		}
		id, _ := raw.(string)
		if entry != nil {
			id, _ = entry["value"].(string)
			if entry["value"] == nil {
				id, _ = entry["id"].(string)
			}
		}
		if strings.TrimSpace(id) == "" && (entry == nil || entry["value"] != "") {
			continue
		}
		label, _ := entry["name"].(string)
		if label == "" && id == "" {
			label = "Default"
		}
		if label == "" {
			label = id
		}
		description, _ := entry["description"].(string)
		choices = append(choices, ModeDefinition{ID: id, Label: label, Description: description})
	}
	return choices
}
