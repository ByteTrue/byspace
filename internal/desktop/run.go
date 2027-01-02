//go:build windows || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/local"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type shell struct {
	app        *application.App
	host       *Host
	windows    sync.Map
	geometry   *windowGeometry
	updateExit *os.File
}

type view struct {
	zoom       *windowZoom
	session    *Window
	pending    string
	navigation fields
	mu         sync.Mutex
}

func Run(ctx context.Context, home string, target fields) error {
	assets, err := Assets()
	if err != nil {
		return err
	}
	h, err := New(home)
	if err != nil {
		return err
	}
	log, err := local.Open(h.home, "desktop.log")
	if err != nil {
		return err
	}
	defer log.Close()
	bindOutput(h)
	logger := slog.New(slog.NewTextHandler(log, nil))
	s := &shell{host: h, geometry: launchGeometry(h.home, true)}
	s.app = application.New(application.Options{
		Name: "BySpace", Logger: logger,
		Windows: application.WindowsOptions{WebviewUserDataPath: filepath.Join(h.home, "WebView2")},
		Assets:  application.AssetOptions{Handler: assets, DisableLogging: true},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: fmt.Sprintf("BySpace-%x", sha256.Sum256([]byte(strings.ToLower(h.home)))),
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				var target fields
				if len(data.Args) > 0 {
					target = Navigation(data.Args[len(data.Args)-1])
				}
				s.open("", target)
			},
		},
		RawMessageHandler: s.handle,
		OnShutdown: func() {
			if err := s.geometry.flush(true); err != nil {
				logger.Error("Save window position", "error", err)
			}
			h.stopOutput()
			stop, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			h.mu.Lock()
			defer h.mu.Unlock()
			if _, err := h.lifecycle(stop, "stop_desktop_daemon", json.RawMessage(`{"reason":"quit"}`)); err != nil {
				logger.Error("Desktop shutdown", "error", err)
			}
		},
	})
	if runtime.GOOS != "windows" {
		s.menu()
	}
	if runtime.GOOS == "windows" {
		// Wails populates Screen and Env while starting the platform app.
		s.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
			s.openWindow("", target, s.geometry)
		})
	} else {
		s.openWindow("", target, s.geometry)
	}
	done := context.AfterFunc(ctx, s.app.Quit)
	defer done()
	if runtime.GOOS == "windows" && UpdatePublicKey != "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		h.Offline = OfflineUpdate{PublicKey: UpdatePublicKey, Executable: exe, Restart: func() error {
			exit, err := launchUpdatedDesktop(exe, h.home)
			if err != nil {
				return err
			}
			s.updateExit = exit
			go s.app.Quit()
			return nil
		}}
	}
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if s.updateExit != nil {
			s.updateExit.Close()
		}
	}()
	return s.app.Run()
}

func post(win application.Window, msg fields) {
	data, err := json.Marshal(msg)
	if err == nil {
		win.ExecJS(`if(window.top===window && location.origin===` + strconv.Quote(appOrigin) + `)window.__byspaceReply?.(` + string(data) + `)`)
	}
}

func (s *shell) open(project string, target fields) {
	s.openWindow(project, target, launchGeometry(s.host.home, false))
}

func (s *shell) startupOptions(geometry *windowGeometry, screens []*application.Screen, dark bool) application.WebviewWindowOptions {
	// Wails only attaches the Windows application menu to a framed window.
	opts := application.WebviewWindowOptions{Title: "BySpace", URL: "/", Width: 1200, Height: 800, MinWidth: minWindowWidth, MinHeight: minWindowHeight, Frameless: runtime.GOOS == "linux", UseApplicationMenu: true, EnableFileDrop: true}
	if runtime.GOOS == "windows" {
		opts.BackgroundColour = s.host.startupColor(dark)
		if geometry != nil && len(screens) > 0 {
			if state, ok := geometry.load(screens); ok {
				geometry.mu.Lock()
				geometry.latest = state
				geometry.mu.Unlock()
				opts.Width, opts.Height = state.Width, state.Height
				if state.X != nil && state.Y != nil {
					opts.InitialPosition = application.WindowXY
					opts.X, opts.Y = *state.X, *state.Y
				}
				// Wails 3.2 applies StartState before positioning. Place the hidden
				// normal window first so restoring from maximized keeps its bounds.
				opts.Hidden = state.Maximized
			}
		}
	}
	return opts
}

