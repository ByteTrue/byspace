// Package providercommand parses persisted and incoming provider launch commands.
package providercommand

import (
	"fmt"
	"strings"
)

// Parse distinguishes an absent/removed command from an explicitly invalid one.
// Arguments are never trimmed: whitespace in a valid wrapper argument is significant.
// Errors identify the field, never its potentially private contents.
func Parse(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	var argv []string
	switch command := raw.(type) {
	case string:
		argv = []string{command}
	case []string:
		argv = append([]string(nil), command...)
	case []any:
		argv = make([]string, len(command))
		for i, entry := range command {
			text, ok := entry.(string)
			if !ok {
				return nil, fmt.Errorf("command[%d]: must be a non-empty string without NUL", i)
			}
			argv[i] = text
		}
	default:
		return nil, fmt.Errorf("command: must be a non-empty string array or legacy executable string")
	}
	if len(argv) == 0 {
		return nil, fmt.Errorf("command: must contain an executable")
	}
	for i, arg := range argv {
		if strings.TrimSpace(arg) == "" || strings.ContainsRune(arg, 0) {
			return nil, fmt.Errorf("command[%d]: must be a non-empty string without NUL", i)
		}
	}
	return argv, nil
}
