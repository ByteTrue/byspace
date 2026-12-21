package providers

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ACP v1 elicitation/create. Keep the native choices private: updatedInput is
// supplied by the client and must never redefine the agent's schema.
type acpForm map[string]acpField
type acpField struct {
	schema   map[string]any
	required bool
	external bool
	values   map[string]string
}

func (s *ACPSession) handleElicitation(rpcID any, params map[string]any) {
	message, _ := params["message"].(string)
	var form acpForm
	var questions []map[string]any
	switch params["mode"] {
	case "form":
		schema, _ := params["requestedSchema"].(map[string]any)
		form, questions = acpFormQuestions(schema, message)
	case "url":
		id, _ := params["elicitationId"].(string)
		link, _ := params["url"].(string)
		if id != "" && safeQuestionURL(link) {
			form = acpForm{id: {external: true, required: true}}
			questions = []map[string]any{externalQuestion(id, message, message, link)}
		}
	}
	s.mu.Lock()
	sid, interactive := s.sessionID, len(s.eventSubscribers) > 0
	s.mu.Unlock()
	requestScope := params["requestId"] != nil && params["sessionId"] == nil && params["toolCallId"] == nil
	sessionScope := sid != "" && params["sessionId"] == sid && params["requestId"] == nil
	if message == "" || form == nil || (!requestScope && !sessionScope) {
		_ = s.sendJSON(map[string]any{"jsonrpc": "2.0", "id": rpcID, "error": map[string]any{"code": -32602, "message": "Unsupported ACP elicitation"}})
		return
	}
	// Request-scoped interactions run outside a session. There is no
	// questionnaire host during negotiation or history discovery.
	if requestScope || !interactive {
		_ = s.sendJSON(map[string]any{"jsonrpc": "2.0", "id": rpcID, "result": map[string]any{"action": "cancel"}})
		return
	}
	request := map[string]any{
		"id": fmt.Sprintf("acp_elicitation_%v", rpcID), "provider": s.provider, "name": "elicitation", "kind": "question", "title": message,
		"input": map[string]any{"questions": questions}, "metadata": map[string]any{"toolCallId": params["toolCallId"]},
	}
	if isAntigravity(s.provider) {
		s.mu.Lock()
		s.decorateAntigravityQuestionLocked(request, form, questions)
		s.mu.Unlock()
	}
	s.publishACPPermission(rpcID, request, form)
}

func acpFormQuestions(schema map[string]any, message string) (acpForm, []map[string]any) {
	properties, _ := schema["properties"].(map[string]any)
	if len(properties) == 0 || (schema["type"] != nil && schema["type"] != "object") {
		return nil, nil
	}
	required := map[string]bool{}
	names, ok := schema["required"].([]any)
	if !ok && schema["required"] != nil {
		return nil, nil
	}
	for _, name := range names {
		key, _ := name.(string)
		if properties[key] == nil {
			return nil, nil
		}
		required[key] = true
	}
	form := make(acpForm, len(properties))
	questions := make([]map[string]any, 0, len(properties))
	for _, key := range slices.Sorted(maps.Keys(properties)) {
		property, _ := properties[key].(map[string]any)
		field := acpField{schema: property, required: required[key], values: map[string]string{}}
		options := field.options()
		if key == "" || options == nil {
			return nil, nil
		}
		title, _ := property["title"].(string)
		if title == "" {
			title = key
		}
		prompt := message + "\n" + title
		if description, _ := property["description"].(string); description != "" {
			prompt += "\n" + description
		}
		questions = append(questions, map[string]any{"id": key, "header": title, "question": prompt, "options": options, "multiSelect": property["type"] == "array", "allowEmpty": !field.required})
		form[key] = field
	}
	return form, questions
}

