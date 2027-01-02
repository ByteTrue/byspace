package desktop

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Supplied at link time only. Local builds have no publisher trust root.
var UpdatePublicKey string

func previousDigest(path string) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("Previous desktop executable unavailable")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// The old process holds the writer until Wails releases its single-instance
// lock and stops the managed daemon. The new image starts only after EOF.
func launchUpdatedDesktop(exe, home string) (*os.File, error) {
	digest, err := previousDigest(exe + ".previous")
	if err != nil {
		return nil, err
	}
	read, exit, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer read.Close()
	if _, err = exit.Write(digest); err != nil {
		exit.Close()
		return nil, err
	}
	cmd := exec.Command(exe, "desktop", "--after-update", "--home", home)
	cmd.Stdin = read
	if err := cmd.Start(); err != nil {
		exit.Close()
		return nil, err
	}
	cmd.Process.Release()
	return exit, nil
}

func AwaitUpdateExit() error {
	exe, err := os.Executable()
	if err != nil || runtime.GOOS != "windows" || UpdatePublicKey == "" || !strings.EqualFold(filepath.Base(exe), updateBinary()) {
		return errors.New("Desktop update handoff unavailable")
	}
	digest, err := io.ReadAll(io.LimitReader(os.Stdin, sha256.Size+1))
	if err != nil || len(digest) != sha256.Size {
		return errors.New("Invalid desktop update handoff")
	}
	backup := exe + ".previous"
	if previous, err := previousDigest(backup); err == nil && bytes.Equal(previous, digest) {
		for range 20 {
			if err := os.Remove(backup); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	return nil
}
