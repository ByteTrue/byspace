package providers

import (
	"net/url"
	"strings"
	"unicode"
)

// Match the web question card. Never fetch an agent-provided link on the host.
func safeQuestionURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || strings.Contains(raw, "\\") || strings.IndexFunc(raw, unicode.IsSpace) >= 0 {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
}

func externalQuestion(id, title, message, link string) map[string]any {
	return map[string]any{"id": id, "header": title, "question": message, "externalUrl": link, "options": []map[string]any{{"label": "true"}}}
}
