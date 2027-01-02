package daemon

import (
	"cmp"
	"slices"
	"strings"
)

var claudeLevels = []string{"low", "medium", "high", "xhigh", "max"}

// Explicit CLI capabilities take precedence over older manifest defaults.
func claudeModel(raw result) result {
	id := str(raw["value"])
	m := result{"id": id, "label": cmp.Or(str(raw["displayName"]), id)}
	if description := str(raw["description"]); description != "" {
		m["description"] = description
	}
	var levels []string
	for _, value := range array(raw["supportedEffortLevels"]) {
		if level := str(value); slices.Contains(claudeLevels, level) && !slices.Contains(levels, level) {
			levels = append(levels, level)
		}
	}
	preferred := "high"
	base := strings.TrimSuffix(id, "[1m]")
	switch base {
	case "claude-opus-5-6", "claude-opus-5-5", "claude-sonnet-5-6", "claude-sonnet-5-5", "claude-fable-5-2", "claude-haiku-5-5":
		preferred = "medium"
	}
	off := raw["supportsThinkingOff"] == true
	if len(levels) == 0 {
		if raw["supportsEffort"] == false || raw["supportsThinkingOff"] != nil {
			return m
		}
		levels = claudeLevels
		switch base {
		case "claude-haiku-4-5":
			return m
		case "claude-opus-4-6", "claude-sonnet-4-6":
			levels = []string{"low", "medium", "high", "max"}
			off = true
		case "claude-opus-4-7", "claude-opus-4-8", "claude-sonnet-5", "claude-opus-5":
			off = true
		default:
			off = !strings.HasPrefix(base, "claude-")
		}
	}
	if !slices.Contains(levels, preferred) {
		preferred = "high"
		if !slices.Contains(levels, preferred) {
			preferred = levels[0]
		}
	}
	var choices []result
	if off {
		choices = append(choices, result{"id": "off", "label": "Off"})
	}
	for _, level := range levels {
		label := effortLabels[level]
		if level == "xhigh" {
			label = "Extra High"
		}
		choices = append(choices, result{"id": level, "label": label, "isDefault": level == preferred})
	}
	m["thinkingOptions"], m["defaultThinkingOptionId"] = choices, preferred
	return m
}
