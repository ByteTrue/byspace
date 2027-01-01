package daemon

import "strings"

// The app treats an empty options array as a free-text question. Codex
// also represents this by omitting options or sending null.
func codexQuestions(raw any) []any {
	var questions []any
	for _, value := range array(raw) {
		q := object(value)
		if q["isSecret"] == true {
			return nil
		}
		id, header, prompt := strings.TrimSpace(str(q["id"])), strings.TrimSpace(str(q["header"])), strings.TrimSpace(str(q["question"]))
		if id == "" || header == "" || prompt == "" {
			continue
		}
		options := []any{}
		for _, candidate := range array(q["options"]) {
			option := object(candidate)
			label := strings.TrimSpace(str(option["label"]))
			if label == "" {
				continue
			}
			entry := result{"label": label}
			if description := str(option["description"]); strings.TrimSpace(description) != "" {
				entry["description"] = description
			}
			options = append(options, entry)
		}
		item := result{"id": id, "header": header, "question": prompt, "options": options}
		for _, flag := range []string{"multiSelect", "isOther"} {
			if q[flag] == true {
				item[flag] = true
			}
		}
		questions = append(questions, item)
	}
	return questions
}

func codexQuestionItem(p result, status string, answers result) result {
	questions := array(p["questions"])
	var lines, responses []string
	for _, value := range questions {
		q := object(value)
		text := str(q["header"]) + ": " + str(q["question"])
		var labels []string
		for _, v := range array(q["options"]) {
			labels = append(labels, str(object(v)["label"]))
		}
		if len(labels) > 0 {
			text += "\nOptions: " + strings.Join(labels, ", ")
		}
		lines = append(lines, text)
		id := str(q["id"])
		if values, ok := answers[id].([]string); ok {
			responses = append(responses, id+": "+strings.Join(values, ", "))
		}
	}
	meta := result{"questions": questions}
	if len(responses) > 0 {
		lines = append(lines, "Answers:", strings.Join(responses, "\n"))
		meta["answers"] = answers
	}
	detail := result{"type": "plain_text", "text": strings.Join(lines, "\n\n"), "icon": "brain"}
	item := result{"type": "tool_call", "name": "request_user_input", "callId": p["itemId"], "status": status, "detail": detail, "metadata": meta, "error": nil}
	if status == "failed" {
		item["error"] = result{"message": "Question dismissed"}
	}
	return item
}
