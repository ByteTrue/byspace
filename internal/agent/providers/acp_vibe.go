package providers

import (
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

var vibeCommands = map[string]bool{
	"help": true, "compact": true, "reload": true, "log": true, "mcp": true,
	"teleport": true, "proxy-setup": true, "retry": true, "leanstall": true,
	"unleanstall": true, "data-retention": true, "usage": true,
}

func acpCommandKind(provider, name string) string {
	if provider == "mistral-vibe" && !vibeCommands[name] {
		return "skill"
	}
	return "command"
}

func decorateVibeModes(modes []ModeDefinition) {
	for i := range modes {
		switch modes[i].ID {
		case "ask":
			modes[i].ColorTier, modes[i].PermissionTier, modes[i].Icon = "safe", "safe", "Shield"
		case "accept-edits":
			modes[i].ColorTier, modes[i].PermissionTier, modes[i].Icon = "moderate", "moderate", "ShieldPlus"
		case "smart-approve":
			modes[i].ColorTier, modes[i].PermissionTier, modes[i].Icon = "moderate", "moderate", "ShieldCheck"
		case "auto-approve":
			modes[i].ColorTier, modes[i].PermissionTier, modes[i].Icon, modes[i].IsUnattended = "dangerous", "dangerous", "ShieldOff", true
		}
	}
}

func vibeText(raw any) (string, bool) {
	blocks, _ := raw.([]any)
	var text strings.Builder
	found := false
	for _, raw := range blocks {
		block, _ := raw.(map[string]any)
		inner, _ := block["content"].(map[string]any)
		chunk, ok := inner["text"].(string)
		if block["type"] == "content" && inner["type"] == "text" && ok {
			text.WriteString(chunk)
			found = true
		}
	}
	return text.String(), found
}

func (s *ACPSession) vibeThinkingLocked() []sdk.ThinkingOption {
	metadata := acpModelConfigMetadata(s.configOptions)[s.model]
	if !acpOption(s.configOptions, "model").hasChoices {
		metadata = modelMetadataForACP(s.nativeModels, s.model)
	}
	options, _ := acpThinkingFromMetadata(metadata, true, acpOption(s.configOptions, "thought_level").choices, s.thinking)
	return options
}

func (s *ACPSession) vibeSupportsThinkingLocked(level string) bool {
	return slices.ContainsFunc(s.vibeThinkingLocked(), func(option sdk.ThinkingOption) bool { return option.ID == level })
}

// Vibe sends appended shell chunks, not ACP's replacement content. Its final rawOutput
// is authoritative and may differ from the streamed output (including truncation).
func decorateVibeTool(item *sdk.TimelineItem, previous, update map[string]any) {
	if item.Metadata["kind"] != "execute" {
		return
	}
	transcript, found := vibeText(previous["content"])
	if chunk, ok := vibeText(update["content"]); ok {
		transcript += chunk
		found = true
	}
	output, _ := item.Metadata["rawOutput"].(map[string]any)
	stdout, stdoutOK := output["stdout"].(string)
	stderr, stderrOK := output["stderr"].(string)
	if stdoutOK && stderrOK {
		full, _ := output["output"].(string)
		if full == "" {
			full = stdout
			if stdout != "" && stderr != "" && !strings.HasSuffix(stdout, "\n") {
				full += "\n"
			}
			full += stderr
		}
		if full != "" {
			transcript, found = full, true
		}
	}
	if found {
		item.Metadata["content"] = []any{map[string]any{"type": "content", "content": map[string]any{"type": "text", "text": transcript}}}
	}
}
