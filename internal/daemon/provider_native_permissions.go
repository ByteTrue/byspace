package daemon

import (
	"cmp"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
)

func (r *agentRun) nativePermission(id, name string, input result, questions []any, once string) bool {
	if id == "" || name == "" {
		r.fail("Invalid provider request")
		return true
	}
	for _, m := range r.pending {
		if m.Method == "provider/permission" && m.Params["request"] == id {
			return false
		}
	}
	return !r.ask(codexMessage{Method: "provider/permission", Params: result{"request": id, "approvalId": newAgentID(), "name": name, "input": input, "questions": questions, "once": once}})
}

var optionalPlaceholder = regexp.MustCompile(`(?i)\b(optional|skip)\b`)
var commentPrompt = regexp.MustCompile(`(?i)\bcomment\b`)

func nativeTextQuestion(p result) result {
	title := strings.TrimSpace(str(p["title"]))
	q := result{"header": "Response", "options": []result{}, "multiSelect": false}
	if p["method"] == "editor" {
		q["multiline"] = true
		q["question"] = cmp.Or(title, "Edit text")
		return q
	}
	q["question"] = cmp.Or(title, "Enter a value")
	placeholder := str(p["placeholder"])
	if placeholder != "" {
		q["placeholder"] = placeholder
	}
	if optionalPlaceholder.MatchString(placeholder) {
		q["allowEmpty"] = true
		q["dismissLabel"] = "Skip"
		q["question"] = "Optional response"
		if commentPrompt.MatchString(title + "\n" + placeholder) {
			q["question"] = "Optional comment"
		}
	}
	return q
}

