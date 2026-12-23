//go:build windows

package server

import (
	"path/filepath"
	"strings"
)

func capabilityLaunchFixtureFilename() string {
	return "capability-launch-fixture.exe"
}

func capabilityLaunchSamePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}
