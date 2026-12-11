// Package selfupdate downloads and installs a newer BySpace release.
//
// Ported from daemon-self-updater.ts. The mechanism differs because the distribution does: the node
// daemon shells out to `npm install -g`, and a Go binary is a single file that downloads itself.
//
// Kept from the node implementation because each one prevents a real failure:
//
//   - An unsupported install is refused with a reason rather than attempted. The node daemon
//     refuses when it was not installed by npm; the Go equivalent refuses when the binary is
//     somewhere it may not overwrite.
//   - Progress is reported as it happens: a download of tens of megabytes is long enough that a
//     silent request looks hung.
package selfupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReleaseBaseURL is where release archives live.
//
// BYSPACE_RELEASE_BASE_URL points it at a mirror: air-gapped and self-hosted installs fetch from
// somewhere other than GitHub.
var ReleaseBaseURL = "https://github.com/ByteTrue/byspace/releases/download"

// releaseBaseURL resolves the download root, honouring the mirror override.
func releaseBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("BYSPACE_RELEASE_BASE_URL")); v != "" {
		return strings.TrimSuffix(v, "/")
	}
	return ReleaseBaseURL
}

// writableReason reports why the binary cannot be replaced, or "" when it can.
//
// A probe file answers the question instead of guessing from mode bits: an immutable flag or a
// read-only mount is not visible in them.
func writableReason(executable string) string {
	dir := filepath.Dir(executable)
	probe, err := os.CreateTemp(dir, ".byspace-update-probe-*")
	if err != nil {
		if os.IsPermission(err) {
			return fmt.Sprintf("cannot update: %s is not writable. Reinstall from a release archive, or move the binary somewhere you own.", dir)
		}
		if strings.Contains(strings.ToLower(err.Error()), "read-only") {
			return fmt.Sprintf("cannot update: %s is on a read-only volume.", dir)
		}
		return fmt.Sprintf("cannot update: %s is not writable (%v).", dir, err)
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name())
	return ""
}
