package daemon

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf16"
)

// Match the client's 120 UTF-16 unit budget without splitting a surrogate pair.
func promptPreview(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	units, cut := 0, 0
	for i, r := range text {
		if units < 120 {
			cut = i
		}
		units += utf16.RuneLen(r)
		if units > 120 {
			return text[:cut] + "…"
		}
	}
	return text
}

// A small, non-rendering Markdown subset for discovery. Never resolve resources.
// Keep code literal and strip inline link destinations before matching prose.
var (
	inlineParts = regexp.MustCompile("`[^`\\n]+`|!?\\[[^\\]\\n]*\\]\\((?:[^()\\n]|\\([^()\\n]*\\))*\\)")
	decoration  = regexp.MustCompile(`\*\*([^*\n]+)\*\*|__([^_\n]+)__|\*([^*\n]+)\*|~~([^~\n]+)~~`)
	blockMarker = regexp.MustCompile(`^ {0,3}(?:#{1,6}|>|[-+*]|[0-9]{1,9}[.)])[ \t]+`)
)

func inlineText(text string) string {
	if !strings.ContainsAny(text, "*~_&[`") {
		return text
	}
	var out strings.Builder
	prose := func(s string) { out.WriteString(html.UnescapeString(decoration.ReplaceAllString(s, "$1$2$3$4"))) }
	last := 0
	for _, pair := range inlineParts.FindAllStringIndex(text, -1) {
		prose(text[last:pair[0]])
		token := text[pair[0]:pair[1]]
		switch token[0] {
		case '`':
			out.WriteString(token[1 : len(token)-1])
		case '[':
			prose(token[1:strings.Index(token, "](")])
		}
		last = pair[1]
	}
	prose(text[last:])
	return out.String()
}

func markdownMatches(text, query string) int {
	var block strings.Builder
	total := 0
	flush := func() {
		if block.Len() > 0 {
			total += strings.Count(normalizeSearch(block.String()), query)
			block.Reset()
		}
	}
	fence := ""
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				flush()
				fence = ""
				continue
			}
		} else {
			if trimmed == "" {
				flush()
				continue
			}
			if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
				flush()
				fence = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, trimmed[:1]))]
				continue
			}
			marker := blockMarker.FindString(line)
			if marker != "" {
				flush()
				line = line[len(marker):]
			}
			line = inlineText(line)
			if strings.HasPrefix(strings.TrimSpace(marker), "#") {
				block.WriteString(line)
				flush()
				continue
			}
		}
		block.WriteString(line)
		block.WriteByte('\n')
	}
	flush()
	return total
}