func (r *agentRun) nativeUI(p result) bool {
	title := str(p["title"])
	id := str(p["id"])
	if r.client.protocol == "pi" && p["method"] == "input" && title == "BySpace session tool" {
		return r.piTool(id, str(p["placeholder"]))
	}
	switch p["method"] {
	case "input", "editor":
		q := nativeTextQuestion(p)
		return r.nativePermission(id, str(q["question"]), result{}, []any{q}, "text")
	case "confirm":
		input := result{"message": p["message"]}
		if r.client.protocol == "pi" && (title == "Pi: edit" || title == "Pi: write" || title == "Pi: bash") {
			var args result
			if json.Unmarshal([]byte(str(p["message"])), &args) != nil || len(args) == 0 {
				return !r.writeNative(result{"type": "extension_ui_response", "id": id, "confirmed": false})
			}
			input = args
		}
		return r.nativePermission(id, title, input, nil, "confirm")
	case "select":
		options := array(p["options"])
		if strings.HasPrefix(title, "Allow tool: ") && slices.Contains(options, any("Deny")) {
			once := "Approve Once"
			if !slices.Contains(options, any(once)) {
				once = "Approve"
			}
			if slices.Contains(options, any(once)) {
				return r.nativePermission(id, title, result{"message": p["message"]}, nil, once)
			}
		} else {
			var choices []result
			for _, opt := range options {
				if str(opt) != "" {
					choices = append(choices, result{"label": opt, "description": ""})
				}
			}
			if len(choices) > 0 {
				return r.nativePermission(id, "Question", result{"options": options}, []any{result{"header": "Question", "question": title, "options": choices, "multiSelect": false}}, "select")
			}
		}
	case "notify", "setStatus", "setWidget":
		return false
	}
	return !r.writeNative(result{"type": "extension_ui_response", "id": id, "cancelled": true})
}
func (r *agentRun) writeNative(frame result) bool {
	select {
	case r.client.send <- frame:
		return true
	default:
		r.client.cancel()
		return false
	}
}
func (r *agentRun) nativeAnswer(p, response result) result {
	allow := response["behavior"] == "allow"
	raw := object(object(response["updatedInput"])["answers"])
	questions := array(p["questions"])
	switch r.client.protocol {
	case "opencode":
		id := str(p["request"])
		if p["once"] == "form" {
			path := "/api/session/" + r.client.openCode.id + "/form/" + id
			if !allow {
				return result{"path": path, "deleteForm": true}
			}
			answer := openCodeFormAnswer(array(p["fields"]), questions, raw)
			if answer == nil {
				return nil
			}
			return result{"path": path + "/reply", "body": result{"answer": answer}}
		}
		if p["once"] == "question" {
			if !allow {
				return result{"path": "/question/" + id + "/reject", "body": result{}}
			}
			// OpenCode expects one array per question, including skipped questions.
			values := make([][]string, 0, len(questions))
			answered := false
			for _, v := range questions {
				header := str(object(v)["header"])
				key := strings.TrimSpace(header)
				if key == "" || strings.TrimSpace(str(object(v)["question"])) == "" {
					return nil
				}
				answer := str(raw[key])
				if answer == "" {
					answer = str(raw[header])
				}
				parts := []string{}
				for entry := range strings.SplitSeq(answer, ",") {
					if value := strings.TrimSpace(entry); value != "" {
						parts = append(parts, value)
						answered = true
					}
				}
				values = append(values, parts)
			}
			if !answered {
				return nil
			}
			return result{"path": "/question/" + id + "/reply", "body": result{"answers": values}}
		}
		choice := "reject"
		if allow {
			choice = "once"
		}
		if o := r.client.openCode; o != nil && o.v2 {
			return result{"path": "/api/session/" + o.id + "/permission/" + id + "/reply", "body": result{"decision": choice}}
		}
		return result{"path": "/permission/" + id + "/reply", "body": result{"reply": choice}}
	case "claude":
		choice := result{"behavior": "deny", "message": "Denied by user"}
		if allow {
			input := object(p["input"])
			if p["name"] == "AskUserQuestion" {
				answers := result{}
				for _, item := range questions {
					q := object(item)
					text, header := str(q["question"]), str(q["header"])
					answer := str(raw[text])
					if strings.TrimSpace(answer) == "" && strings.TrimSpace(header) != "" {
						answer = str(raw[header])
					}
					if strings.TrimSpace(text) != "" && strings.TrimSpace(answer) != "" {
						answers[text] = answer
					}
				}
				if len(answers) == 0 {
					return nil
				}
				input = maps.Clone(input)
				input["answers"] = answers
			}
			choice = result{"behavior": "allow", "updatedInput": input}
		} else if p["name"] == "AskUserQuestion" {
			message, ok := response["message"].(string)
			if !ok {
				message = "Permission request denied"
			}
			choice["message"] = message
			if interrupt, ok := response["interrupt"].(bool); ok {
				choice["interrupt"] = interrupt
			}
		}
		return result{"type": "control_response", "response": result{"subtype": "success", "request_id": p["request"], "response": choice}}
	case "pi", "omp":
		frame := result{"type": "extension_ui_response", "id": p["request"]}
		switch p["once"] {
		case "confirm":
			frame["confirmed"] = allow
		case "text":
			if !allow {
				frame["cancelled"] = true
				return frame
			}
			q := object(questions[0])
			value, ok := raw[str(q["header"])].(string)
			if !ok {
				value, ok = raw[str(q["question"])].(string)
			}
			if !ok || (strings.TrimSpace(value) == "" && q["allowEmpty"] != true) {
				return nil
			}
			frame["value"] = value
		case "select":
			if !allow {
				frame["cancelled"] = true
				return frame
			}
			q := object(array(p["questions"])[0])
			answer := str(raw[str(q["header"])])
			if answer == "" {
				answer = str(raw[str(q["question"])])
			}
			if strings.TrimSpace(answer) == "" {
				return nil
			}
			if !slices.Contains(array(object(p["input"])["options"]), any(answer)) {
				return nil
			}
			frame["value"] = answer
		default:
			frame["value"] = "Deny"
			if allow {
				frame["value"] = p["once"]
			}
		}
		return frame
	}
	return nil
}
