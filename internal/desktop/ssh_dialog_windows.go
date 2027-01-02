package desktop

import (
	"context"
	"runtime"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

// A Wails MessageDialog cannot be dismissed when a pending connection expires.
// Keep this modal on its own thread so cancellation can identify our dialog
// by both owner and thread, even with simultaneous prompts in other windows.
func (s *shell) confirmSSH(ctx context.Context, win application.Window, endpoint string, t *promptText) bool {
	var owner uintptr
	application.InvokeSync(func() { owner = uintptr(win.NativeWindow()) })
	if owner == 0 || ctx.Err() != nil {
		return false
	}
	title, _ := windows.UTF16PtrFromString("BySpace SSH")
	message, err := windows.UTF16PtrFromString(t.connect + "?\n\n" + endpoint)
	if err != nil {
		return false
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread := windows.GetCurrentThreadId()
	done := make(chan struct{})
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		user := windows.NewLazySystemDLL("user32.dll")
		popup := user.NewProc("GetWindow")
		closeDialog := user.NewProc("PostMessageW")
		const gwEnabledPopup, wmClose = 6, 0x10
		// Cancellation may race the creation of the native dialog.
		for {
			hwnd, _, _ := popup.Call(owner, gwEnabledPopup)
			if hwnd != 0 && hwnd != owner {
				tid, _ := windows.GetWindowThreadProcessId(windows.HWND(hwnd), nil)
				if tid == thread {
					closeDialog.Call(hwnd, wmClose, 0, 0)
					return
				}
			}
			select {
			case <-done:
				return
			case <-time.After(25 * time.Millisecond):
			}
		}
	})
	answer, err := windows.MessageBox(windows.HWND(owner), message, title, windows.MB_OKCANCEL|windows.MB_DEFBUTTON2)
	close(done)
	if !stop() {
		<-stopped
	}
	_, alive := s.windows.Load(win.ID())
	const idOK = 1
	return alive && err == nil && answer == idOK && ctx.Err() == nil
}
