package daemon

import (
	"cmp"
	"slices"
	"strings"
)

func piModelLabel(raw result) string {
	name := cmp.Or(strings.Join(strings.Fields(str(raw["name"])), " "), strings.TrimSpace(str(raw["id"])))
	if !strings.Contains(name, " ") {
		if path := strings.TrimRight(name, "/"); path != "" {
			name = path[strings.LastIndex(path, "/")+1:]
		}
		name = strings.Join(strings.Fields(strings.ReplaceAll(name, "_", " ")), " ")
	}
	if vendor, label, ok := strings.Cut(name, ": "); ok && !strings.ContainsAny(vendor, "(),") && strings.LastIndex(vendor, "[") <= strings.LastIndex(vendor, "]") {
		return strings.TrimSpace(label)
	}
	return name
}

var piEfforts = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}
var effortLabels = map[string]string{"auto": "Auto", "off": "Off", "minimal": "Minimal", "low": "Low", "medium": "Medium", "high": "High", "xhigh": "XHigh", "max": "Max", "persistent": "Persistent"}

var piEffortHints = map[string]string{
	"auto": "OMP picks the effort each turn", "off": "No extra reasoning", "minimal": "Light reasoning", "low": "Faster reasoning", "medium": "Balanced reasoning", "high": "Deeper reasoning", "xhigh": "Very deep reasoning", "max": "Extreme reasoning", "persistent": "Long-running reasoning",
}

func piLevels(raw result) ([]string, string) {
	mapping := object(raw["thinkingLevelMap"])
	var levels []string
	selected := ""
	medium := slices.Index(piEfforts, "medium")
	for index, id := range piEfforts {
		value, known := mapping[id]
		if known && value == nil || !known && (id == "xhigh" || id == "max") {
			continue
		}
		levels = append(levels, id)
		if selected == "" && index >= medium {
			selected = id
		}
	}
	if selected == "" && len(levels) > 0 {
		selected = levels[len(levels)-1]
	}
	return levels, cmp.Or(selected, "off")
}

func ompLevels(raw result) ([]string, string) {
	thinking := object(raw["thinking"])
	allowed := array(thinking["efforts"])
	levels := []string{"auto"}
	selected := ""
	for _, id := range slices.Concat([]string{"auto"}, piEfforts, []string{"persistent"}) {
		if !slices.Contains(allowed, any(id)) {
			continue
		}
		if id != "auto" {
			levels = append(levels, id)
		}
		if selected == "" || thinking["defaultLevel"] == id {
			selected = id
		}
	}
	if selected == "" {
		// Old OMP versions omit efforts. Persistent needs explicit support.
		return append(levels, piEfforts...), "medium"
	}
	return levels, selected
}

func piModel(protocol string, raw result) result {
	id := str(raw["provider"]) + "/" + str(raw["id"])
	item := result{"id": id, "label": piModelLabel(raw), "description": id}
	if raw["reasoning"] != true {
		return item
	}
	var ids []string
	var selected string
	if protocol == "omp" {
		ids, selected = ompLevels(raw)
	} else {
		ids, selected = piLevels(raw)
	}
	options := make([]result, 0, len(ids))
	for _, id := range ids {
		hint := piEffortHints[id]
		if protocol == "omp" {
			switch id {
			case "xhigh":
				hint = "Extra-high reasoning"
			case "max":
				hint = "Maximum reasoning"
			}
		}
		options = append(options, result{"id": id, "label": effortLabels[id], "description": hint, "isDefault": id == selected})
	}
	item["thinkingOptions"], item["defaultThinkingOptionId"] = options, selected
	return item
}
