package desktop

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/local"
)

func cliCommand(command string) (fields, error) {
	user, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if strings.ContainsAny(exe, "%!\r\n\"") {
		return nil, errors.New("Cannot safely install BySpace command for this path")
	}
	shim := "@echo off\r\n\"" + exe + "\" %*\r\nexit /b %errorlevel%\r\n"
	dir := filepath.Join(user, ".local", "bin")
	name := filepath.Join(dir, "byspace.cmd")
	mode := os.FileMode(0600)
	if runtime.GOOS != "windows" {
		name = filepath.Join(dir, "byspace")
		mode = 0700
		shim = "#!/bin/sh\nexec '" + strings.ReplaceAll(exe, "'", "'\\''") + "' \"$@\"\n"
	}
	installed := false
	info, err := os.Lstat(name)
	if err == nil && info.Mode().IsRegular() && info.Size() == int64(len(shim)) {
		b, readErr := os.ReadFile(name)
		if readErr != nil {
			return nil, readErr
		}
		installed = string(b) == shim
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if command == "install_cli" && !installed {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return nil, err
		}
		_, err = io.WriteString(f, shim)
		if closeErr := f.Close(); err != nil {
			return nil, err
		} else if closeErr != nil {
			return nil, closeErr
		}
		installed = true
	} else if command == "uninstall_cli" && installed {
		if err := os.Remove(name); err != nil {
			return nil, err
		}
		installed = false
	}
	return fields{"installed": installed}, nil
}

func logs(home, name string) (fields, error) {
	f, err := local.Open(home, name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const limit = 128 << 10
	b, err := io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-limit), limit))
	if err != nil {
		return nil, err
	}
	return fields{"contents": string(b), "logPath": f.Name()}, nil
}
