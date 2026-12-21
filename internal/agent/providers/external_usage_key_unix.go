//go:build unix

package providers

import (
	"context"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func openExternalUsageKey(ctx context.Context, path string) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	before, err := os.Lstat(canonical)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errUnsafeUsageKey
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The precheck rejects existing special files. NONBLOCK and NOFOLLOW also
	// keep a FIFO/symlink replacement between the check and open from blocking.
	fd, err := unix.Open(canonical, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), canonical)
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(before, after) {
		file.Close()
		return nil, errUnsafeUsageKey
	}
	if err := ctx.Err(); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
