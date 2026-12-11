//go:build !darwin && !windows

package daemon

import (
	"os"
	"path/filepath"
	"strings"
)

// loginEntryBase is the name of the default home's login entry, and what separates another home's
// key from it. Everywhere else the entry is an XDG autostart file, so the name is a file name.
func loginEntryBase() (base, separator string) { return "byspace", "-" }

// platformLoginStore is the XDG autostart directory a desktop session reads at login.
func platformLoginStore() (LoginStore, error) {
	dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if dir == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(userHome, ".config")
	}
	return fileLoginStore{
		dir:    filepath.Join(dir, "autostart"),
		suffix: ".desktop",
		render: renderAutostartEntry,
	}, nil
}

// platformLegacyServices is the systemd user unit older builds installed as a service, and the
// link that enabled it.
func platformLegacyServices() []LegacyService {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	unit := SystemdUnitPath(userHome)
	return []LegacyService{{
		Definition: unit,
		Enabled:    filepath.Join(filepath.Dir(unit), "default.target.wants", filepath.Base(unit)),
	}}
}
