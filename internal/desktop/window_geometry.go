//go:build windows || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	minWindowWidth  = 400
	minWindowHeight = 300
)

// Keep the previous flat Rect document readable. Missing coordinates let
// the window manager place a window after a monitor layout change.
type windowState struct {
	X, Y          *int `json:",omitempty"`
	Width, Height int
	Maximized     bool `json:"isMaximized"`
}

func normalState(r application.Rect) windowState {
	return windowState{X: &r.X, Y: &r.Y, Width: r.Width, Height: r.Height}
}

func (w windowState) clamp(screens []*application.Screen) windowState {
	var target application.Rect
	best := 0
	for _, screen := range screens {
		if screen == nil {
			continue
		}
		a := screen.WorkArea
		if a.Width <= 0 || a.Height <= 0 {
			continue
		}
		if best == 0 && (target.Width == 0 || screen.IsPrimary) {
			target = a
		}
		if w.X == nil || w.Y == nil {
			continue
		}
		width := min(*w.X+w.Width, a.X+a.Width) - max(*w.X, a.X)
		height := min(*w.Y+w.Height, a.Y+a.Height) - max(*w.Y, a.Y)
		// Electron supplies the primary screen first. Wails enumeration may differ.
		area := width * height
		if width >= 100 && height >= 80 && (area > best || (area == best && screen.IsPrimary)) {
			best = area
			target = a
		}
	}
	w.Width = max(minWindowWidth, w.Width)
	w.Height = max(minWindowHeight, w.Height)
	if target.Width != 0 {
		w.Width = min(w.Width, target.Width)
		w.Height = min(w.Height, target.Height)
	}
	if best == 0 {
		w.X, w.Y = nil, nil
	} else {
		x := min(max(*w.X, target.X), target.X+target.Width-w.Width)
		y := min(max(*w.Y, target.Y), target.Y+target.Height-w.Height)
		w.X, w.Y = &x, &y
	}
	return w
}

// Only the launch window receives a writer. A secondary window never inherits
// ownership, even after the first one closes.
type windowGeometry struct {
	home          string
	mu            sync.Mutex
	latest        windowState
	timer         *time.Timer
	ready, closed bool
}

func launchGeometry(home string, primary bool) *windowGeometry {
	if !primary {
		return nil
	}
	return &windowGeometry{home: home}
}

func (g *windowGeometry) load(screens []*application.Screen) (windowState, bool) {
	var w windowState
	b, e := os.ReadFile(filepath.Join(g.home, "window.json"))
	if e != nil || json.Unmarshal(b, &w) != nil || w.Width <= 0 || w.Height <= 0 {
		return w, false
	}
	return w.clamp(screens), true
}

func (g *windowGeometry) flush(final bool) error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil
	}
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	g.closed = final
	if !g.ready || g.latest.Width <= 0 || g.latest.Height <= 0 {
		return nil
	}
	return save(g.home, "window.json", g.latest)
}

func (g *windowGeometry) capture(bounds application.Rect, maximized, transient bool) {
	if g == nil || transient {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ready || g.closed {
		return
	}
	if !maximized {
		if bounds.Width <= 0 || bounds.Height <= 0 {
			return
		}
		g.latest = normalState(bounds)
	}
	g.latest.Maximized = maximized
}

func (g *windowGeometry) schedule(report func(error)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ready || g.closed {
		return
	}
	if g.timer != nil {
		g.timer.Stop()
	}
	g.timer = time.AfterFunc(400*time.Millisecond, func() { report(g.flush(false)) })
}

func (g *windowGeometry) bind(s *shell, win *application.WebviewWindow) {
	report := func(err error) {
		if err != nil {
			win.Error("Save window position: %v", err)
		}
	}
	var once sync.Once
	// Windows has already applied geometry before showing. Other platforms
	// construct their launch window before the screen list is populated.
	shown := func(*application.WindowEvent) {
		once.Do(func() {
			if runtime.GOOS == "windows" {
				// Closing the launch console before the first window is visible
				// returns focus to the previous application on Windows.
				detachLaunchConsole()
				bounds := win.Bounds()
				g.mu.Lock()
				if g.latest.Width == 0 {
					g.latest = normalState(bounds)
				}
				g.ready = true
				g.mu.Unlock()
			} else {
				state, ok := g.load(s.app.Screen.GetAll())
				if ok {
					if state.X != nil && state.Y != nil {
						win.SetBounds(application.Rect{X: *state.X, Y: *state.Y, Width: state.Width, Height: state.Height})
					} else {
						win.SetSize(state.Width, state.Height)
						win.Center()
					}
				} else {
					state = normalState(win.Bounds())
				}
				if state.Maximized {
					win.Maximise()
				}
				g.mu.Lock()
				g.latest = state
				g.ready = true
				g.mu.Unlock()
			}
			if warning := s.host.preferenceWarning; warning != "" {
				dialog := s.app.Dialog.Warning().AttachToWindow(win).SetTitle("BySpace").SetMessage(warning)
				dialog.AddButton("OK").SetAsDefault()
				dialog.Show()
			}
		})
	}
	win.OnWindowEvent(events.Common.WindowShow, shown)
	win.OnWindowEvent(events.Common.WindowRuntimeReady, shown)
	capture := func() { g.capture(win.Bounds(), win.IsMaximised(), win.IsMinimised() || win.IsFullscreen()) }
	moved := func(*application.WindowEvent) { capture(); g.schedule(report) }
	changed := func(*application.WindowEvent) { capture(); report(g.flush(false)) }
	win.OnWindowEvent(events.Common.WindowDidMove, moved)
	win.OnWindowEvent(events.Common.WindowDidResize, moved)
	win.OnWindowEvent(events.Common.WindowMaximise, changed)
	win.OnWindowEvent(events.Common.WindowUnMaximise, changed)
	win.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) { capture(); report(g.flush(true)) })
}