func (s *shell) openWindow(project string, target fields, geometry *windowGeometry) {
	var screens []*application.Screen
	dark := false
	if runtime.GOOS == "windows" {
		screens = s.app.Screen.GetAll()
		dark = s.app.Env.IsDarkMode()
	}
	opts := s.startupOptions(geometry, screens, dark)
	v := &view{pending: project, navigation: target}
	var win *application.WebviewWindow
	if runtime.GOOS == "windows" {
		opts.UseApplicationMenu = false
		// The event loop is already running. Register handlers before Run
		// so the initial show and runtime-ready events cannot be missed.
		win = application.NewWindow(opts)
		v.zoom = bindWindowZoom(s.desktopMenu(), func(action string) { post(win, fields{"event": "desktop-zoom", "value": action}) })
		win.SetMenu(v.zoom.menu)
		s.app.Window.Add(win)
	} else {
		win = s.app.Window.NewWithOptions(opts)
	}
	if geometry != nil {
		geometry.bind(s, win)
	}
	v.session = s.host.Window(func(data any) { post(win, fields{"event": "local-daemon-transport-event", "value": data}) })
	v.session.Browser = newBrowser(win)
	v.session.ConfirmBrowser = func(message string) bool {
		t := v.session.prompts()
		return s.confirm(win, "BySpace · "+t.browser, message, t.allow, t.cancel)
	}
	v.session.ConfirmUpdate = func(version string) bool {
		t := v.session.prompts()
		return s.confirm(win, "BySpace", fmt.Sprintf(t.update, version), t.install, t.cancel)
	}
	v.session.ConfirmFile = func(name string) bool {
		if !localPath(name) {
			return false
		}
		info, err := os.Lstat(name)
		t := v.session.prompts()
		return err == nil && info.Mode().IsRegular() && s.confirm(win, t.file, name, t.attach, t.cancel)
	}
	v.session.ConfirmSSH = func(endpoint string) bool {
		t := v.session.prompts()
		return s.confirm(win, "BySpace SSH", endpoint, t.connect, t.cancel)
	}
	s.windows.Store(win.ID(), v)
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		details := e.Context().DropTargetDetails()
		if details == nil {
			return
		}
		token := details.Attributes["data-byspace-drop"]
		if token == "" {
			return
		}
		paths := e.Context().DroppedFiles()
		for _, path := range paths {
			if !localPath(path) {
				return
			}
		}
		post(win, fields{"event": "drop", "value": fields{"token": token, "paths": paths}})
	})
	win.OnWindowEvent(events.Common.WindowDidResize, func(*application.WindowEvent) { post(win, fields{"event": "resized"}) })
	endDocument := func(*application.WindowEvent) { v.session.endOutput(false) }
	if runtime.GOOS == "linux" {
		win.OnWindowEvent(events.Linux.WindowLoadStarted, endDocument)
	}
	if runtime.GOOS == "darwin" {
		win.OnWindowEvent(events.Mac.WebViewDidStartProvisionalNavigation, endDocument)
		win.OnWindowEvent(events.Mac.WebViewWebContentProcessDidTerminate, endDocument)
	}
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		s.windows.Delete(win.ID())
		if v.zoom != nil {
			v.zoom.recording.Store(true)
			v.zoom.menu.Destroy()
		}
		go v.session.Close()
	})
	if v.zoom != nil {
		runLaunchWindow(win, opts.Hidden)
	}
}

func runLaunchWindow(win application.Window, restoreMaximized bool) {
	win.Run()
	if restoreMaximized {
		win.Maximise()
		win.Show()
	}
}

func (s *shell) handle(win application.Window, raw string, origin *application.OriginInfo) {
	if origin == nil {
		return
	}
	checked := *origin
	if runtime.GOOS != "windows" {
		// WKWebView identifies the source frame. GTK only reports the
		// top URI, so desktop assets prohibit all child frames via CSP.
		if runtime.GOOS == "darwin" && !checked.IsMainFrame {
			return
		}
		if checked.TopOrigin == "" {
			checked.TopOrigin = checked.Origin
		}
	}
	origin = &checked
	if originOf(origin.Origin) != appOrigin || originOf(origin.TopOrigin) != appOrigin {
		return
	}
	val, ok := s.windows.Load(win.ID())
	if !ok {
		return
	}
	var req struct {
		Language string
		ID       int
		Command  string
		Args     json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &req) != nil || req.ID <= 0 {
		return
	}
	v := val.(*view)
	v.session.setLanguage(req.Language)
	result, err := s.invoke(win, v, origin, req.Command, req.Args)
	reply := fields{"id": req.ID, "value": result}
	if err != nil {
		reply["error"] = err.Error()
	}
	post(win, reply)
}

