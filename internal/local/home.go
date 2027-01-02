// Package local provides per-user filesystem locks and owner-only control channels.
package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Home resolves an installation independently of the current working project.
// Refuse the upstream product's data, even when selected through a symlink.
func Home(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	root := abs
	for {
		if resolved, e := filepath.EvalSymlinks(root); e == nil {
			tail, err := filepath.Rel(root, abs)
			if err != nil {
				return "", err
			}
			abs = filepath.Join(resolved, tail)
			break
		} else if !os.IsNotExist(e) {
			return "", e
		}
		if filepath.Dir(root) == root {
			return "", fmt.Errorf("invalid home: %s", dir)
		}
		root = filepath.Dir(root)
	}
	user, _ := os.UserHomeDir()
	if abs == user || filepath.Dir(abs) == abs {
		return "", errors.New("TARGET_INVALID: choose a dedicated BySpace directory")
	}
	for p := abs; filepath.Dir(p) != p; p = filepath.Dir(p) {
		if strings.EqualFold(filepath.Base(p), ".paseo") || strings.EqualFold(filepath.Base(p), "paseo-home") ||
			(os.Getenv("PASEO_HOME") != "" && strings.EqualFold(filepath.Clean(os.Getenv("PASEO_HOME")), p)) {
			return "", errors.New("TARGET_INVALID: refusing an existing Paseo home")
		}
	}
	if _, err := os.Lstat(filepath.Join(abs, "paseo.pid")); err == nil {
		return "", errors.New("TARGET_INVALID: refusing a Paseo installation")
	}
	return abs, nil
}

func Prepare(home string) error {
	info, err := os.Lstat(home)
	if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(home), 0700); err != nil {
			return err
		}
		if err := MkdirPrivate(home); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err = os.Lstat(home)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("expected a private directory: %s", home)
	}
	return checkPrivate(home)
}

func Open(home, name string) (*os.File, error) {
	p := filepath.Join(home, name)
	if info, err := os.Lstat(p); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("refusing non-regular file: %s", p)
	}
	return os.OpenFile(p, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
}

// Locks are released by the kernel on exit. An old PID is never a capability.
func Lock(home, name string, wait bool) (*os.File, error) {
	file, err := Open(home, name)
	if err != nil {
		return nil, err
	}
	if err = lock(file, wait); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}
