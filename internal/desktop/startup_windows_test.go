package desktop

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestStandaloneDesktopConsole(t *testing.T) {
	for _, tc := range []struct {
		count uintptr
		first uint32
		want  bool
	}{{0, 0, false}, {1, 77, true}, {1, 88, false}, {2, 77, false}, {3, 88, false}} {
		if standaloneConsole(tc.count, tc.first, 77) != tc.want {
			t.Fatal(tc)
		}
	}
}

func TestWindowsPasteMenu(t *testing.T) {
	m := (&shell{}).desktopMenu()
	defer m.Destroy()
	paste := m.FindByRole(application.Paste)
	if paste == nil || paste.GetAccelerator() != "" || paste.Label() != "Paste\tCtrl+V" {
		t.Fatal("keep Paste in the Edit menu but let WebView2 handle Ctrl+V once")
	}
}

func TestLocalWindowZoomMenu(t *testing.T) {
	m := (&shell{}).desktopMenu()
	for _, role := range []application.Role{application.ZoomIn, application.ZoomOut, application.ResetZoom} {
		item := m.FindByRole(role)
		if item == nil || item.GetAccelerator() != "" {
			t.Errorf("role %v intercepts recording", role)
		}
	}
	if m.FindByRole(application.Reload).GetAccelerator() == "" || m.FindByRole(application.CloseWindow).GetAccelerator() != "" {
		t.Fatal("other bindings changed")
	}
}

type launchFixture struct {
	application.Window
	sequence string
}

func (f *launchFixture) Run()                         { f.sequence += "run" }
func (f *launchFixture) Maximise() application.Window { f.sequence += "/maximize"; return f }
func (f *launchFixture) Show() application.Window     { f.sequence += "/show"; return f }

func TestLocalWindowStartup(t *testing.T) {
	home := t.TempDir()
	s := &shell{host: &Host{home: home}}
	screens := []*application.Screen{{IsPrimary: true, WorkArea: application.Rect{Width: 1600, Height: 900}}}
	state := normalState(application.Rect{X: 200, Y: 110, Width: 980, Height: 620})
	for _, maximized := range []bool{false, true} {
		state.Maximized = maximized
		if err := save(home, "window.json", state); err != nil {
			t.Fatal(err)
		}
		g := launchGeometry(home, true)
		opt := s.startupOptions(g, screens, false)
		win := &launchFixture{}
		runLaunchWindow(win, opt.Hidden)
		want := "run"
		if maximized {
			want += "/maximize/show"
		}
		if win.sequence != want {
			t.Errorf("got %s want %s", win.sequence, want)
		}
		if opt.InitialPosition != application.WindowXY || opt.Width != 980 || opt.Height != 620 || opt.X != 200 || opt.Y != 110 || opt.Hidden != maximized || g.latest.Maximized != maximized || g.ready {
			t.Errorf("startup bounds %d,%d %dx%d hidden=%v", opt.X, opt.Y, opt.Width, opt.Height, opt.Hidden)
		}
	}
	if opt := s.startupOptions(nil, screens, false); opt.Width != 1200 || opt.Height != 800 || opt.Hidden {
		t.Fatal("secondary inherited geometry")
	}
	if opt := s.startupOptions(launchGeometry(home, true), nil, false); opt.InitialPosition != application.WindowCentered || opt.Hidden {
		t.Fatal("no screens")
	}
}

type chromeFixture struct {
	application.Window
	background application.RGBA
}

func (f *chromeFixture) SetBackgroundColour(c application.RGBA) application.Window {
	f.background = c
	return f
}

func TestLocalWindowStartupColor(t *testing.T) {
	home := t.TempDir()
	s := &shell{host: &Host{home: home}}
	win := &chromeFixture{}
	update := func(data string) {
		t.Helper()
		if _, err := s.invoke(win, nil, nil, "updateChrome", []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	update(`{"appearance":"dark","backgroundColor":"#abcdef","trafficLightOffsetY":-4}`)
	want := application.NewRGB(171, 205, 239)
	restarted := &Host{home: home}
	if win.background != want || restarted.startupColor(false) != want {
		t.Fatal("update not restored")
	}
	update(`{"appearance":"light","backgroundColor":"#broken"}`)
	if restarted.startupColor(false) != want {
		t.Fatal("invalid update replaced preference")
	}
	s.host.preferenceWarning = "read-only fixture"
	update(`{"appearance":"light","backgroundColor":"#ffffff"}`)
	if restarted.startupColor(false) != want {
		t.Fatal("read-only cache changed")
	}
	for _, c := range []struct {
		appearance string
		dark       bool
		color      application.RGBA
	}{
		{"dark", false, application.NewRGB(17, 34, 51)}, {"light", true, application.NewRGB(17, 34, 51)}, {"system", true, application.NewRGB(1, 2, 3)}, {"system", false, application.NewRGB(4, 5, 6)}, {"unknown", true, application.NewRGB(0, 0, 0)},
	} {
		if err := save(home, "window-chrome.json", fields{"version": 1, "appearance": c.appearance, "backgroundColor": "#112233", "darkBackgroundColor": "#010203", "lightBackgroundColor": "#040506"}); err != nil {
			t.Fatal(err)
		}
		opt := s.startupOptions(nil, nil, c.dark)
		if opt.BackgroundColour != c.color {
			t.Errorf("%s dark=%v got %+v", c.appearance, c.dark, opt.BackgroundColour)
		}
	}
}

func TestLocalWindowZoomCapture(t *testing.T) {
	s := &shell{}
	a := bindWindowZoom(s.desktopMenu(), func(string) { t.Error("unexpected zoom") })
	b := bindWindowZoom(s.desktopMenu(), func(string) { t.Error("unexpected zoom") })
	defer a.menu.Destroy()
	defer b.menu.Destroy()
	for _, enabled := range []bool{true, true, false, true, false} {
		a.capture(enabled)
		for _, role := range []application.Role{application.ZoomIn, application.ZoomOut, application.ResetZoom} {
			if a.menu.FindByRole(role).Enabled() == enabled || !b.menu.FindByRole(role).Enabled() {
				t.Fatalf("recording=%t role=%v", enabled, role)
			}
		}
		if !a.menu.FindByRole(application.Reload).Enabled() {
			t.Fatal("unrelated menu disabled")
		}
	}
}
