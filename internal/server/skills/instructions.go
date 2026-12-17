package skills

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var comment = regexp.MustCompile(`(?s)<!--.*?(?:-->|$)`)

// InstructionBody excludes metadata and comments, which cannot serve as a guide.
func InstructionBody(markdown string) string {
	if !utf8.ValidString(markdown) || strings.ContainsRune(markdown, 0) {
		return ""
	}
	body := strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(markdown, "\r\n", "\n"), "\ufeff"))
	if strings.HasPrefix(body, "---\n") {
		_, body, _ = strings.Cut(body, "\n---\n")
	}
	return strings.TrimSpace(comment.ReplaceAllString(body, ""))
}
