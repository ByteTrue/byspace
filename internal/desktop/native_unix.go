//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package desktop

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
