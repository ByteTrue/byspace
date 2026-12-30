//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package desktop

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"testing"
)

func TestNativeWebKitBeforeWindowReady(t *testing.T) {
	var win *application.WebviewWindow
	b := newBrowser(win)
	if b == nil {
		t.Fatal("native WebKit surface missing")
	}
	if err := b.Open(t.Context(), t.TempDir(), 1); err == nil {
		t.Fatal("opened without native parent")
	}
}
