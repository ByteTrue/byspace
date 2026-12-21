package providers

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ACP kinds are stable tool identities; titles are display text, not tool names.
func (s *ACPSession) buildACPToolDetail(item sdk.TimelineItem) map[string]any {
	metadata := item.Metadata
	kind, _ := metadata["kind"].(string)
	input, _ := metadata["rawInput"].(map[string]any)
	output, _ := metadata["rawOutput"].(map[string]any)
	path := acpDetailString(input, "path", "filePath", "file")
	if locations, ok := metadata["locations"].([]any); ok && len(locations) > 0 {
		location, _ := locations[0].(map[string]any)
		if value := acpDetailString(location, "path"); value != "" {
			path = value
		}
	}
	text := acpToolText(metadata["content"])
	terminal := s.acpToolTerminal(metadata)
	switch kind {
	case "read":
		if path == "" {
			path = item.Name
		}
		detail := map[string]any{"type": "read", "filePath": path}
		if text == "" {
			text = acpDetailString(output, "content", "text")
		}
		if text != "" {
			detail["content"] = text
		}
		acpDetailNumber(detail, "offset", input, "offset", "line")
		acpDetailNumber(detail, "limit", input, "limit")
		return detail
	case "search":
		query := acpDetailString(input, "query", "pattern")
		action, _ := output["action"].(map[string]any)
		if query == "" {
			query = acpDetailString(action, "query", "url")
		}
		if query == "" {
			query = item.Name
		}
		detail := map[string]any{"type": "search", "query": query, "toolName": "search"}
		if text == "" {
			text = acpDetailString(output, "content", "text")
		}
		if text != "" {
			detail["content"] = text
		}
		if locations, ok := metadata["locations"].([]any); ok {
			paths := make([]string, 0, len(locations))
			for _, raw := range locations {
				location, _ := raw.(map[string]any)
				if path := acpDetailString(location, "path"); path != "" {
					paths = append(paths, path)
				}
			}
			detail["filePaths"] = paths
		}
		if results := acpSearchResults(output, action, metadata["content"]); len(results) > 0 {
			detail["webResults"] = results
			detail["toolName"] = "web_search"
		}
		return detail
	case "execute":
		command := acpDetailString(input, "command")
		if args, ok := input["args"].([]any); ok {
			for _, arg := range args {
				if value, ok := arg.(string); ok {
					command += " " + value
				}
			}
		}
		if command == "" {
			command = item.Name
		}
		detail := map[string]any{"type": "shell", "command": command}
		if cwd := acpDetailString(input, "cwd"); cwd != "" {
			detail["cwd"] = cwd
		}
		if text == "" {
			text = acpDetailString(output, "output", "text")
		}
		if text != "" {
			detail["output"] = text
		}
		acpDetailNumber(detail, "exitCode", output, "exitCode")
		for _, key := range []string{"command", "cwd", "output", "exitCode"} {
			if value, ok := terminal[key]; ok {
				detail[key] = value
			}
		}
		return detail
	case "edit", "delete":
		detail := map[string]any{"type": "edit"}
		for field, keys := range map[string][]string{"oldString": {"oldText", "oldString"}, "newString": {"newText", "newString"}} {
			for _, key := range keys {
				if value, ok := input[key].(string); ok {
					detail[field] = value
					break
				}
			}
		}
		content, _ := metadata["content"].([]any)
		for _, raw := range content {
			block, _ := raw.(map[string]any)
			if block["type"] == "diff" {
				if path == "" {
					path = acpDetailString(block, "path")
				}
				if value, ok := block["oldText"].(string); ok {
					detail["oldString"] = value
				}
				if value, ok := block["newText"].(string); ok {
					detail["newString"] = value
				}
				break
			}
		}
		if path == "" {
			path = item.Name
		}
		detail["filePath"] = path
		if kind == "delete" {
			detail["newString"] = ""
		}
		if text != "" {
			detail["unifiedDiff"] = text
		}
		return detail
	case "fetch":
		address := acpDetailString(input, "url")
		if address == "" {
			address = item.Name
		}
		detail := map[string]any{"type": "fetch", "url": address}
		if prompt := acpDetailString(input, "prompt"); prompt != "" {
			detail["prompt"] = prompt
		}
		if text == "" {
			text = acpDetailString(output, "result", "text", "content")
		}
		if text != "" {
			detail["result"] = text
		}
		acpDetailNumber(detail, "code", output, "status", "code")
		return detail
	case "think", "switch_mode":
		icon := "brain"
		if kind == "switch_mode" {
			icon = "sparkles"
		}
		detail := map[string]any{"type": "plain_text", "label": item.Name, "icon": icon}
		if text == "" {
			value := metadata["rawOutput"]
			if kind == "switch_mode" {
				value = metadata["rawInput"]
			}
			if value != nil {
				if str, ok := value.(string); ok {
					text = str
				} else if encoded, err := json.Marshal(value); err == nil {
					text = string(encoded)
				}
			}
		}
		if text != "" {
			detail["text"] = text
		}
		return detail
	default:
		if terminal != nil {
			detail := map[string]any{"type": "shell", "command": item.Name}
			for _, key := range []string{"command", "cwd", "output", "exitCode"} {
				if value, ok := terminal[key]; ok {
					detail[key] = value
				}
			}
			return detail
		}
		if text != "" {
			return map[string]any{"type": "plain_text", "label": item.Name, "text": text, "icon": "wrench"}
		}
		return sdk.BuildToolCallDetail(item.Name, metadata["rawInput"], metadata["rawOutput"])
	}
}

