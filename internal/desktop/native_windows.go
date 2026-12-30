package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

func (s *shell) menu() {
	m := application.NewMenu()
	file := m.AddSubmenu("File")
	file.Add("New Window").OnClick(func(*application.Context) { s.open("", nil) })
	m.AddRole(application.EditMenu)
	m.AddRole(application.ViewMenu)
	m.AddRole(application.WindowMenu)
	s.app.Menu.Set(m)
}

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

type editor struct{ id, label, exe string }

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

func (s *shell) edit(win application.Window, command string, args json.RawMessage) (any, error) {
	var a struct {
		Path, EditorID, WorkspacePath, FilePath string
		Line, Column                            int
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	if command == "listTargets" {
		list := []fields{}
		for _, e := range editors() {
			kind, icon := "editor", "terminal"
			if e.id == "explorer" {
				kind, icon = "file-manager", "folder"
			}
			list = append(list, fields{"id": e.id, "label": e.label, "kind": kind, "icon": fields{"kind": "symbol", "name": icon}})
		}
		return list, nil
	}
	if command == "openDefaultApp" {
		if !localPath(a.Path) {
			return nil, errors.New("Select a local document")
		}
		switch strings.ToLower(filepath.Ext(a.Path)) {
		case ".txt", ".pdf", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".md", ".log", ".json":
			if s.confirm(win, "Open with default app", a.Path, "Open", "Cancel") {
				return nil, s.app.Browser.OpenFile(a.Path)
			}
			return nil, nil
		}
		return nil, errors.New("Unsupported document type")
	}
	if !localPath(a.WorkspacePath) {
		return nil, errors.New("Select a local workspace")
	}
	target := a.WorkspacePath
	if a.FilePath != "" {
		target = a.FilePath
		if filepath.IsLocal(target) {
			target = filepath.Join(a.WorkspacePath, target)
		}
		rel, err := filepath.Rel(a.WorkspacePath, target)
		if !localPath(target) || err != nil || !filepath.IsLocal(rel) {
			return nil, errors.New("File outside workspace")
		}
	}
	for _, e := range editors() {
		if e.id != a.EditorID {
			continue
		}
		info, err := os.Stat(target)
		if err != nil {
			return nil, err
		}
		if !s.confirm(win, "Open in "+e.label, target, "Open", "Cancel") {
			return nil, nil
		}
		arguments := []string{target}
		if !info.IsDir() {
			if e.id == "explorer" {
				arguments = []string{"/select,", target}
			} else if a.Line > 0 {
				arguments = []string{"--goto", fmt.Sprintf("%s:%d:%d", target, a.Line, max(1, a.Column))}
			}
		}
		cmd := exec.Command(e.exe, arguments...)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		return nil, cmd.Process.Release()
	}
	return nil, errors.New("Editor is not installed")
}
