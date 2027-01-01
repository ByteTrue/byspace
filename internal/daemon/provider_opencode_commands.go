package daemon

import (
	"strings"
	"unicode"
)

func (o *openCodeConnection) listCommands() []result {
	commands := []result{
		command("compact", "Compact the current session", "", "command"),
		command("summarize", "Compact the current session", "", "command"),
	}
	var rows []any
	if o.v2 {
		var reply struct{ Data []any }
		if o.call("/api/command", nil, &reply) == nil {
			rows = reply.Data
		}
	} else if o.call("/command", nil, &rows) != nil {
		rows = nil
	}
	indexes := map[string]int{"compact": 0, "summarize": 1}
	for _, raw := range rows {
		item := object(raw)
		name := str(item["name"])
		if name == "" {
			continue
		}
		var hints []string
		for _, hint := range array(item["hints"]) {
			if h := str(hint); h != "" {
				hints = append(hints, h)
			}
		}
		kind := "command"
		if item["source"] == "skill" {
			kind = "skill"
		}
		entry := command(name, str(item["description"]), strings.Join(hints, " "), kind)
		if i, ok := indexes[name]; ok {
			commands[i] = entry
		} else {
			indexes[name] = len(commands)
			commands = append(commands, entry)
		}
	}
	if o.v2 {
		var skills struct{ Data []result }
		if o.call("/api/skill", nil, &skills) == nil {
			for _, skill := range skills.Data {
				id := str(skill["id"])
				if _, exists := indexes[id]; id == "" || exists {
					continue
				}
				indexes[id] = len(commands)
				commands = append(commands, command(id, str(skill["description"]), "", "skill"))
			}
		}
	}
	o.commands = commands
	return commands
}

func (o *openCodeConnection) commandInput(text string) (string, string, bool) {
	name, ok := strings.CutPrefix(strings.TrimSpace(text), "/")
	if !ok {
		return "", "", false
	}
	var args string
	if i := strings.IndexFunc(name, unicode.IsSpace); i >= 0 {
		name, args = name[:i], strings.TrimSpace(name[i:])
	}
	for _, entry := range o.commands {
		if entry["name"] == name && (!o.v2 || entry["kind"] != "skill") {
			return name, args, true
		}
	}
	return "", "", false
}

// Completion is delivered by the same event stream as an ordinary turn.
func (o *openCodeConnection) runCommand(name, args string) (result, error) {
	path := "/session/" + o.id
	compact := name == "compact" || name == "summarize"
	var body result
	model := object(o.promptOptions["model"])
	if compact {
		path += "/summarize"
		body = result{}
		if model != nil {
			body = model
		}
	} else {
		path += "/command"
		body = result{"command": name, "arguments": args}
		if model != nil {
			body["model"] = str(model["providerID"]) + "/" + str(model["modelID"])
		}
		for _, key := range []string{"agent", "variant"} {
			if v := o.promptOptions[key]; v != nil {
				body[key] = v
			}
		}
	}
	if err := o.call(path, body, nil); err != nil {
		return nil, err
	}
	return result{"turn": result{"id": newAgentID()}}, nil
}