func (s *shell) invoke(win application.Window, v *view, origin *application.OriginInfo, cmd string, args json.RawMessage) (any, error) {
	var a struct {
		PendingOpenProjectPath, Title, DefaultPath, Message, OkLabel, CancelLabel, URL string
		Enabled, Directory, Multiple, CreateDirectory                                  bool
		Filters                                                                        []struct {
			Name       string
			Extensions []string
		}
	}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &a); err != nil {
			return nil, err
		}
	}
	switch cmd {
	case "desktop_get_system_idle_time":
		return systemIdle()
	case "listTargets", "openTarget", "openDefaultApp":
		return s.edit(win, cmd, args)
	case "setCapturingShortcut":
		if v.zoom != nil {
			application.InvokeSync(func() {
				if _, live := s.windows.Load(win.ID()); live {
					v.zoom.capture(a.Enabled)
				}
			})
		}
	case "openNew":
		s.open(a.PendingOpenProjectPath, nil)
	case "pendingProject":
		v.mu.Lock()
		defer v.mu.Unlock()
		project := v.pending
		v.pending = ""
		if project != "" {
			return project, nil
		}
	case "navigationReady":
		v.mu.Lock()
		defer v.mu.Unlock()
		target := v.navigation
		v.navigation = nil
		return target, nil
	case "minimize":
		win.Minimise()
	case "close":
		win.Close()
	case "toggleMaximize":
		win.ToggleMaximise()
	case "isMaximized":
		return win.IsMaximised(), nil
	case "setFullscreen":
		if a.Enabled {
			win.Fullscreen()
		} else {
			win.UnFullscreen()
		}
	case "isFullscreen":
		return win.IsFullscreen(), nil
	case "updateChrome":
		var chrome startupChrome
		if err := json.Unmarshal(args, &chrome); err != nil {
			return nil, err
		}
		if rgb, ok := opaqueRGB(chrome.BackgroundColor); ok {
			win.SetBackgroundColour(rgb)
			if runtime.GOOS == "windows" {
				return nil, s.host.rememberChrome(chrome)
			}
		}
	case "openDialog":
		d := s.app.Dialog.OpenFile().AttachToWindow(win).SetTitle(a.Title).CanChooseFiles(!a.Directory).CanChooseDirectories(a.Directory).CanCreateDirectories(a.CreateDirectory)
		if a.DefaultPath != "" {
			d.SetDirectory(a.DefaultPath)
		}
		for _, filter := range a.Filters {
			patterns := []string{}
			for _, ext := range filter.Extensions {
				patterns = append(patterns, "*."+ext)
			}
			d.AddFilter(filter.Name, strings.Join(patterns, ";"))
		}
		if a.Multiple {
			paths, err := d.PromptForMultipleSelection()
			if len(paths) == 0 {
				return nil, err
			}
			return paths, err
		}
		path, err := d.PromptForSingleSelection()
		if path == "" {
			return nil, err
		}
		return path, err
	case "ask":
		if a.OkLabel == "" {
			a.OkLabel = "OK"
		}
		if a.CancelLabel == "" {
			a.CancelLabel = v.session.prompts().cancel
		}
		return s.confirm(win, a.Title, a.Message, a.OkLabel, a.CancelLabel), nil
	case "openUrl":
		u, err := url.Parse(a.URL)
		if err != nil || u.User != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
			return nil, errors.New("Unsupported external URL")
		}
		t := v.session.prompts()
		if s.confirm(win, "BySpace", a.URL, t.open, t.cancel) {
			return nil, s.app.Browser.OpenURL(a.URL)
		}
	default:
		return v.session.Invoke(context.Background(), origin.Origin, origin.TopOrigin, cmd, args)
	}
	return nil, nil
}

func (s *shell) confirm(win application.Window, title, message, yes, no string) bool {
	if runtime.GOOS != "windows" && !win.IsFocused() {
		return false
	}
	d := s.app.Dialog.Question().AttachToWindow(win).SetTitle(title).SetMessage(message)
	// GTK dispatches its callbacks after Show returns. Never infer approval
	// from showing a dialog, a missing callback or a destroyed parent.
	answer := make(chan bool, 1)
	d.AddButton(yes).OnClick(func() { answer <- true })
	d.AddButton(no).SetAsCancel().SetAsDefault().OnClick(func() { answer <- false })
	d.Show()
	select {
	case ok := <-answer:
		_, alive := s.windows.Load(win.ID())
		return alive && ok
	case <-time.After(2 * time.Minute):
		return false
	}
}
