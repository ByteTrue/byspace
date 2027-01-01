package daemon

import (
	"strings"
	"unicode"
)

func piSlash(text string) (string, string) {
	text = strings.TrimSpace(text)
	name, args := text, ""
	if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
		name, args = text[:i], strings.TrimSpace(text[i:])
	}
	return strings.ToLower(name), args
}

func (c *codexProcess) piAutoCompact(text string) (string, error) {
	name, mode := piSlash(text)
	if name != "/autocompact" {
		return "", nil
	}
	var enabled bool
	switch strings.ToLower(mode) {
	case "on", "true", "enable", "enabled":
		enabled = true
	case "off", "false", "disable", "disabled":
		enabled = false
	case "", "toggle":
		state, err := c.exchange(result{"type": "get_state"})
		if err != nil {
			return "", err
		}
		current, ok := state["autoCompactionEnabled"].(bool)
		if !ok {
			return "[Error] Auto-compaction state is unavailable. Use /autocompact on or /autocompact off.", nil
		}
		enabled = !current
	default:
		return "[Error] Usage: /autocompact [on|off|toggle]", nil
	}
	if _, err := c.exchange(result{"type": "set_auto_compaction", "enabled": enabled}); err != nil {
		return "", err
	}
	if enabled {
		return "Auto-compaction enabled.", nil
	}
	return "Auto-compaction disabled.", nil
}
