package daemon

import (
	"os"
)

// Service definitions for an operator's own service manager.
//
// BySpace registers one thing on a machine - the login registration (see registration.go) - and
// that is what starts the daemon at login. A launchd plist or a systemd unit rendered here is for
// an operator who wants their own service manager to own the process; BySpace installs nothing
// from it.

// ServiceManagedEnv marks a daemon process started by a rendered unit/plist.
//
// The daemon reacts differently to a client's restart when a service manager owns it: it exits and
// lets the manager start the replacement, instead of spawning one (see Supervised).
const ServiceManagedEnv = "BYSPACE_SERVICE_MANAGED"

// Supervised reports whether a service manager owns this process and will restart it.
//
// A restart from inside a supervised daemon has to be an exit, not a spawn: systemd kills the rest
// of the unit's cgroup when the main process exits, so a replacement spawned here dies with it, and
// launchd keeps that child running while the unit itself reports not running. Both managers restart
// on a non-zero exit, which is why the restart path returns an error. INVOCATION_ID covers units
// installed before the marker variable existed.
func Supervised() bool {
	if os.Getenv(ServiceManagedEnv) != "" {
		return true
	}
	return os.Getenv("INVOCATION_ID") != ""
}
