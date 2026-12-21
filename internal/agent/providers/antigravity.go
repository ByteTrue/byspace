package providers

import (
	"errors"
	"regexp"
)

func isAntigravity(provider string) bool {
	return provider == "agy" || provider == "antigravity"
}

// agy can finish end_turn with an executor failure in assistant text. Only
// terminal framed messages count; quotations and subsequently recovered replies do not.
var antigravityTrailingError = regexp.MustCompile(`\n⚠ ((?:agent executor error|failed to construct executor): [^\r\n]+)\n$`)
var antigravityStandaloneError = regexp.MustCompile(`^(?:⚠\x{FE0F}?\s*)?((?:agent executor error|failed to construct executor): [^\r\n]+)\n?$`)

func (s *ACPSession) antigravityTurnErrorLocked() error {
	for i := len(s.timeline) - 1; i >= 0; i-- {
		row := s.timeline[i]
		if row.TurnID != s.activeTurnID {
			continue
		}
		if row.Item.Type != "assistant_message" {
			continue
		}
		match := antigravityTrailingError.FindStringSubmatch(row.Item.Text)
		if match == nil {
			match = antigravityStandaloneError.FindStringSubmatch(row.Item.Text)
		}
		if match != nil {
			return errors.New(match[1])
		}
		return nil
	}
	return nil
}
