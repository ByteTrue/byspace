package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/gorilla/websocket"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "__pty" {
		if terminal.Serve(os.Args[2]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// On Windows, TMP may contain the short profile name (RUNNER~1).
	// Git reports the long spelling, as do the workspace selection APIs.
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		tmp, err := filepath.EvalSymlinks(os.TempDir())
		if err != nil {
			panic(err)
		}
		for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
			if err := os.Setenv(key, tmp); err != nil {
				panic(err)
			}
		}
	}
	os.Exit(m.Run())
}

// Run the public session protocol over an isolated owner desktop pipe.
// The only provider in the fixture records which owned terminal it received.
func TestScriptExposure(t *testing.T) {
	home, root := privateProfileDir(t), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	if e := os.Chmod(home, 0700); e != nil {
		t.Fatal(e)
	}
	command := "echo ready; read input"
	if runtime.GOOS == "windows" {
		command = "echo ready & pause"
	}
	if e := os.WriteFile(filepath.Join(root, "byspace.json"), []byte(`{"scripts":{"web":{"command":"`+command+`","type":"service"}}}`), 0600); e != nil {
		t.Fatal(e)
	}
	review, e := ScriptGrant(home, root, "web", "review", "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = ScriptGrant(home, root, "web", "approve", str(review["revision"])); e != nil {
		t.Fatal(e)
	}
	a, e := openAccess(home)
	if e != nil {
		t.Fatal(e)
	}
	defer a.db.Close()
	a.peers = map[*peer]bool{}
	a.serverID = "fixture"
	a.restoreTerminals()
	closed := make(chan string, 2)
	a.serviceProvider = func(provider string, s ownedService) (string, func(), error) {
		if provider == "tailscale-funnel" {
			return "", nil, errors.New("fixture unavailable")
		}
		return "https://example.invalid", func() { closed <- s.terminalID }, nil
	}
	closeServer, e := a.listenDesktop()
	if e != nil {
		t.Fatal(e)
	}
	defer closeServer()
	connect := func() *websocket.Conn {
		c, e := DialDesktop(t.Context(), home, "fixture")
		if e != nil {
			t.Fatal(e)
		}
		c.SetReadDeadline(time.Now().Add(30 * time.Second))
		c.WriteJSON(result{"type": "hello", "protocolVersion": 1, "clientType": "cli", "clientId": "fixture"})
		var msg result
		if e = c.ReadJSON(&msg); e != nil {
			t.Fatal(e)
		}
		return c
	}
	c := connect()
	defer c.Close()
	other := connect()
	defer other.Close()
	call := func(c *websocket.Conn, r result) result {
		r["requestId"] = "fixture"
		if e := c.WriteJSON(result{"type": "session", "message": r}); e != nil {
			t.Fatal(e)
		}
		var msg result
		if e := c.ReadJSON(&msg); e != nil {
			t.Fatal(e)
		}
		return object(object(msg["message"])["payload"])
	}
	id := call(c, result{"type": "workspace.create.request", "source": result{"kind": "directory", "path": root}})["workspace"].(result)["id"]
	script := func(c *websocket.Conn, action, provider string) result {
		return call(c, result{"type": "workspace.script." + action + ".request", "workspaceId": id, "scriptName": "web", "providerId": provider})
	}
	if got := script(c, "tunnel.open", "cloudflared"); got["error"] == nil {
		t.Fatal(got)
	}
	launched := script(c, "start", "")
	if launched["error"] != nil {
		t.Fatal(launched)
	}
	defer script(other, "stop", "")
	term := str(object(launched["script"])["terminalId"])
	if term == "" {
		t.Fatal(launched)
	}
	if got := script(c, "tunnel.open", "tailscale-funnel"); !strings.Contains(str(got["error"]), "fixture unavailable") {
		t.Fatal(got)
	}
	open := script(c, "tunnel.open", "cloudflared")
	if object(object(open["script"])["tunnel"])["state"] != "ready" {
		t.Fatal(open)
	}
	t.Log(open)
	if got := script(other, "tunnel.close", ""); got["error"] == nil {
		t.Fatal(got)
	}
	if got := script(other, "list", ""); got["scripts"].([]any)[0].(result)["tunnel"] != nil {
		t.Fatal(got)
	}
	checkClosed := func() {
		select {
		case got := <-closed:
			if got != term {
				t.Fatal(got)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("provider not closed")
		}
	}
	if got := script(c, "tunnel.close", ""); got["error"] != nil {
		t.Fatal(got)
	}
	checkClosed()
	if got := script(c, "tunnel.open", "cloudflared"); got["error"] != nil {
		t.Fatal(got)
	}
	if _, e := ScriptGrant(home, root, "web", "revoke", ""); e != nil {
		t.Fatal(e)
	}
	checkClosed()
	if got := script(c, "tunnel.open", "cloudflared"); got["error"] == nil {
		t.Fatal(got)
	}
	if _, e := ScriptGrant(home, root, "web", "approve", str(review["revision"])); e != nil {
		t.Fatal(e)
	}
	if got := script(c, "tunnel.open", "cloudflared"); got["error"] != nil {
		t.Fatal(got)
	}
	c.Close()
	checkClosed()
	if got := script(other, "tunnel.open", "cloudflared"); got["error"] != nil {
		t.Fatal(got)
	}
	if got := script(other, "stop", ""); got["error"] != nil {
		t.Fatal(got)
	}
	checkClosed()
}
