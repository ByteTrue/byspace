package daemon

import (
	"regexp"
	"strings"
	"unicode/utf16"
)

var markdownDelimiters = regexp.MustCompile("(?m)^ {0,3}(?:`{3,}|~{3,})|`+")

// Keep byte offsets stable while excluding code from slash-token recognition.
func proseTokens(text string) string {
	masked := []byte(text)
	matches := markdownDelimiters.FindAllStringIndex(text, -1)
	for i := 0; i < len(matches); i++ {
		start, end := matches[i][0], matches[i][1]
		mark := strings.TrimLeft(text[start:end], " ")
		fence := (start == 0 || text[start-1] == '\n') && len(mark) >= 3
		if fence && mark[0] == '`' {
			info, _, _ := strings.Cut(text[end:], "\n")
			fence = !strings.Contains(info, "`")
		}
		if !fence && mark[0] == '~' {
			continue
		}
		stop := -1
		if fence {
			stop = len(text)
		}
		for j := i + 1; j < len(matches); j++ {
			a, b := matches[j][0], matches[j][1]
			close := strings.TrimLeft(text[a:b], " ")
			if fence {
				if text[a-1] != '\n' || !strings.HasPrefix(close, mark) {
					continue
				}
				tail, _, _ := strings.Cut(text[b:], "\n")
				if strings.TrimSpace(tail) != "" {
					continue
				}
			} else if close != mark {
				continue
			}
			stop = b
			i = j
			break
		}
		if stop < 0 {
			continue
		}
		for k := start; k < stop; k++ {
			masked[k] = 'x'
		}
		if stop == len(text) {
			break
		}
	}
	return string(masked)
}

func utf16Length(text string) int {
	n := 0
	for _, r := range text {
		n += utf16.RuneLen(r)
	}
	return n
}

func (o *openCodeConnection) skillContent(text string, offset int, fallback bool) (string, []result) {
	if !strings.Contains(text, "/") {
		return text, nil
	}
	known := map[string]bool{}
	for _, c := range o.commands {
		if c["kind"] == "skill" {
			known[str(c["name"])] = true
		}
	}
	if len(known) == 0 {
		return text, nil
	}
	masked := proseTokens(text)
	out := []byte(text)
	var refs []result
	var ids []string
	seen := map[string]bool{}
	cursor, last := 0, 0
	onlySkills := true
	for _, word := range strings.Fields(masked) {
		at := cursor + strings.Index(masked[cursor:], word)
		cursor = at + len(word)
		id, ok := strings.CutPrefix(word, "/")
		if !ok || strings.Contains(id, "/") {
			onlySkills = false
			continue
		}
		if !known[id] {
			id = strings.TrimRight(id, ".,!?;:)]}")
		}
		if !known[id] {
			onlySkills = false
			continue
		}
		if len(word) != 1+len(id) {
			onlySkills = false
		}
		out[at] = '@'
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		offset += utf16Length(text[last:at])
		last = at
		refs = append(refs, result{"id": id, "mention": result{"start": offset, "end": offset + 1 + utf16Length(id), "text": "@" + id}})
	}
	if fallback && onlySkills && len(ids) > 0 {
		for _, ref := range refs {
			delete(ref, "mention")
		}
		suffix := " skill."
		if len(ids) > 1 {
			suffix = " skills."
		}
		return "Use the " + strings.Join(ids, ", ") + suffix, refs
	}
	return string(out), refs
}
