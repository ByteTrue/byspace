package providers

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func acpMCPServerNames(servers map[string]sdk.MCPServerConfig) []string {
	names := make([]string, 0, len(servers))
	for name := range servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (s *ACPSession) transformCopilotToolUpdate(update map[string]any) map[string]any {
	if update["kind"] != "other" || update["mcp"] != nil {
		return update
	}
	title, _ := update["title"].(string)
	if title == "" {
		return update
	}
	type match struct{ server, tool string }
	var matches []match
	for _, server := range s.mcpServerNames {
		tool := strings.TrimPrefix(title, server+"-")
		if tool != title && tool != "" {
			matches = append(matches, match{server: server, tool: tool})
		}
	}
	if len(matches) != 1 {
		return update
	}
	transformed := make(map[string]any, len(update)+1)
	for key, value := range update {
		transformed[key] = value
	}
	transformed["title"] = matches[0].tool
	transformed["mcp"] = map[string]any{"server": matches[0].server, "tool": matches[0].tool}
	return transformed
}

func copilotInitialModel(requested, current string) string {
	requested = strings.TrimSpace(requested)
	if requested == "" || requested == "default" {
		return strings.TrimSpace(current)
	}
	return requested
}

func (s *ACPSession) normalizeCopilotCatalogLocked() {
	allowAll := false
	for _, raw := range s.configOptions {
		option, _ := raw.(map[string]any)
		id, _ := option["id"].(string)
		current, _ := option["currentValue"].(string)
		if id == copilotAllowAllConfigID && current == "on" {
			allowAll = true
			break
		}
	}

	modes := make([]ModeDefinition, 0, len(s.nativeModes)+1)
	seen := make(map[string]bool, len(s.nativeModes)+1)
	for _, mode := range s.nativeModes {
		if mode.ID == copilotAutopilotModeID || mode.ID == copilotAllowAllModeID {
			continue
		}
		if mode.ID == "" || seen[mode.ID] {
			continue
		}
		seen[mode.ID] = true
		modes = append(modes, mode)
	}
	modes = append(modes, ModeDefinition{
		ID: copilotAllowAllModeID, Label: "Allow All",
		Description: "Automatically approves all Copilot tool, path, and URL requests.",
	})
	s.nativeModes = modes
	if allowAll {
		s.modeID = copilotAllowAllModeID
	} else {
		modeOption := acpOption(s.configOptions, "mode")
		if modeOption.current != "" {
			s.modeID = copilotModeID(modeOption.current)
		} else if s.modeID == copilotAutopilotModeID || s.modeID == copilotAllowAllModeID {
			s.modeID = copilotAgentModeID
		}
	}

	for _, raw := range s.configOptions {
		option, _ := raw.(map[string]any)
		if option == nil {
			continue
		}
		kind, _ := option["type"].(string)
		category, _ := option["category"].(string)
		if kind == "select" && category == "_agent" {
			choices, _ := option["options"].([]any)
			if !slices.ContainsFunc(acpChoices(choices), func(choice ModeDefinition) bool { return choice.ID == "" }) {
				option["options"] = append(append([]any(nil), choices...), map[string]any{"value": "", "name": "Default"})
			}
		}
		if kind != "select" || category != "mode" {
			continue
		}
		choices, _ := option["options"].([]any)
		flattened := make([]any, 0, len(choices)+1)
		for _, choice := range acpChoices(choices) {
			if choice.ID == copilotAutopilotModeID || choice.ID == copilotAllowAllModeID || strings.TrimSpace(choice.ID) == "" {
				continue
			}
			flattened = append(flattened, map[string]any{
				"value": choice.ID, "name": choice.Label, "description": choice.Description,
			})
		}
		flattened = append(flattened, map[string]any{
			"value": copilotAllowAllModeID, "name": "Allow All",
			"description": "Automatically approves all Copilot tool, path, and URL requests.",
		})
		option["options"] = flattened
		current, _ := option["currentValue"].(string)
		if allowAll {
			option["currentValue"] = copilotAllowAllModeID
		} else if current == copilotAutopilotModeID {
			option["currentValue"] = copilotAgentModeID
		}
	}
}

func (s *ACPSession) setCopilotMode(ctx context.Context, modeID string) error {
	if modeID == copilotAllowAllModeID {
		if err := s.setSelection(ctx, "mode", copilotAgentModeID); err != nil {
			return err
		}
		if err := s.setACPConfigID(ctx, copilotAllowAllConfigID, "on"); err != nil {
			return err
		}
		s.mu.Lock()
		s.modeID = copilotAllowAllModeID
		s.mu.Unlock()
		return nil
	}
	modeID = copilotModeID(modeID)
	s.mu.Lock()
	leavingAllowAll := s.modeID == copilotAllowAllModeID
	s.mu.Unlock()
	if leavingAllowAll {
		if err := s.setACPConfigID(ctx, copilotAllowAllConfigID, "off"); err != nil {
			return err
		}
	}
	return s.setSelection(ctx, "mode", modeID)
}

func copilotModeID(modeID string) string {
	if modeID == copilotAutopilotModeID {
		return copilotAgentModeID
	}
	return modeID
}
