//go:build darwin

package daemon

import (
	"os"
	"path/filepath"
)

// loginEntryBase is the name of the default home's login entry, and what separates another home's
// key from it. On macOS the entry is a LaunchAgent, so the name is a launchd label.
func loginEntryBase() (base, separator string) { return "com.bytetrue.byspace", "." }

// platformLoginStore is macOS's login entries: one LaunchAgent plist per entry, in the directory
// launchd reads at login. Writing or deleting a file there says nothing to a job that is already
// loaded, so a running daemon is never signalled.
func platformLoginStore() (LoginStore, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return fileLoginStore{
		dir:    filepath.Join(userHome, "Library", "LaunchAgents"),
		suffix: ".plist",
		render: renderLaunchAgent,
	}, nil
}

// platformLegacyServices is the LaunchAgent older builds installed as a service. A LaunchAgent is
// its own registration, so there is no link that enables it.
func platformLegacyServices() []LegacyService {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []LegacyService{{Definition: LaunchdPlistPath(userHome)}}
}
