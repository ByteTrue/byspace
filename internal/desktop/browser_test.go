package desktop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestBrowserProfiles(t *testing.T) {
	home := desktop.TempHome(t)
	invoke := func(cmd, args string) string {
		h, e := desktop.New(home)
		if e != nil {
			t.Fatal(e)
		}
		w := h.Window(func(any) {})
		defer w.Close()
		const app = "http://wails.localhost/"
		out, e := w.Invoke(t.Context(), app, app, "browser."+cmd, json.RawMessage(args))
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(out)
		return string(b)
	}
	if got := invoke("createProfile", `{"name":"Demo","color":"sky"}`); got != `{"ok":true,"profile":{"color":"sky","name":"Demo","slug":"demo"}}` {
		t.Fatal(got)
	}
	if got := invoke("createProfile", `{"name":"Demo"}`); got != `{"code":"duplicate","ok":false}` {
		t.Fatal(got)
	}
	invoke("renameProfile", `{"slug":"demo","name":"Test","color":"red"}`)
	if got := invoke("listProfiles", "{}"); got != `[{"color":"red","name":"Test","slug":"demo"}]` {
		t.Fatal(got)
	}
	if got := invoke("removeProfile", `{"slug":"default"}`); got != `{"code":"reserved","ok":false}` {
		t.Fatal(got)
	}
	invoke("removeProfile", `{"slug":"demo"}`)
	if got := invoke("listProfiles", "{}"); got != "[]" {
		t.Fatal(got)
	}
}

type surface struct {
	dir      string
	commands []string
}

func (s *surface) Open(ctx context.Context, dir string, id int) error { s.dir = dir; return nil }
func (s *surface) Do(ctx context.Context, id int, cmd string, in desktop.GuestAction) (string, error) {
	s.commands = append(s.commands, cmd)
	return "", nil
}
func TestWorkspaceGuest(t *testing.T) {
	h, _ := desktop.New(desktop.TempHome(t))
	const app = "http://wails.localhost/"
	var paths []string
	for _, workspace := range []string{"first", "second", "first"} {
		w := h.Window(func(any) {})
		s := &surface{}
		w.Browser = s
		w.ConfirmBrowser = func(message string) bool { return true }
		call := func(cmd, extra string, ok bool) {
			_, err := w.Invoke(t.Context(), app, app, "guest."+cmd, json.RawMessage(`{"webContentsId":1,"serverId":"host","workspaceId":"`+workspace+`","browserId":"tab"`+extra+`}`))
			if (err == nil) != ok {
				t.Fatalf("%s %s: %v", cmd, extra, err)
			}
		}
		call("attach", `,"partition":"persist:byspace-browser"`, true)
		paths = append(paths, s.dir)
		call("navigate", `,"url":"http://127.0.0.1:3456/"`, false)
		call("bounds", `,"right":400,"bottom":300`, true)
		for _, raw := range []string{"file:///x", "http://wails.localhost/", "http://example.org/", "http://user@127.0.0.1:3456/"} {
			call("navigate", `,"url":"`+raw+`"`, false)
		}
		call("navigate", `,"url":"http://127.0.0.1:3456/"`, true)
		call("executeScript", "", false)
		call("bounds", "", true)
		call("capture", "", false)
		w.Close()
		if strings.Join(s.commands, ",") != "bounds,navigate,bounds,close" {
			t.Fatal(s.commands)
		}
	}
	if paths[0] == paths[1] || paths[0] != paths[2] {
		t.Fatal(paths)
	}
}

func TestWebKitWorkspaceRequiresSeparateGuestAndConsent(t *testing.T) {
	h, err := desktop.New(desktop.TempHome(t))
	if err != nil {
		t.Fatal(err)
	}
	w := h.Window(func(any) {})
	defer w.Close()
	const app = "wails://localhost/"
	for _, pair := range [][2]string{{"http://127.0.0.1:54321", app}, {app, "http://wails.localhost/"}, {app, ""}, {app, "wails://user@localhost/"}} {
		if _, err := w.Invoke(t.Context(), pair[0], pair[1], "desktop_update_diagnostics", nil); err == nil {
			t.Fatal("unexpected bridge", pair)
		}
	}
	s := &surface{}
	w.Browser = s
	call := func(cmd, args string) error {
		_, err := w.Invoke(t.Context(), app, app, "guest."+cmd, json.RawMessage(args))
		return err
	}
	if err := call("attach", `{"webContentsId":7,"serverId":"h","workspaceId":"a","browserId":"b","partition":"persist:byspace-browser"}`); err != nil {
		t.Fatal(err)
	}
	if err := call("bounds", `{"webContentsId":7,"right":300,"bottom":200}`); err != nil {
		t.Fatal(err)
	}
	w.ConfirmBrowser = func(string) bool { return false }
	if err := call("navigate", `{"webContentsId":7,"url":"http://127.0.0.1:54321/"}`); err == nil || len(s.commands) != 1 {
		t.Fatal("refusal did not stop native navigation")
	}
}
