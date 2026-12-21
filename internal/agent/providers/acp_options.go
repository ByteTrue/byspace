package providers

import (
	"slices"
	"strings"
)

type acpConfigOption struct {
	id, current string
	choices     []ModeDefinition
}

// Category identifies the control, while id is the opaque key for writes.
// Multiple controls in one category cannot be represented by a single picker.
func acpOption(options []any, category string) acpConfigOption {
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
			option.choices = acpChoices(values)
			if !option.contains(current) {
				option.current = ""
			}
		}
	}
	return option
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
