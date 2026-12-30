package daemon

import (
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

func (r *agentRun) nativeUI(p result) bool {
	title := str(p["title"])
	id := str(p["id"])
	switch p["method"] {
	case "confirm":
		return r.nativePermission(id, title, result{"message": p["message"]}, nil, "confirm")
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
	answers := result{}
	if allow {
		raw := object(object(response["updatedInput"])["answers"])
		for _, q := range array(p["questions"]) {
			v := object(q)
			label := str(v["question"])
			answer := str(raw[str(v["header"])])
			if answer == "" {
				answer = str(raw[label])
			}
			if strings.TrimSpace(answer) == "" || label == "" {
				return nil
			}
			answers[label] = answer
		}
	}
	switch r.client.protocol {
	case "opencode":
		id := str(p["request"])
		if p["once"] == "question" {
			if !allow {
				return result{"path": "/question/" + id + "/reject", "body": result{}}
			}
			var values [][]string
			for _, v := range array(p["questions"]) {
				values = append(values, []string{str(answers[str(object(v)["question"])])})
			}
			return result{"path": "/question/" + id + "/reply", "body": result{"answers": values}}
		}
		choice := "reject"
		if allow {
			choice = "once"
		}
		return result{"path": "/permission/" + id + "/reply", "body": result{"reply": choice}}
	case "claude":
		choice := result{"behavior": "deny", "message": "Denied by user"}
		if allow {
			input := object(p["input"])
			if len(answers) > 0 {
				input = combineProvider(input, result{"answers": answers})
			}
			choice = result{"behavior": "allow", "updatedInput": input}
		}
		return result{"type": "control_response", "response": result{"subtype": "success", "request_id": p["request"], "response": choice}}
	case "pi", "omp":
		frame := result{"type": "extension_ui_response", "id": p["request"]}
		switch p["once"] {
		case "confirm":
			frame["confirmed"] = allow
		case "select":
			if !allow {
				frame["cancelled"] = true
				return frame
			}
			q := object(array(p["questions"])[0])
			answer := answers[str(q["question"])]
			if !slices.Contains(array(object(p["input"])["options"]), answer) {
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
