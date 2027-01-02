package desktop

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func systemIdle() (uint32, error) {
	var info struct{ Size, Time uint32 }
	info.Size = uint32(unsafe.Sizeof(info))
	ok, _, err := windows.NewLazySystemDLL("user32.dll").NewProc("GetLastInputInfo").Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return 0, err
	}
	now, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetTickCount64").Call()
	return uint32(now) - info.Time, nil
}

func localPath(p string) bool {
	return filepath.IsAbs(p) && len(filepath.VolumeName(p)) == 2 && !strings.ContainsAny(p[2:], ":\x00\r\n")
}

func editors() []editor {
	var result []editor
	for _, e := range []editor{
		{"cursor", "Cursor", `cursor\Cursor.exe`},
		{"vscode", "Visual Studio Code", `Microsoft VS Code\Code.exe`},
		{"vscode-insiders", "Visual Studio Code Insiders", `Microsoft VS Code Insiders\Code - Insiders.exe`},
		{"vscodium", "VSCodium", `VSCodium\VSCodium.exe`},
		{"kiro", "Kiro", `Kiro\Kiro.exe`},
	} {
		for _, root := range []string{filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs"), os.Getenv("ProgramFiles")} {
			if !localPath(root) {
				continue
			}
			name := filepath.Join(root, e.exe)
			if info, err := os.Stat(name); err == nil && info.Mode().IsRegular() {
				e.exe = name
				result = append(result, e)
				break
			}
		}
	}
	if root, err := windows.GetWindowsDirectory(); err == nil {
		result = append(result, editor{"explorer", "Explorer", filepath.Join(root, "explorer.exe")})
	}
	return result
}

const appOrigin = "http://wails.localhost"

func standaloneConsole(count uintptr, first, self uint32) bool {
	return count == 1 && first == self
}

func bindOutput(*Host) {}

func detachLaunchConsole() {
	// The portable executable is also the CLI. Only the desktop entry
	// detaches, and only when Windows gave it a console of its own.
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	var pid uint32
	count, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&pid)), 1)
	if standaloneConsole(count, pid, uint32(os.Getpid())) {
		kernel.NewProc("FreeConsole").Call()
	}
}
