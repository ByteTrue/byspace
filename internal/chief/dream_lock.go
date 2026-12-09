package chief

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ErrDreamBusy reports that the workspace memory is already in use: a Dream run or another memory
// restore holds it. Nothing proceeds while it is held, so a restore can never overwrite the
// writes of a run that is in flight and two restores can never collide on the index.
var ErrDreamBusy = errors.New("chief: a Dream run is in progress")

// dreamLockPath is where the workspace memory lock lives. It sits inside the repository when there
// is one, where a Dream run's workspace snapshot never looks and git never reports it, and next to
// the workspace otherwise.
func dreamLockPath(workspaceDir string) string {
	workspaceDir = ExpandPath(workspaceDir)
	if info, err := os.Stat(filepath.Join(workspaceDir, ".git")); err == nil && info.IsDir() {
		return filepath.Join(workspaceDir, ".git", "dream.lock")
	}
	return filepath.Join(workspaceDir, ".dream.lock")
}

// AcquireDreamLock takes the workspace memory lock without waiting and returns the function that
// releases it. It returns ErrDreamBusy when a Dream run or another restore already holds the lock.
// The lock belongs to an open file the operating system locks, so it dies with the process that
// took it: a crashed run can never wedge the workspace.
func AcquireDreamLock(workspaceDir string) (func(), error) {
	path := dreamLockPath(workspaceDir)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("chief: could not open %s: %w", path, err)
	}
	release, err := tryLockFile(file)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, errDreamLockHeld) {
			return nil, ErrDreamBusy
		}
		return nil, fmt.Errorf("chief: could not lock %s: %w", path, err)
	}
	return func() {
		_ = release()
		_ = file.Close()
	}, nil
}
