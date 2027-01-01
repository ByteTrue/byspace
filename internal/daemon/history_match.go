package daemon

import (
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Match classes follow packages/protocol/src/search/text-match.ts, best first.
const (
	historyWord = iota
	historyInside
	historyScattered
	historyMiss
)

func historyLetter(c rune) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

// At most two edits. Walk equal runs without allocating an edit matrix.
func historyEdits(a, b string, budget int) bool {
	if len(a) > len(b)+budget || len(b) > len(a)+budget {
		return false
	}
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	if budget > 0 && len(a) > 1 && len(b) > 1 && a[0] == b[1] && a[1] == b[0] && historyEdits(a[2:], b[2:], budget-1) {
		return true
	}
	return budget > 0 && (historyEdits(a[1:], b[1:], budget-1) || historyEdits(a, b[1:], budget-1) || historyEdits(a[1:], b, budget-1))
}

func historyTypo(token, word string) bool {
	if len(token) < 4 || strings.IndexFunc(token, func(c rune) bool { return !historyLetter(c) }) >= 0 {
		return false
	}
	if len(token) == 4 {
		if len(word) < 4 {
			return false
		}
		for i := 0; i < 3; i++ {
			if token[:i] == word[:i] && token[i] == word[i+1] && token[i+1] == word[i] && token[i+2:] == word[i+2:4] {
				return true
			}
		}
		return false
	}
	budget := 1
	if len(token) >= 8 {
		budget = 2
	}
	return historyEdits(token, word, budget) || historyEdits(token, word[:min(len(word), len(token))], budget) || historyEdits(token, word[:min(len(word), len(token)+budget)], budget)
}

func historyToken(token, text string, typoTolerant bool) int {
	best := historyMiss
	for start := 0; start < len(text); {
		i := strings.Index(text[start:], token)
		if i < 0 {
			break
		}
		i += start
		if i == 0 || !historyLetter(rune(text[i-1])) {
			return historyWord
		}
		best = historyInside
		start = i + 1
	}
	if best == historyInside {
		return best
	}
	for _, word := range strings.Fields(text) {
		rest := token
		for _, c := range word {
			if tail, ok := strings.CutPrefix(rest, string(c)); ok {
				rest = tail
				if rest == "" {
					return historyScattered
				}
			}
		}
	}
	if !typoTolerant {
		return historyMiss
	}
	for _, word := range strings.FieldsFunc(text, func(c rune) bool { return !historyLetter(c) }) {
		if historyTypo(token, word) {
			return historyScattered
		}
	}
	return historyMiss
}

func historyClass(tokens []string, fields ...string) int {
	return textFieldsClass(tokens, fields, cases.Lower(language.Und).String, true)
}

func textFieldsClass(tokens, fields []string, lower func(string) string, typoTolerant bool) int {
	worst := historyWord
	for _, token := range tokens {
		best := historyMiss
		for _, field := range fields {
			best = min(best, historyToken(token, lower(field), typoTolerant))
			if best == historyWord {
				break
			}
		}
		if best == historyMiss {
			return best
		}
		worst = max(worst, best)
	}
	return worst
}

func prepareHistoryNameQuery(query string) func(...string) bool {
	// Passive history names use full lowercase and tolerate spelling mistakes.
	// Keep the caser local to this list read and leave timeline folding alone.
	lower := cases.Lower(language.Und).String
	tokens := strings.Fields(lower(query))
	return func(fields ...string) bool {
		return textFieldsClass(tokens, fields, lower, true) != historyMiss
	}
}
