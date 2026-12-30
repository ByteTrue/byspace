package desktop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestBrowserProfiles(t *testing.T) {
	home := t.TempDir()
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
	h, _ := desktop.New(t.TempDir())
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
