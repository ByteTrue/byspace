package pathutil

import (
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// CanonicalPath resolves an existing path. EvalSymlinks leaves Windows junctions intact. Query the final name with
// metadata-only access so ordinary links and junctions have the same identity.
func CanonicalPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	h, err := windows.CreateFile(name, 0, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", &os.PathError{Op: "resolve", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", &os.PathError{Op: "resolve", Path: path, Err: err}
		}
		if int(n) >= len(buf) {
			buf = make([]uint16, n+1)
			continue
		}
		final := windows.UTF16ToString(buf[:n])
		if unc, ok := strings.CutPrefix(final, `\\?\UNC\`); ok {
			return `\\` + unc, nil
		}
		return strings.TrimPrefix(final, `\\?\`), nil
	}
}
