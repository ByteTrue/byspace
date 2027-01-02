package daemon

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// EvalSymlinks normalizes case and short names but can leave NTFS junctions
// in place. Ask Windows for the final DOS path of the selected directory.
func resolveSelection(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", err
		}
		if n >= uint32(len(buf)) {
			buf = make([]uint16, n+1)
			continue
		}
		final := windows.UTF16ToString(buf[:n])
		if unc, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
			final = `\\` + unc
		} else if dos, ok := strings.CutPrefix(final, `\\?\`); ok && len(dos) > 2 && dos[1] == ':' {
			final = dos
		}
		return filepath.EvalSymlinks(final)
	}
}
