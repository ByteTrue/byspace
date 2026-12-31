//go:build windows || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestLocalWindowGeometryPrimaryTie(t *testing.T) {
	primary := &application.Screen{IsPrimary: true, WorkArea: application.Rect{Width: 1000, Height: 800}}
	left := &application.Screen{WorkArea: application.Rect{X: -1000, Width: 1000, Height: 800}}
	for _, screens := range [][]*application.Screen{{left, primary}, {primary, left}} {
		w := normalState(application.Rect{X: -300, Y: 50, Width: 600, Height: 400}).clamp(screens)
		if w.X == nil || *w.X != 0 {
			t.Error("expected primary in equal overlap")
		}
	}
}

func TestLocalWindowGeometryClamp(t *testing.T) {
	primary := &application.Screen{IsPrimary: true, WorkArea: application.Rect{Width: 1200, Height: 760}}
	left := &application.Screen{WorkArea: application.Rect{X: -1000, Y: 20, Width: 1000, Height: 700}}
	screens := []*application.Screen{left, primary}
	for _, tc := range []struct {
		name       string
		x, y, w, h int
		placed     bool
		want       application.Rect
	}{
		{"negative", -900, 40, 700, 600, true, application.Rect{X: -900, Y: 40, Width: 700, Height: 600}},
		{"largest overlap", -760, 40, 1200, 800, true, application.Rect{X: -1000, Y: 20, Width: 1000, Height: 700}},
		{"exact edge", 1100, 680, 900, 580, true, application.Rect{X: 300, Y: 180, Width: 900, Height: 580}},
		{"too narrow", 1101, 50, 900, 580, false, application.Rect{Width: 900, Height: 580}},
		{"too low", 300, 681, 900, 580, false, application.Rect{Width: 900, Height: 580}},
		{"disconnected", 9000, 100, 1800, 1080, false, application.Rect{Width: 1200, Height: 760}},
		{"minimum", 20, 20, 180, 120, true, application.Rect{X: 20, Y: 20, Width: 400, Height: 300}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := normalState(application.Rect{X: tc.x, Y: tc.y, Width: tc.w, Height: tc.h})
			s.Maximized = true
			got := s.clamp(screens)
			if !got.Maximized || got.Width != tc.want.Width || got.Height != tc.want.Height || (got.X != nil) != tc.placed || (got.Y != nil) != tc.placed || tc.placed && (*got.X != tc.want.X || *got.Y != tc.want.Y) {
				t.Fatal(got)
			}
		})
	}
	s := normalState(application.Rect{Width: 920, Height: 650, X: 100, Y: 200})
	if got := s.clamp([]*application.Screen{nil, {}}); got.X != nil || got.Y != nil || got.Width != 920 || got.Height != 650 {
		t.Fatal(got)
	}
	s.X = nil
	if got := s.clamp(screens); got.Y != nil {
		t.Fatal(got)
	}
}

func TestLocalWindowGeometryPersistence(t *testing.T) {
	for _, primaryFirst := range []bool{true, false} {
		dir := t.TempDir()
		screens := []*application.Screen{{IsPrimary: true, WorkArea: application.Rect{Width: 1920, Height: 1080}}}
		primary := launchGeometry(dir, true)
		second := launchGeometry(dir, false)
		if second != nil {
			t.Fatal("secondary owns geometry")
		}
		r := application.Rect{X: 140, Y: 100, Width: 960, Height: 640}
		if e := save(dir, "window.json", r); e != nil {
			t.Fatal(e)
		}
		initial, ok := primary.load(screens)
		if !ok || initial.Maximized || *initial.X != 140 {
			t.Fatal("legacy", initial)
		}
		primary.latest, primary.ready = initial, true
		r.X = 260
		r.Width = 1080
		primary.capture(r, false, false)
		persisted := make(chan error, 1)
		primary.schedule(func(e error) { persisted <- e })
		select {
		case e := <-persisted:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("debounce")
		}
		if state, ok := primary.load(screens); !ok || state.Width != 1080 || *state.X != 260 {
			t.Fatal("move not saved", state)
		}
		primary.capture(screens[0].WorkArea, true, false)
		primary.capture(application.Rect{X: -30000, Width: 400, Height: 300}, false, true)
		closeSecond := func() {
			second.capture(application.Rect{Width: 820, Height: 520}, false, false)
			if e := second.flush(true); e != nil {
				t.Fatal(e)
			}
		}
		if !primaryFirst {
			closeSecond()
		}
		if e := primary.flush(true); e != nil {
			t.Fatal(e)
		}
		if primaryFirst {
			closeSecond()
		}
		primary.capture(screens[0].WorkArea, false, false)
		if e := primary.flush(false); e != nil {
			t.Fatal(e)
		}
		next := launchGeometry(dir, true)
		restored, ok := next.load(screens)
		if !ok || !restored.Maximized || restored.Width != 1080 || restored.Height != 640 || *restored.X != 260 || *restored.Y != 100 {
			t.Fatal(restored)
		}
		next.ready = true
		next.capture(r, false, false)
		if e := next.flush(true); e != nil {
			t.Fatal(e)
		}
		if n, ok := next.load(screens); !ok || n.Maximized {
			t.Fatal("unmaximize", n)
		}
		if e := os.WriteFile(filepath.Join(dir, "window.json"), []byte("{"), 0600); e != nil {
			t.Fatal(e)
		}
		if _, ok = next.load(screens); ok {
			t.Fatal("invalid geometry used")
		}
	}
}
