package home

import "os"

// DevModeEnv marks a daemon/CLI invocation started by the repository's development helpers.
//
// Development builds share the packaged binary's version and capabilities, but must not mutate
// the machine's login items, auto-check/install releases, or restart themselves in the background.
// Keeping the flag explicit avoids treating arbitrary BYSPACE_NODE_ENV test setups as a developer's
// everyday daemon.
const DevModeEnv = "BYSPACE_DEV_MODE"

// DevMode reports whether this process was started in repository development mode.
func DevMode() bool {
	return os.Getenv(DevModeEnv) == "1"
}
