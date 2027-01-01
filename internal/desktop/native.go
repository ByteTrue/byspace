//go:build windows || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type editor struct{ id, label, exe string }

func (s *shell) menu() { s.app.Menu.Set(s.desktopMenu()) }

func (s *shell) desktopMenu() *application.Menu {
	m := application.NewMenu()
	if runtime.GOOS == "darwin" {
		m.AddRole(application.AppMenu)
	}
	file := m.AddSubmenu("File")
	newWindow := file.Add("New Window").OnClick(func(*application.Context) { s.open("", nil) })
	m.AddRole(application.EditMenu)
	m.AddRole(application.ViewMenu)
	m.AddRole(application.WindowMenu)
	if runtime.GOOS == "windows" {
		// preload.js handles this key and suppresses repeats and shortcut capture.
		// Use the Win32 menu hint column without registering a second handler.
		newWindow.SetLabel("New Window\tCtrl+Shift+N")
		// WebView2 already pastes on Ctrl+V. A Wails accelerator pastes again.
		// Zoom keys belong to the preload so the recorder can intercept them.
		for role, hint := range map[application.Role]string{
			application.Paste:     "Ctrl+V",
			application.ZoomIn:    "Ctrl+=",
			application.ZoomOut:   "Ctrl+-",
			application.ResetZoom: "Ctrl+0",
		} {
			if item := m.FindByRole(role); item != nil {
				item.RemoveAccelerator()
				item.SetLabel(item.Label() + "\t" + hint)
			}
		}
		// The workspace owns Ctrl+W for closing the current tab. Keep the
		// native Close action available from Window without stealing that key.
		if closeItem := m.FindByRole(application.CloseWindow); closeItem != nil {
			closeItem.RemoveAccelerator()
		}
	}
	return m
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
				switch runtime.GOOS {
				case "windows":
					arguments = []string{"/select,", target}
				case "darwin":
					arguments = []string{"-R", target}
				default:
					arguments = []string{filepath.Dir(target)}
				}
			} else if a.Line > 0 {
				arguments = []string{"--goto", fmt.Sprintf("%s:%d:%d", target, a.Line, max(1, a.Column))}
			}
		}
		cmd := exec.Command(e.exe, arguments...)
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		go cmd.Wait()
		return nil, nil
	}
	return nil, errors.New("Editor is not installed")
}
