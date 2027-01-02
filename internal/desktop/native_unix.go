//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package desktop

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const appOrigin = "wails://localhost"

func localPath(p string) bool {
	return filepath.IsAbs(p) && !strings.HasPrefix(p, "//") && !strings.ContainsAny(p, "\x00\r\n")
}

func editors() []editor {
	manager := editor{"explorer", "Files", "xdg-open"}
	if runtime.GOOS == "darwin" {
		manager = editor{"explorer", "Finder", "/usr/bin/open"}
	}
	var list []editor
	for _, e := range []editor{
		{"cursor", "Cursor", "cursor"}, {"vscode", "Visual Studio Code", "code"}, {"vscode-insiders", "Visual Studio Code Insiders", "code-insiders"}, {"vscodium", "VSCodium", "codium"}, {"kiro", "Kiro", "kiro"}, manager,
	} {
		if path, err := exec.LookPath(e.exe); err == nil && localPath(path) {
			e.exe = path
			list = append(list, e)
		}
	}
	return list
}

func detachLaunchConsole() {}

func bindOutput(h *Host) {
	bindNativeServices(h)
	h.MuteIfUnmuted = func() (func() error, error) {
		return muteOutput(runtime.GOOS, func(bin string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, filepath.Join("/usr/bin", bin), args...)
			cmd.Env = append(os.Environ(), "LC_ALL=C")
			out, err := cmd.Output()
			return string(out), err
		})
	}
}