func (f acpField) options() []map[string]any {
	var choices []any
	titled := false
	switch f.schema["type"] {
	case "integer", "number":
		return []map[string]any{}
	case "boolean":
		choices = []any{"true", "false"}
	case "string":
		if f.schema["oneOf"] != nil {
			choices, _ = f.schema["oneOf"].([]any)
			titled = true
		} else if f.schema["enum"] != nil {
			choices, _ = f.schema["enum"].([]any)
		} else {
			return []map[string]any{}
		}
	case "array":
		items, _ := f.schema["items"].(map[string]any)
		if items["type"] == "string" {
			choices, _ = items["enum"].([]any)
		} else if items["type"] == nil {
			choices, _ = items["anyOf"].([]any)
			titled = true
		}
	}
	if len(choices) == 0 {
		return nil
	}
	options := make([]map[string]any, 0, len(choices))
	next := make(map[string]int)
	for i, choice := range choices {
		value, ok := choice.(string)
		label, description := value, ""
		if titled {
			option, _ := choice.(map[string]any)
			value, ok = option["const"].(string)
			label, _ = option["title"].(string)
			description, _ = option["description"].(string)
		}
		if !ok {
			return nil
		}
		// The questionnaire returns labels joined by ", ". Never split native
		// values or use a repeated title to infer which option was selected.
		label = strings.TrimSpace(label)
		if f.schema["type"] == "array" {
			label = strings.ReplaceAll(label, ",", "，")
		}
		if label == "" {
			label = fmt.Sprintf("(%d)", i+1)
		}
		base := label
		for {
			if _, exists := f.values[label]; !exists {
				break
			}
			next[base]++
			label = fmt.Sprintf("%s (%d)", base, next[base]+1)
		}
		f.values[label] = value
		options = append(options, map[string]any{"label": label, "description": description})
	}
	return options
}

func (form acpForm) result(resp map[string]any) (map[string]any, error) {
	switch resp["behavior"] {
	case "deny":
		// The questionnaire signals dismissal as a denial with this message.
		if resp["interrupt"] == true || resp["message"] == "Dismissed by user" {
			return map[string]any{"action": "cancel"}, nil
		}
		return map[string]any{"action": "decline"}, nil
	case "allow":
	default:
		return nil, fmt.Errorf("expected allow or deny for ACP elicitation")
	}
	updated, _ := resp["updatedInput"].(map[string]any)
	answers, _ := updated["answers"].(map[string]any)
	content := map[string]any{}
	for key, field := range form {
		if field.external {
			if answers[key] != "true" && answers[key] != true {
				return nil, fmt.Errorf("ACP URL requires acknowledgment")
			}
			// URL mode has no requested schema or response content.
			return map[string]any{"action": "accept"}, nil
		}
		answer, ok := answers[key].(string)
		if !field.required && (answers[key] == nil || (ok && answer == "")) {
			continue
		}
		value, valid := field.parse(answer)
		if !ok || !valid {
			return nil, fmt.Errorf("invalid ACP answer for %q", key)
		}
		content[key] = value
	}
	return map[string]any{"action": "accept", "content": content}, nil
}

func (f acpField) inRange(value float64, minKey, maxKey string) bool {
	lower, hasMin := f.schema[minKey].(float64)
	upper, hasMax := f.schema[maxKey].(float64)
	return (!hasMin || value >= lower) && (!hasMax || value <= upper)
}

func (f acpField) parse(answer string) (any, bool) {
	switch f.schema["type"] {
	case "array":
		values := []string{}
		for _, label := range strings.Split(answer, ", ") {
			value, ok := f.values[label]
			if !ok {
				return nil, false
			}
			values = append(values, value)
		}
		return values, f.inRange(float64(len(values)), "minItems", "maxItems")
	case "integer":
		value, err := strconv.ParseInt(answer, 10, 64)
		return value, err == nil && f.inRange(float64(value), "minimum", "maximum")
	case "number":
		value, err := strconv.ParseFloat(answer, 64)
		return value, err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) && f.inRange(value, "minimum", "maximum")
	case "boolean":
		return answer == "true", answer == "true" || answer == "false"
	default:
		if len(f.values) > 0 {
			value, ok := f.values[answer]
			if !ok {
				return nil, false
			}
			answer = value
		}
		return answer, f.inRange(float64(utf8.RuneCountInString(answer)), "minLength", "maxLength")
	}
}
