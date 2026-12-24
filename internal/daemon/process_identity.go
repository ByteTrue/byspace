package daemon

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ByteTrue/byspace/internal/proc"
)

// Process identity: what tells the daemon process a pid lock recorded from a pid that has since
// been recycled by something else.
//
// A pid in a file is not a handle: after a crash the number can be reused by any process on the
// machine. Signalling it blindly means `byspace daemon stop` can kill something entirely
// unrelated — an editor, another daemon, whatever happened to inherit the number. The only way to
// know is to ask the OS what that pid is actually running.

// processRunsDaemonExecutable reports whether pid still runs the daemon process the lock recorded.
//
// The executable is the identity, not the words on the command line: the running executable is
// the daemon whether or not it shows a tray, and how it was started must not decide whether stop
// works. When the executable cannot be read the answer is "no": refusing to kill is recoverable,
// killing the wrong process is not.
func processRunsDaemonExecutable(pid int, lock PIDLockInfo) bool {
	if !lockHostMatches(lock) {
		return false
	}
	image, err := proc.Executable(pid)
	if err != nil || strings.TrimSpace(image) == "" {
		return false
	}
	if recorded := strings.TrimSpace(lock.ExeName); recorded != "" {
		return strings.EqualFold(executableName(recorded), executableName(image))
	}
	// A lock that records no executable — an older home, or a caller that wrote only a pid —
	// leaves the BySpace binary itself as the identity.
	return proc.IsBySpace(image)
}

// updateSuffix is what an update leaves on an executable's file name: installing on Windows moves
// the running file aside as `.old` or `.old-N`, and a staged download is `.new`.
var updateSuffix = regexp.MustCompile(`(?i)\.(exe|new|old(-\d+)?)$`)

// executableName is the file name a binary runs under, without the suffixes an update leaves
// behind, so a daemon with an update waiting is still the process the lock recorded.
func executableName(path string) string {
	name := filepath.Base(filepath.Clean(strings.ReplaceAll(path, `\`, "/")))
	for {
		trimmed := updateSuffix.ReplaceAllString(name, "")
		if trimmed == name {
			return name
		}
		name = trimmed
	}
}
