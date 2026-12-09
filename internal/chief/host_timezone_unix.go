//go:build !windows

package chief

import (
	"os"
	"strings"
)

func systemTimezoneCandidates() []string {
	var candidates []string
	if raw, err := os.ReadFile("/etc/timezone"); err == nil {
		if name := strings.TrimSpace(string(raw)); name != "" {
			candidates = append(candidates, name)
		}
	}
	if target, err := os.Readlink("/etc/localtime"); err == nil {
		if name := zoneNameFromLocaltimeLink(target); name != "" {
			candidates = append(candidates, name)
		}
	}
	return candidates
}
