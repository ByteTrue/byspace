package daemon

import (
	"cmp"
	"strings"
)

func nativeOutputText(output any) string {
	data := object(output)
	if text := cmp.Or(str(output), str(data["output"]), str(data["stdout"]), str(data["text"]), str(data["content"])); text != "" {
		return text
	}
	parts := array(data["content"])
	if parts == nil {
		parts = array(output)
	}
	var text []string
	for _, part := range parts {
		if item := object(part); item["type"] == "text" {
			text = append(text, str(item["text"]))
		}
	}
	return strings.Join(text, "\n")
}

// Normalize native CLI spellings only when the required fields are present.
// Partial input and unfamiliar tools retain their original payloads.
func nativeToolDetail(name string, input, output any) result {
	args := object(input)
	path := cmp.Or(str(args["path"]), str(args["file_path"]), str(args["filePath"]))
	kind := strings.ToLower(name)
	switch kind {
	case "bash", "shell":
		if cmd := str(args["command"]); cmd != "" {
			d := result{"type": "shell", "command": cmd}
			if cwd := cmp.Or(str(args["cwd"]), str(args["workdir"])); cwd != "" {
				d["cwd"] = cwd
			}
			if text := nativeOutputText(output); text != "" {
				d["output"] = text
			}
			for _, key := range []string{"exitCode", "code"} {
				if code, ok := object(output)[key].(float64); ok {
					d["exitCode"] = code
					break
				}
			}
			return d
		}
	case "grep", "find", "glob", "ls":
		query := str(args["pattern"])
		if kind == "ls" {
			query = cmp.Or(path, "ls")
		}
		if query != "" {
			d := result{"type": "search", "query": query}
			if kind == "find" {
				kind = "search"
			}
			if kind != "ls" {
				d["toolName"] = kind
			}
			if text := nativeOutputText(output); text != "" {
				d["content"] = text
			}
			return d
		}
	case "read", "write", "edit":
		if path == "" {
			break
		}
		d := result{"type": kind, "filePath": path}
		switch kind {
		case "read":
			if text := nativeOutputText(output); text != "" {
				d["content"] = text
			}
			for _, key := range []string{"offset", "limit"} {
				if n, ok := args[key].(float64); ok {
					d[key] = n
				}
			}
		case "write":
			if content, ok := args["content"].(string); ok {
				d["content"] = content
			}
		case "edit":
			if edits := array(args["edits"]); len(edits) > 0 {
				args = object(edits[0])
			}
			for _, key := range []string{"old", "new"} {
				for _, suffix := range []string{"Text", "String", "_string"} {
					if text, ok := args[key+suffix].(string); ok {
						d[key+"String"] = text
						break
					}
				}
			}
			if diff := str(object(object(output)["details"])["diff"]); diff != "" {
				d["unifiedDiff"] = diff
			}
		}
		return d
	}
	return result{"type": "unknown", "input": input, "output": output}
}
