package daemon

import (
	"cmp"
	"math"
	"strconv"
	"strings"
)

// The question UI returns display labels. Keep the typed fields on the
// pending request so only host-provided keys and values reach OpenCode.
func (r *agentRun) openCodeForm(form result) bool {
	id := str(form["id"])
	for _, m := range r.pending {
		if m.Params["once"] == "form" && m.Params["request"] == id {
			return false
		}
	}
	fields := array(form["fields"])
	questions, ok := openCodeQuestions(fields)
	if !openCodeID.MatchString(id) || !ok {
		r.fail("Unsupported OpenCode form. Complete it in OpenCode.")
		return true
	}
	params := result{"request": id, "approvalId": newAgentID(), "name": cmp.Or(str(form["title"]), "Question"), "input": result{}, "fields": fields, "questions": questions, "once": "form"}
	return !r.ask(codexMessage{Method: "provider/permission", Params: params})
}

func openCodeQuestions(fields []any) ([]any, bool) {
	var questions []any
	keys, headers := map[string]bool{}, map[string]bool{}
	for _, v := range fields {
		f := object(v)
		key, kind := str(f["key"]), str(f["type"])
		if key == "" || keys[key] || f["hidden"] == true || len(array(f["when"])) != 0 {
			return nil, false
		}
		keys[key] = true
		header := cmp.Or(strings.TrimSpace(str(f["title"])), key)
		if headers[header] {
			header = key
		}
		if headers[header] {
			return nil, false
		}
		headers[header] = true
		options := []result{}
		switch kind {
		case "boolean":
			options = []result{{"label": "Yes", "description": ""}, {"label": "No", "description": ""}}
		case "multiselect", "string":
			for _, raw := range array(f["options"]) {
				opt := object(raw)
				options = append(options, result{"label": opt["label"], "description": str(opt["description"])})
			}
		case "number", "integer":
		default:
			return nil, false
		}
		questions = append(questions, result{"header": header, "question": cmp.Or(str(f["description"]), header), "options": options, "multiSelect": kind == "multiselect", "allowOther": len(options) == 0 || f["custom"] == true})
	}
	return questions, len(questions) > 0
}

func openCodeFormAnswer(fields, questions []any, raw result) result {
	out := result{}
	for i, v := range fields {
		f := object(v)
		key := str(f["key"])
		value := strings.TrimSpace(str(raw[str(object(questions[i])["header"])]))
		if value == "" {
			if f["required"] == true {
				return nil
			}
			continue
		}
		switch f["type"] {
		case "boolean":
			if value != "Yes" && value != "No" {
				return nil
			}
			out[key] = value == "Yes"
		case "number", "integer":
			n, err := strconv.ParseFloat(value, 64)
			if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || f["type"] == "integer" && math.Trunc(n) != n {
				return nil
			}
			out[key] = n
		case "string", "multiselect":
			options := array(f["options"])
			parts := []string{value}
			if f["type"] == "multiselect" {
				parts = strings.Split(value, ",")
			}
			for j, part := range parts {
				label := strings.TrimSpace(part)
				parts[j] = label
				matched := false
				for _, opt := range options {
					if object(opt)["label"] == label {
						parts[j] = str(object(opt)["value"])
						matched = true
						break
					}
				}
				if !matched && len(options) > 0 && f["custom"] != true {
					return nil
				}
			}
			if f["type"] == "multiselect" {
				out[key] = parts
			} else {
				out[key] = parts[0]
			}
		default:
			return nil
		}
	}
	return out
}