func acpSearchResults(output, action map[string]any, rawContent any) []map[string]any {
	var results []map[string]any
	seen := map[string]bool{}
	add := func(raw, title string) {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || seen[raw] {
			return
		}
		seen[raw] = true
		if title == "" {
			title = raw
		}
		results = append(results, map[string]any{"title": title, "url": raw})
	}
	for _, raw := range []any{action["sources"], output["sources"], output["results"]} {
		list, _ := raw.([]any)
		for _, entry := range list {
			record, _ := entry.(map[string]any)
			add(acpDetailString(record, "url"), acpDetailString(record, "title"))
		}
	}
	content, _ := rawContent.([]any)
	for _, raw := range content {
		block, _ := raw.(map[string]any)
		inner, _ := block["content"].(map[string]any)
		if block["type"] == "content" && inner["type"] == "resource_link" {
			add(acpDetailString(inner, "uri"), acpDetailString(inner, "title", "name"))
		}
	}
	if action["type"] == "open_page" {
		add(acpDetailString(action, "url"), "")
	}
	return results
}

func (s *ACPSession) acpToolTerminal(metadata map[string]any) map[string]any {
	id, _ := metadata["terminalId"].(string)
	if value, ok := metadata["terminal"].(string); ok {
		id = value
	}
	content, _ := metadata["content"].([]any)
	for _, raw := range content {
		block, _ := raw.(map[string]any)
		if block["type"] == "terminal" {
			id, _ = block["terminalId"].(string)
			break
		}
	}
	if id == "" {
		return nil
	}
	terminal := s.acpTerminalByID(map[string]any{"terminalId": id})
	if terminal == nil {
		// terminal/release may precede the final status-only tool update.
		previous, _ := metadata["terminalSnapshot"].(map[string]any)
		if previous["terminalId"] == id {
			return previous
		}
		return nil
	}
	output, _ := terminal.snapshot()
	detail := map[string]any{"terminalId": id, "output": output}
	if terminal.cmd != nil {
		detail["command"] = strings.Join(terminal.cmd.Args, " ")
		if terminal.cmd.Dir != "" {
			detail["cwd"] = terminal.cmd.Dir
		}
	}
	select {
	case <-terminal.done:
		if terminal.exitCode != nil {
			detail["exitCode"] = *terminal.exitCode
		}
	default:
	}
	metadata["terminalSnapshot"] = detail
	return detail
}

func acpDetailString(record map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := record[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func acpDetailNumber(detail map[string]any, field string, record map[string]any, keys ...string) {
	for _, key := range keys {
		if value, ok := numericParam(record, key); ok {
			detail[field] = value
			return
		}
	}
}

func acpToolText(raw any) string {
	content, _ := raw.([]any)
	var parts []string
	for _, raw := range content {
		block, _ := raw.(map[string]any)
		if block["type"] == "content" {
			if text := acpContentText(block["content"]); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func acpContentText(raw any) string {
	block, _ := raw.(map[string]any)
	switch block["type"] {
	case "text", nil:
		return acpDetailString(block, "text")
	case "resource_link":
		uri := acpDetailString(block, "uri")
		title := acpDetailString(block, "title", "name")
		if title != "" && uri != "" && title != uri {
			return title + " (" + uri + ")"
		}
		if uri != "" {
			return uri
		}
		return title
	case "resource":
		resource, _ := block["resource"].(map[string]any)
		if text, ok := resource["text"].(string); ok {
			return text
		}
		mime := acpDetailString(resource, "mimeType")
		if mime == "" {
			mime = "binary"
		}
		return fmt.Sprintf("[resource:%s]", mime)
	case "image":
		return "[image]"
	case "audio":
		return "[audio]"
	default:
		return ""
	}
}

// Keep typed text/link/diff/terminal content, but never publish attachment payloads
// in metadata or raw permission requests. They have no renderable role on these surfaces.
func safeACPToolUpdate(update map[string]any) map[string]any {
	result := make(map[string]any, len(update))
	for key, value := range update {
		result[key] = value
	}
	if content, ok := update["content"].([]any); ok {
		safe := make([]any, 0, len(content))
		for _, raw := range content {
			block, _ := raw.(map[string]any)
			switch block["type"] {
			case "content":
				inner, _ := block["content"].(map[string]any)
				if inner["type"] == "resource_link" {
					link := map[string]any{"type": "resource_link"}
					for _, key := range []string{"uri", "name", "title", "mimeType", "description"} {
						if value, ok := inner[key].(string); ok {
							link[key] = value
						}
					}
					safe = append(safe, map[string]any{"type": "content", "content": link})
				} else {
					safe = append(safe, map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": acpContentText(inner)}})
				}
			case "diff":
				diff := map[string]any{"type": "diff"}
				for _, key := range []string{"path", "oldText", "newText"} {
					if value, ok := block[key].(string); ok {
						diff[key] = value
					}
				}
				safe = append(safe, diff)
			case "terminal":
				safe = append(safe, map[string]any{"type": "terminal", "terminalId": block["terminalId"]})
			}
		}
		result["content"] = safe
	}
	return result
}
