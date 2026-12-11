//go:build (!darwin || !cgo) && !windows

package tray

import "sync"

// This build has no tray to show: a machine without a desktop runs the same daemon with nothing
// to click. The platform tray functions stay so the tray host compiles everywhere; Available
// reports false, so nothing calls them.

var (
	otherTrayMu       sync.Mutex
	otherTrayStopChan chan struct{}
)

func trayAvailable() bool { return false }

func platformTrayLocale() string { return "en" }

func runPlatformTray(_ trayViewState, _ trayCallbacks) error {
	otherTrayMu.Lock()
	otherTrayStopChan = make(chan struct{})
	stopCh := otherTrayStopChan
	otherTrayMu.Unlock()

	<-stopCh
	return nil
}

func updatePlatformTray(_ trayViewState) {}

func stopPlatformTray() {
	otherTrayMu.Lock()
	ch := otherTrayStopChan
	otherTrayStopChan = nil
	otherTrayMu.Unlock()
	if ch != nil {
		close(ch)
	}
}
