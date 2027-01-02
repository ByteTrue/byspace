//go:build !windows

package daemon

import "os"

func linkProfileEntry(source, dest string, directory bool) error {
	return os.Symlink(source, dest)
}
