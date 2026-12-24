package daemon

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

var errPIDFileMissing = errors.New("pid lock file is missing")

// withLockedPIDFile serializes every read-modify-write of byspace.pid with an OS file lock on the
// pid file itself. The lock is held only for the operation; the file's contents record the owner
// for the rest of the process lifetime. The same-file check after acquiring the lock closes the
// reclaim race: a waiter that opened a lock file another process has since removed starts again
// on the newly created path instead of writing into an unlinked file.
func withLockedPIDFile(homeDir string, create bool, fn func(f *os.File, info PIDLockInfo, valid bool) error) error {
	if create {
		if err := os.MkdirAll(homeDir, 0o700); err != nil {
			return err
		}
	}
	path := PIDPath(homeDir)
	var lastErr error
	for attempt := 0; attempt < 100; attempt++ {
		f, err := openPIDFile(path, create)
		if err != nil {
			if !create && errors.Is(err, os.ErrNotExist) {
				return errPIDFileMissing
			}
			lastErr = err
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if err := lockPIDHandle(f); err != nil {
			_ = f.Close()
			return err
		}
		current, statErr := f.Stat()
		atPath, pathErr := os.Stat(path)
		if statErr != nil || pathErr != nil || !os.SameFile(current, atPath) {
			_ = unlockPIDHandle(f)
			_ = f.Close()
			if statErr != nil {
				return statErr
			}
			lastErr = pathErr
			time.Sleep(5 * time.Millisecond)
			continue
		}
		data, readErr := io.ReadAll(f)
		if readErr != nil {
			_ = unlockPIDHandle(f)
			_ = f.Close()
			return readErr
		}
		info, valid := parsePIDLock(data)
		opErr := fn(f, info, valid)
		unlockErr := unlockPIDHandle(f)
		closeErr := f.Close()
		if opErr != nil {
			return opErr
		}
		if unlockErr != nil {
			return unlockErr
		}
		return closeErr
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("pid lock file kept changing while it was being read")
}

func writePIDLockFile(f *os.File, info PIDLockInfo) error {
	data, err := info.bytes()
	if err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}

// ErrPIDLockHeld means a live daemon already owns this home's pid lock.
var ErrPIDLockHeld = errors.New("pid lock is held by a live daemon")

func lockHeldError(info PIDLockInfo) error {
	return fmt.Errorf("%w (pid %d)", ErrPIDLockHeld, info.PID)
}

// pidLockHeartbeatExpired reports whether the lock file has not been touched within
// PidLockStaleAfter.
func pidLockHeartbeatExpired(homeDir string) bool {
	st, err := os.Stat(PIDPath(homeDir))
	if err != nil {
		return false
	}
	return time.Since(st.ModTime()) > PidLockStaleAfter
}

// removePIDFileIf removes the pid file only when the locked document still satisfies match.
func removePIDFileIf(homeDir string, match func(PIDLockInfo, bool) bool) {
	_ = withLockedPIDFile(homeDir, false, func(_ *os.File, info PIDLockInfo, valid bool) error {
		if !match(info, valid) {
			return nil
		}
		return os.Remove(PIDPath(homeDir))
	})
}

func removeStalePIDFile(homeDir string) {
	removePIDFileIf(homeDir, func(info PIDLockInfo, valid bool) bool {
		return !valid || IsStale(homeDir, info)
	})
}

func removePIDFileOwned(homeDir string, owner PIDLockInfo) {
	removePIDFileIf(homeDir, func(info PIDLockInfo, valid bool) bool {
		if !valid || info.PID != owner.PID {
			return false
		}
		return owner.StartedAt == "" || info.StartedAt == owner.StartedAt
	})
}
