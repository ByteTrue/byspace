package providers

import (
	"fmt"
	"maps"
	"strings"
)

// agy pairs choice fields with optional <key>_other text fields. Keep the native
// schema private and fold only that explicit pair, not arbitrary form fields.
func (s *ACPSession) decorateAntigravityQuestionLocked(request map[string]any, form acpForm, questions []map[string]any) {
	metadata := request["metadata"].(map[string]any)
	id, _ := metadata["toolCallId"].(string)
	index, ok := s.toolIndexByID[id]
	if !ok || index < 0 || index >= len(s.timeline) || s.timeline[index].Item.Metadata["name"] != "ask_question" {
		return
	}
	request["name"] = "ask_question"
	folded := map[string]string{}
	for key, field := range form {
		otherKey := key + "_other"
		other, ok := form[otherKey]
		if !ok || other.required || other.schema["type"] != "string" || len(other.values) != 0 || len(field.values) == 0 {
			continue
		}
		sentinel := ""
		for label, value := range field.values {
			if value == "other" {
				sentinel = label
			}
		}
		if field.required && sentinel == "" {
			continue
		}
		folded[key] = otherKey
	}
	absorbed := map[string]bool{}
	for _, key := range folded {
		absorbed[key] = true
	}
	visible := make([]map[string]any, 0, len(questions))
	for _, question := range questions {
		key := question["id"].(string)
		if absorbed[key] {
			continue
		}
		question["question"] = question["header"]
		if otherKey := folded[key]; otherKey != "" {
			question["allowOther"] = true
			question["allowEmpty"] = false
			question["placeholder"] = form[otherKey].schema["description"]
			options := question["options"].([]map[string]any)
			choices := make([]map[string]any, 0, len(options))
			for _, option := range options {
				if form[key].values[option["label"].(string)] != "other" {
					choices = append(choices, option)
				}
			}
			question["options"] = choices
		}
		visible = append(visible, question)
	}
	metadata["antigravityOther"] = folded
	request["input"] = map[string]any{"questions": visible}
}

func antigravityFormResult(form acpForm, request, response map[string]any) (map[string]any, error) {
	if response["behavior"] != "allow" {
		return form.result(response)
	}
	metadata, _ := request["metadata"].(map[string]any)
	folded, _ := metadata["antigravityOther"].(map[string]string)
	updated, _ := response["updatedInput"].(map[string]any)
	answers, _ := updated["answers"].(map[string]any)
	answers = maps.Clone(answers)
	if answers == nil {
		answers = map[string]any{}
	}
	for key, otherKey := range folded {
		answer, ok := answers[key].(string)
		if !ok || strings.TrimSpace(answer) == "" {
			return nil, fmt.Errorf("invalid ACP answer for %q", key)
		}
		field := form[key]
		labels := []string{answer}
		if field.schema["type"] == "array" {
			labels = strings.Split(answer, ", ")
		}
		var selected, custom []string
		sentinel := ""
		for label, value := range field.values {
			if value == "other" {
				sentinel = label
			}
		}
		for _, label := range labels {
			if value, ok := field.values[label]; ok && value != "other" {
				selected = append(selected, label)
			} else {
				custom = append(custom, label)
			}
		}
		if len(custom) > 0 {
			answers[otherKey] = strings.Join(custom, ", ")
			if sentinel != "" {
				selected = append(selected, sentinel)
			}
		}
		delete(answers, key)
		if len(selected) > 0 {
			answers[key] = strings.Join(selected, ", ")
		}
	}
	projected := maps.Clone(response)
	projected["updatedInput"] = map[string]any{"answers": answers}
	return form.result(projected)
}
