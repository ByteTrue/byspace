//go:build !windows

package server

import "path/filepath"

func capabilityLaunchFixtureFilename() string {
	return "capability-launch-fixture"
}

func capabilityLaunchSamePath(a, b string) bool {
	return filepath.Clean(a) == filepath.Clean(b)
}
