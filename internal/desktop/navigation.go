package desktop

import (
	"net/url"
	"slices"
	"strings"
)

// Navigation accepts only the BySpace routes handled by the existing Expo
// navigation inbox. Launch arguments cannot select a new WebView origin.
func Navigation(raw string) fields {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "byspace" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil
	}
	parts := strings.FieldsFunc(u.EscapedPath(), func(r rune) bool { return r == '/' })
	for i, part := range parts {
		value, err := url.PathUnescape(part)
		if err != nil || strings.TrimSpace(value) == "" {
			return nil
		}
		parts[i] = strings.TrimSpace(value)
	}
	host := strings.ToLower(u.Host)
	switch host {
	case "h":
		if len(parts) == 3 && (parts[1] == "workspace" || parts[1] == "agent") {
			return fields{"kind": parts[1], "serverId": parts[0], parts[1] + "Id": parts[2]}
		}
	case "settings":
		if len(parts) == 1 && slices.Contains([]string{"general", "hosts", "appearance", "sidebar", "chat", "shortcuts", "notifications", "about"}, parts[0]) {
			return fields{"kind": "route", "route": "/settings/" + parts[0]}
		}
		fallthrough
	case "sessions", "schedules", "open-project", "new":
		if len(parts) == 0 {
			return fields{"kind": "route", "route": "/" + host}
		}
	}
	return nil
}
