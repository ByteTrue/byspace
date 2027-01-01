package daemon

import (
	"strings"
	"unicode"
)

func slashCommandParts(text string) (string, string) {
	text = strings.TrimSpace(text)
	name, args := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		name, args = text[:i], strings.TrimSpace(text[i:])
	}
	return strings.ToLower(name), args
}

func piCommandFrame(provider, text string) result {
	name, args := slashCommandParts(text)
	switch {
	case name == "/compact", provider == "omp" && name == "/handoff":
		frame := result{"type": name[1:]}
		if args != "" {
			frame["customInstructions"] = args
		}
		return frame
	case provider == "omp" && args != "" && (name == "/steer" || name == "/follow-up"):
		behavior := "steer"
		if name == "/follow-up" {
			behavior = "followUp"
		}
		return result{"type": "prompt", "message": args, "streamingBehavior": behavior}
	case name != "/autocompact":
		return nil
	}
	switch strings.ToLower(args) {
	case "on", "true", "enable", "enabled":
		return result{"type": "set_auto_compaction", "enabled": true}
	case "off", "false", "disable", "disabled":
		return result{"type": "set_auto_compaction", "enabled": false}
	case "", "toggle":
		return result{"type": "get_state"}
	default:
		return result{}
	}
}

const autoCompactUsage = "[Error] Usage: /autocompact [on|off|toggle]"
const autoCompactUnknown = "[Error] Auto-compaction state is unavailable. Use /autocompact on or /autocompact off."

func (c *codexProcess) piAutoCompact(text string) (string, error) {
	name, _ := slashCommandParts(text)
	if name != "/autocompact" {
		return "", nil
	}
	frame := piCommandFrame(c.protocol, text)
	if len(frame) == 0 {
		return autoCompactUsage, nil
	}
	if frame["type"] == "get_state" {
		state, err := c.exchange(frame)
		if err != nil {
			return "", err
		}
		current, ok := state["autoCompactionEnabled"].(bool)
		if !ok {
			return autoCompactUnknown, nil
		}
		frame = result{"type": "set_auto_compaction", "enabled": !current}
	}
	if _, err := c.exchange(frame); err != nil {
		return "", err
	}
	return autoCompactStatus(frame), nil
}

func autoCompactStatus(frame result) string {
	if frame["enabled"] == true {
		return "Auto-compaction enabled."
	}
	return "Auto-compaction disabled."
}
