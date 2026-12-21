package providers

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func antigravityMCPName(name string, servers []string) (string, string) {
	matches := map[string]string{}
	for _, server := range servers {
		for _, prefix := range []string{"mcp__" + server + "__", "mcp_" + server + "_"} {
			if strings.HasPrefix(name, prefix) && len(name) > len(prefix) {
				matches[server] = strings.TrimPrefix(name, prefix)
				break
			}
		}
	}
	if len(matches) == 1 {
		for server, tool := range matches {
			return server, tool
		}
	}
	return "", ""
}

func antigravityCollaborationDetail(name string, input map[string]any, output any) map[string]any {
	value := func(key string) string { return strings.TrimSpace(acpDetailString(input, key)) }
	outputText := ""
	if text, ok := output.(string); ok {
		outputText = strings.TrimSpace(text)
	} else if output != nil {
		if encoded, err := json.Marshal(output); err == nil {
			outputText = string(encoded)
		}
	}
	var label string
	var sections []string
	switch name {
	case "invoke_subagent":
		label = value("Role")
		if label == "" {
			label = value("TypeName")
		}
		if model := value("Model"); model != "" {
			label = strings.TrimSpace(label + " (" + model + ")")
		}
		var header []string
		for _, field := range []struct{ key, label string }{{"Role", "Role"}, {"TypeName", "Type"}, {"Model", "Model"}, {"Workspace", "Workspace"}} {
			if text := value(field.key); text != "" {
				header = append(header, field.label+": "+text)
			}
		}
		sections = []string{strings.Join(header, "\n"), value("Prompt"), outputText}
	case "send_message":
		label = "Send message"
		if recipient := value("Recipient"); recipient != "" {
			label = "To " + recipient
		}
		sections = []string{value("Message")}
	case "manage_subagents":
		ids, _ := input["ConversationIds"].([]any)
		var names, header []string
		for _, id := range ids {
			if id, ok := id.(string); ok && strings.TrimSpace(id) != "" {
				names = append(names, strings.TrimSpace(id))
			}
		}
		if action := value("Action"); action != "" {
			label = action
			header = append(header, "Action: "+action)
			if len(names) > 0 {
				label += fmt.Sprintf(" (%d)", len(names))
			}
		}
		if len(names) > 0 {
			header = append(header, "Conversation IDs: "+strings.Join(names, ", "))
		}
		sections = []string{strings.Join(header, "\n"), outputText}
	case "define_subagent":
		label = value("Name")
		sections = []string{value("Description"), value("SystemPrompt")}
	}
	var text []string
	for _, section := range sections {
		if section != "" {
			text = append(text, section)
		}
	}
	if label == "" && len(text) == 0 {
		return nil
	}
	detail := map[string]any{"type": "plain_text", "icon": "bot"}
	if label != "" {
		detail["label"] = label
	}
	if len(text) > 0 {
		detail["text"] = strings.Join(text, "\n\n")
	}
	return detail
}

// Preserve the wire input in metadata; translate only the presentation. Sparse
// updates are already merged by ACP before this provider-specific projection.
func (s *ACPSession) decorateAntigravityTool(item *sdk.TimelineItem) {
	name, _ := item.Metadata["name"].(string)
	if name != "" {
		item.Name = name
	}
	input, _ := item.Metadata["rawInput"].(map[string]any)
	output, _ := item.Metadata["rawOutput"].(map[string]any)
	switch name {
	case "run_command":
		command, ok := input["CommandLine"].(string)
		if !ok {
			return
		}
		detail := map[string]any{"type": "shell", "command": command}
		if value, ok := output["output"].(string); ok {
			detail["output"] = value
		}
		acpDetailNumber(detail, "exitCode", output, "exit_code")
		item.Detail = detail
	case "write_file":
		path, ok := input["Path"].(string)
		if !ok {
			return
		}
		detail := map[string]any{"type": "write", "filePath": path}
		if value, ok := input["Content"].(string); ok {
			detail["content"] = value
		}
		item.Detail = detail
	case "search_web":
		query, ok := input["query"].(string)
		if !ok {
			return
		}
		item.Detail = map[string]any{"type": "search", "toolName": "web_search", "query": query}
	case "call_mcp_tool":
		server := acpDetailString(input, "ServerName")
		tool := acpDetailString(input, "ToolName")
		if server == "" || tool == "" {
			return
		}
		item.Name = server + "." + tool
		item.Metadata["mcp"] = map[string]any{"server": server, "tool": tool}
		item.Detail = map[string]any{"type": "unknown", "input": input["Arguments"], "output": item.Metadata["rawOutput"]}
	case "invoke_subagent", "send_message", "manage_subagents", "define_subagent":
		if detail := antigravityCollaborationDetail(name, input, item.Metadata["rawOutput"]); detail != nil {
			item.Detail = detail
		}
	default:
		if strings.HasPrefix(name, "mcp_") {
			server, tool := antigravityMCPName(name, s.mcpServerNames)
			if server != "" {
				item.Name = server + "." + tool
				item.Metadata["mcp"] = map[string]any{"server": server, "tool": tool}
			}
			args := maps.Clone(input)
			delete(args, "toolSummary")
			item.Detail = map[string]any{"type": "unknown", "input": args, "output": item.Metadata["rawOutput"]}
		}
	}
	kind, _ := item.Metadata["kind"].(string)
	if kind == "read" || name == "edit_file" {
		// Feed native field names into the shared ACP detail builder so locations,
		// diffs, resource content and terminal snapshots retain their precedence.
		projected := *item
		projected.Metadata = maps.Clone(item.Metadata)
		normalized := maps.Clone(input)
		if normalized == nil {
			normalized = map[string]any{}
		}
		for native, shared := range map[string]string{"Path": "path", "StartLine": "offset", "Target": "oldText", "Replacement": "newText"} {
			if value, ok := input[native]; ok {
				normalized[shared] = value
			}
		}
		if edits, ok := input["Edits"].([]any); ok && len(edits) > 0 {
			edit, _ := edits[0].(map[string]any)
			if normalized["oldText"] == nil {
				normalized["oldText"] = edit["Target"]
			}
			if normalized["newText"] == nil {
				normalized["newText"] = edit["Replacement"]
			}
		}
		start, hasStart := numericParam(input, "StartLine")
		end, hasEnd := numericParam(input, "EndLine")
		if hasStart && hasEnd && start > 0 && end >= start {
			normalized["limit"] = end - start + 1
		}
		projected.Metadata["rawInput"] = normalized
		item.Detail = s.buildACPToolDetail(projected)
	}
}
