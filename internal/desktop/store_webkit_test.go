//go:build desktop && cgo && ((linux && amd64) || (darwin && arm64))

package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebKitStoreReopenAndClear(t *testing.T) {
	home := t.TempDir()
	h, err := New(home)
	if err != nil {
		t.Fatal(err)
	}
	root := h.profileRoot("default")
	dir := filepath.Join(root, strings.Repeat("a", 64))
	other := filepath.Join(root, strings.Repeat("b", 64))
	for _, d := range []string{dir, other} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	id, err := webKitStoreID(dir)
	if err != nil || len(id) != 36 {
		t.Fatal(id, err)
	}
	peer, err := webKitStoreID(other)
	if err != nil || peer == id {
		t.Fatal(peer, err)
	}
	reopened, err := New(home)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := webKitStoreID(dir); err != nil || got != id {
		t.Fatal("lost partition", got, err)
	}
	w := reopened.Window(nil)
	defer w.Close()
	const app = "wails://localhost/"
	clear := func() error {
		_, err := w.Invoke(t.Context(), app, app, "browser.clearProfile", json.RawMessage(`{}`))
		return err
	}
	reopened.clearNativeStore = func(string) error { return errors.New("still active") }
	if err := clear(); err == nil {
		t.Fatal("reported success while native store still active")
	}
	if got, err := webKitStoreID(dir); err != nil || got != id {
		t.Fatal("lost retry identity", got, err)
	}
	cleared := map[string]bool{}
	reopened.clearNativeStore = func(name string) error { cleared[name] = true; return nil }
	if err := clear(); err != nil || len(cleared) != 2 || !cleared[id] || !cleared[peer] {
		t.Fatal(cleared, err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if got, err := webKitStoreID(dir); err != nil || got == id {
		t.Fatal("reused cleared store", got, err)
	}
}
