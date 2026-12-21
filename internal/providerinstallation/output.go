package providerinstallation

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// CLI output can split both terminal sequences and UTF-8 characters across writes.
// Keep only parser state, never the unbounded contents of a terminal control string.
type outputSanitizer struct {
	state   byte
	pending string
}

func (s *outputSanitizer) append(data []byte) string {
	input := s.pending + string(data)
	s.pending = ""
	var text strings.Builder
	for len(input) > 0 {
		if !utf8.FullRuneInString(input) {
			s.pending = input
			break
		}
		r, size := utf8.DecodeRuneInString(input)
		input = input[size:]
		switch s.state {
		case 1: // ESC
			switch r {
			case '[':
				s.state = 2
			case ']', 'P', 'X', '^', '_':
				s.state = 3
			default:
				s.state = 0
			}
		case 2: // CSI, through the final command byte
			if r >= 0x40 && r <= 0x7e {
				s.state = 0
			}
		case 3: // OSC/DCS/etc., through BEL or ST
			if r == '\a' || r == 0x9c {
				s.state = 0
			}
			if r == 0x1b {
				s.state = 4
			}
		case 4:
			if r == '\\' {
				s.state = 0
			} else {
				s.state = 3
			}
		default:
			switch r {
			case 0x1b:
				s.state = 1
			case 0x9b:
				s.state = 2
			case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
				s.state = 3
			default:
				if r != utf8.RuneError && (!unicode.IsControl(r) || r == '\n' || r == '\r' || r == '\t') {
					text.WriteRune(r)
				}
			}
		}
	}
	return text.String()
}

func outputTail(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	text = text[len(text)-limit:]
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		text = text[1:]
	}
	return text, true
}
