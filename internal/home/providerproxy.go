package home

import (
	"runtime"
	"strings"
)

// withLoopbackNoProxy leaves the host's proxy routing intact except for local provider RPCs.
func withLoopbackNoProxy(env []string) []string {
	if runtime.GOOS == "windows" {
		key, value := "NO_PROXY", ""
		out := make([]string, 0, len(env)+1)
		for _, entry := range env {
			name, text, _ := strings.Cut(entry, "=")
			if strings.EqualFold(name, "NO_PROXY") {
				key, value = name, text
			} else {
				out = append(out, entry)
			}
		}
		return append(out, key+"="+loopbackNoProxyValue(value))
	}

	upper, lower := false, ""
	lowerSet := false
	for i, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		switch name {
		case "NO_PROXY":
			upper = true
			env[i] = name + "=" + loopbackNoProxyValue(value)
		case "no_proxy":
			lowerSet = true
			lower = loopbackNoProxyValue(value)
			env[i] = name + "=" + lower
		}
	}
	if !upper {
		if !lowerSet {
			lower = loopbackNoProxyValue("")
		}
		env = append(env, "NO_PROXY="+lower)
	}
	return env
}

func loopbackNoProxyValue(value string) string {
	entries := make([]string, 0)
	seen := make(map[string]bool)
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			entries = append(entries, entry)
			normalized := strings.ToLower(entry)
			if strings.HasPrefix(normalized, "[") && strings.HasSuffix(normalized, "]") {
				normalized = normalized[1 : len(normalized)-1]
			}
			seen[normalized] = true
		}
	}
	if !seen["*"] {
		for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
			if !seen[host] {
				entries = append(entries, host)
			}
		}
	}
	return strings.Join(entries, ",")
}
