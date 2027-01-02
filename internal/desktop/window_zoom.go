//go:build windows || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package desktop

import (
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Wails stores a native handle on each MenuItem. Do not share items between
// windows: recording a shortcut must only suspend the recorder's own menu.
type windowZoom struct {
	menu      *application.Menu
	items     []*application.MenuItem
	recording atomic.Bool
}

func bindWindowZoom(menu *application.Menu, emit func(string)) *windowZoom {
	z := &windowZoom{menu: menu}
	for role, action := range map[application.Role]string{application.ZoomIn: "ZoomIn", application.ZoomOut: "ZoomOut", application.ResetZoom: "ZoomReset"} {
		if item := menu.FindByRole(role); item != nil {
			z.items = append(z.items, item)
			item.OnClick(func(*application.Context) {
				if !z.recording.Load() {
					emit(action)
				}
			})
		}
	}
	return z
}

// Called on the application thread. A queued click can outlive SetEnabled.
func (z *windowZoom) capture(enabled bool) {
	z.recording.Store(enabled)
	for _, item := range z.items {
		item.SetEnabled(!enabled)
	}
}
