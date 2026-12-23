package providers

import (
	"context"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

const hermesFullAccessMode = "full-access"

func decorateHermesTool(item *sdk.TimelineItem, previous map[string]any) {
	if item.Metadata["kind"] != "execute" {
		return
	}
	input, _ := item.Metadata["rawInput"].(map[string]any)
	if _, ok := input["command"].(string); ok {
		return
	}
	command, found := "", false
	content, _ := item.Metadata["content"].([]any)
	if len(content) == 1 {
		block, _ := content[0].(map[string]any)
		inner, _ := block["content"].(map[string]any)
		text, _ := inner["text"].(string)
		if block["type"] == "content" && inner["type"] == "text" && strings.HasPrefix(text, "$ ") {
			command, found = strings.TrimPrefix(text, "$ "), true
		}
	}
	if !found {
		oldInput, _ := previous["rawInput"].(map[string]any)
		command, found = oldInput["command"].(string)
	}
	if !found {
		return
	}
	mapped := make(map[string]any, len(input)+1)
	for key, value := range input {
		mapped[key] = value
	}
	mapped["command"] = command
	item.Metadata["rawInput"] = mapped
}

func (s *ACPSession) hermesModesLocked() []ModeDefinition {
	modes := s.nativeModes
	if option := acpOption(s.configOptions, "mode"); option.hasChoices {
		modes = option.choices
	}
	modes = append([]ModeDefinition(nil), modes...)
	if slices.ContainsFunc(modes, func(mode ModeDefinition) bool { return mode.ID == "ask" }) {
		modes = append(modes, ModeDefinition{ID: hermesFullAccessMode, Label: "Full access", Description: "Approve tool requests without asking.", Icon: "ShieldOff", ColorTier: "dangerous", IsUnattended: true})
	}
	return modes
}

func (s *ACPSession) normalizeHermesModeLocked() {
	if option := acpOption(s.configOptions, "mode"); option.hasChoices {
		s.modeID = option.current
	}
	if s.hermesFullAccess && s.modeID == "ask" {
		s.modeID = hermesFullAccessMode
	} else if s.modeID != hermesFullAccessMode {
		s.hermesFullAccess = false
	}
}

func (s *ACPSession) setHermesMode(ctx context.Context, mode string) error {
	s.mu.Lock()
	option := acpOption(s.configOptions, "mode")
	modes := s.hermesModesLocked()
	s.mu.Unlock()
	// Old agents saved the session-mode spelling. Only translate when the current catalog
	// no longer offers it, and never invent a policy the native agent did not advertise.
	if !slices.ContainsFunc(modes, func(m ModeDefinition) bool { return m.ID == mode }) {
		legacy := map[string]string{"default": "ask", "accept_edits": "workspace_session", "dont_ask": "session"}[mode]
		if option.contains(legacy) {
			mode = legacy
		}
	}
	native := mode
	if mode == hermesFullAccessMode {
		native = "ask"
	}
	var err error
	if option.hasChoices {
		err = s.setConfigOptionValue(ctx, "mode", native)
	} else {
		err = s.setSelection(ctx, "mode", native)
	}
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.hermesFullAccess = mode == hermesFullAccessMode
	s.modeID = mode
	s.mu.Unlock()
	return nil
}
