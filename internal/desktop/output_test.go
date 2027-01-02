package desktop_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"runtime"
	"testing"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestDesktopOutputOwnedByOpenWindows(t *testing.T) {
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	var badges []int64
	var changes []string
	var fail, preMuted bool
	h.SetBadge = func(count int64) error { badges = append(badges, count); return nil }
	h.MuteIfUnmuted = func() (func() error, error) {
		if fail {
			return nil, errors.New("unavailable")
		}
		if preMuted {
			return nil, nil
		}
		changes = append(changes, "mute")
		return func() error { changes = append(changes, "restore"); return nil }, nil
	}
	a, b := h.Window(nil), h.Window(nil)
	const app = "wails://localhost/"
	call := func(w *desktop.Window, command, args string) {
		t.Helper()
		if _, err := w.Invoke(t.Context(), app, app, command, json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
	}
	for _, data := range []string{`{"count":7}`, `{"count":-1}`, `{"count":1.5}`, `{"count":9007199254740992}`, `{}`} {
		call(a, "setBadgeCount", data)
	}
	const mute = "set_output_mute_desired"
	const on = `{"muted":true,"windowId":999}`
	call(a, mute, `{"muted":"true"}`)
	if _, err := a.Invoke(t.Context(), "https://guest.invalid", app, mute, json.RawMessage(on)); err == nil || len(changes) > 0 {
		t.Fatal("untrusted mute")
	}
	call(a, mute, on)
	call(a, mute, on)
	call(b, mute, on)
	a.Close()
	call(a, mute, on)
	if runtime.GOOS == "windows" {
		if len(badges)+len(changes) != 0 {
			t.Fatal(badges, changes)
		}
		return
	}
	if !reflect.DeepEqual(badges, []int64{7, 0, 0, 0, 0}) || !reflect.DeepEqual(changes, []string{"mute"}) {
		t.Fatal(badges, changes)
	}
	call(b, mute, `{"muted":false}`)
	if !reflect.DeepEqual(changes, []string{"mute", "restore"}) {
		t.Fatal(changes)
	}
	preMuted = true
	call(b, mute, on)
	call(b, mute, `{"muted":false}`)
	preMuted = false
	fail = true
	call(b, mute, on)
	fail = false
	call(b, mute, on)
	b.Close()
	if !reflect.DeepEqual(changes, []string{"mute", "restore", "mute", "restore"}) {
		t.Fatal(changes)
	}
}
