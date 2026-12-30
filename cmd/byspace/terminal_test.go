package main_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/gorilla/websocket"
)

func TestTerminalWorkspaceRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("isolated POSIX shell fixture")
	}
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	r := record{"type": "create_terminal_request", "workspaceId": w["id"], "cwd": t.TempDir(), "terminalId": "first", "command": "/bin/sh"}
	if got := rpc(t, c, r, "create_terminal_response"); got["error"] == nil {
		t.Fatal(got)
	}
	r["cwd"] = root
	created := rpc(t, c, r, "create_terminal_response")
	if created["error"] != nil || created["terminal"].(record)["cwd"] != root {
		t.Fatal(created)
	}
	if got := rpc(t, c, r, "create_terminal_response"); got["error"] != "terminal_id_in_use" {
		t.Fatal(got)
	}
	addr = f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	got := rpc(t, c, record{"type": "list_terminals_request", "workspaceId": w["id"]}, "list_terminals_response")
	if len(got["terminals"].([]any)) != 1 || got["terminals"].([]any)[0].(record)["id"] != "first" {
		t.Fatal(got)
	}
	if got := rpc(t, c, record{"type": "kill_terminal_request", "terminalId": "first"}, "kill_terminal_response"); got["success"] != true {
		t.Fatal(got)
	}
}

func TestTerminalTwoDevices(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX stty")
	}
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, owner, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	created := rpc(t, owner, record{"type": "create_terminal_request", "workspaceId": w["id"], "cwd": root, "terminalId": "first", "command": "/bin/sh"}, "create_terminal_response")
	if created["error"] != nil {
		t.Fatal(created)
	}
	defer func() {
		c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		rpc(t, c, record{"type": "kill_terminal_request", "terminalId": "first"}, "kill_terminal_response")
	}()
	attach := func(c *websocket.Conn) byte {
		s := rpc(t, c, record{"type": "subscribe_terminal_request", "terminalId": "first", "restore": record{"mode": "full-snapshot"}}, "subscribe_terminal_response")
		return byte(s["slot"].(float64))
	}
	write := func(c *websocket.Conn, op, slot byte, b string) {
		if err := c.WriteMessage(2, append([]byte{op, slot}, b...)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(c *websocket.Conn, op, slot byte, until string) string {
		var b string
		for {
			k, data, err := c.ReadMessage()
			if err != nil || k != 2 || len(data) < 2 || data[0] != op || data[1] != slot {
				t.Fatalf("%v: %q %q", err, data, b)
			}
			b += string(data[2:])
			if strings.Contains(b, until) {
				return b
			}
		}
	}
	send(t, owner, record{"type": "session", "message": record{"type": "terminal_input", "terminalId": "first", "message": record{"type": "input", "data": "echo EARLY\r"}}})
	x := attach(owner)
	read(owner, 5, x, "")
	write(owner, 3, x, `{"intent":"claim","rows":31,"cols":92}`)
	start := time.Now()
	write(owner, 2, x, "echo 你好; /bin/stty size\r")
	if b := read(owner, 1, x, "31 92"); !strings.Contains(b, "你好") || strings.Contains(b, "EARLY") {
		t.Fatal(b)
	}
	t.Log("input to stty output", time.Since(start))
	other, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	y := attach(other)
	if b := read(other, 5, y, ""); !strings.Contains(b, "你好") || strings.Contains(b, "EARLY") {
		t.Fatal(b)
	}
	write(other, 3, y, `{"intent":"update","rows":10,"cols":20}`)
	write(other, 2, y, "/bin/stty size\r")
	read(other, 1, y, "31 92")
	write(other, 3, y, `{"intent":"claim","rows":12,"cols":35}`)
	write(other, 2, y, "/bin/stty size\r")
	read(owner, 1, x, "12 35")
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["sessionPermissions"] = []string{"workspace.read"}
	h["invite"] = f.ok("access", "invite", "--add-device", "owner")["token"]
	guest := socket(t, addr, "")
	info(t, sendProof(t, guest, h, key, false))
	z := attach(guest)
	read(guest, 5, z, "")
	write(guest, 2, z, "echo FORBIDDEN\r")
	write(guest, 3, z, `{"intent":"claim","rows":11,"cols":11}`)
	rpc(t, guest, record{"type": "list_terminals_request"}, "list_terminals_response")
	write(other, 2, y, "/bin/stty size\r")
	if b := read(guest, 1, z, "12 35"); strings.Contains(b, "FORBIDDEN") {
		t.Fatal(b)
	}
}

func TestTerminalCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("isolated POSIX shell")
	}
	f, addr := startPrivate(t)
	root := t.TempDir()
	f.ok("daemon", "config", "set", "daemon.terminalProfiles", `[{"id":"shell","name":"Local","command":"/bin/sh","args":["{{{prompt}}}"]}]`)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	sub := rpc(t, c, record{"type": "subscribe_terminals_request", "cwd": root}, "terminals_changed")
	info := f.ok("terminal", "create", "--cwd", root, "--profile", "shell")
	id := info["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	changed := receive(t, c)["message"].(record)["payload"].(record)
	if changed["subscriptionId"] != sub["subscriptionId"] || changed["terminals"].([]any)[0].(record)["name"] != "Local" {
		t.Fatal(changed)
	}
	f.ok("terminal", "send-keys", id, "pwd", "Enter")
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := f.ok("terminal", "capture", id)
		if strings.Contains(fmt.Sprint(got["lines"]), root) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got)
		}
	}
	f.ok("restart")
	if got := f.ok("terminal", "ls", "--workspace", info["workspaceId"].(string)); len(got["terminals"].([]any)) != 1 {
		t.Fatal(got)
	}
	if got := f.ok("terminal", "capture", "Local"); !strings.Contains(fmt.Sprint(got["lines"]), root) {
		t.Fatal(got)
	}
	f.ok("daemon", "config", "set", "daemon.terminalProfiles", "[]")
	f.fails("TERMINAL_PROFILE_NOT_FOUND", "terminal", "create", "--cwd", root, "--profile", "codex")
	f.ok("terminal", "kill", id)
}

func TestTerminalOwnershipOnArchive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f, addr := startPrivate(t)
	root := t.TempDir()
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	ids := []string{}
	for _, name := range []string{"alpha", "beta"} {
		w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}, "title": name}, "workspace.create.response")["workspace"].(record)
		id := w["id"].(string)
		ids = append(ids, id)
		f.ok("terminal", "create", "--workspace", id, "--name", name)
		defer f.cmd("terminal", "kill", name).Run()
	}
	first := f.ok("terminal", "ls", "--workspace", ids[0])["terminals"].([]any)[0].(record)
	if r := rpc(t, c, record{"type": "terminal.rename.request", "terminalId": first["id"], "title": "  Testing  "}, "terminal.rename.response"); r["success"] != true {
		t.Fatal(r)
	}
	addr = f.ok("restart")["listen"].(string)
	c, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if got := f.ok("terminal", "ls", "--workspace", ids[0])["terminals"].([]any)[0].(record); got["title"] != "Testing" {
		t.Fatal(got)
	}
	if r := rpc(t, c, record{"type": "archive_workspace_request", "workspaceId": ids[0], "force": true}, "archive_workspace_response"); r["error"] != nil {
		t.Fatal(r)
	}
	list := f.ok("terminal", "ls", "--all")["terminals"].([]any)
	if len(list) != 1 || list[0].(record)["workspaceId"] != ids[1] {
		t.Fatal(list)
	}
}

func TestTerminalSlowObserverAndExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f, addr := startPrivate(t)
	root := t.TempDir()
	id := f.ok("terminal", "create", "--cwd", root)["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	attach := func() *websocket.Conn {
		c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		s := rpc(t, c, record{"type": "subscribe_terminal_request", "terminalId": id, "restore": record{"mode": "live"}}, "subscribe_terminal_response")
		if s["error"] != nil {
			t.Fatal(s)
		}
		return c
	}
	slow := attach()
	defer slow.Close()
	active := attach()
	// The silent observer never reads. The foreground device must still
	// receive its own marker, and final output before terminal_stream_exit.
	if err := active.WriteMessage(2, append([]byte{2, 0}, []byte("/usr/bin/head -c 5242880 /dev/zero; echo DRAINED\r")...)); err != nil {
		t.Fatal(err)
	}
	count := 0
	for {
		k, b, err := active.ReadMessage()
		if err != nil || k != 2 || len(b) < 2 {
			t.Fatalf("lost active client after %d bytes (%d, %v)", count, k, err)
		}
		count += bytes.Count(b[2:], []byte{0})
		if count >= 5242880 && bytes.Contains(b[2:], []byte("DRAINED")) {
			break
		}
	}
	t.Logf("active device received %d payload bytes alongside stalled observer", count)
	if err := active.WriteMessage(2, append([]byte{2, 0}, []byte("echo finished; exit 7\r")...)); err != nil {
		t.Fatal(err)
	}
	var tail string
	for {
		k, b, err := active.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if k == 1 {
			if !strings.Contains(string(b), "terminal_stream_exit") || !strings.Contains(tail, "\r\nfinished\r\n") {
				t.Fatalf("exit %s after %q", b, tail)
			}
			break
		}
		tail += string(b[2:])
	}
}

func TestTerminalCrashRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f, _ := startPrivate(t)
	root := t.TempDir()
	id := f.ok("terminal", "create", "--cwd", root)["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	f.ok("terminal", "send-keys", id, "marker=survived_crash", "Enter")
	before := f.ok("status")
	proc, err := os.FindProcess(int(before["workerPid"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if err = proc.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		time.Sleep(90 * time.Millisecond)
		var next record
		if b, err := f.cmd("status").Output(); err == nil && json.Unmarshal(b, &next) == nil && next["pid"] == before["pid"] && next["workerPid"] != nil && next["workerPid"] != before["workerPid"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("daemon worker did not recover")
		}
	}
	f.ok("terminal", "send-keys", id, "echo $marker", "Enter")
	for {
		got := f.ok("terminal", "capture", id)
		if strings.Count(fmt.Sprint(got["lines"]), "survived_crash") >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got)
		}
	}
}

// Only session essentials belong in the PTY, never arbitrary daemon settings.
func TestTerminalPrivateEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	f := isolated(t)
	f.env = append(f.env, "TEST_DAEMON_ONLY=synthetic-marker")
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("start")
	defer f.cmd("stop").Run()
	id := f.ok("terminal", "create", "--cwd", t.TempDir())["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	f.ok("terminal", "send-keys", id, "echo value=$TEST_DAEMON_ONLY:$TERM", "Enter")
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := fmt.Sprint(f.ok("terminal", "capture", id)["lines"])
		if strings.Contains(got, "synthetic-marker") {
			t.Fatal("private daemon environment exposed")
		}
		if strings.Contains(got, "value=:xterm-256color") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got)
		}
	}
}

func TestTerminalDesktopLifecycle(t *testing.T) {
	f, _ := startPrivate(t)
	status := f.ok("status")
	c, err := daemon.DialDesktop(t.Context(), f.home, status["serverId"].(string))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	send(t, c, hello())
	receive(t, c)
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	list := rpc(t, c, record{"type": "list_terminals_request", "workspaceId": w["id"], "cwd": root}, "list_terminals_response")
	if list["cwd"] != root || len(list["terminals"].([]any)) != 0 {
		t.Fatal(list)
	}
	created := rpc(t, c, record{"type": "create_terminal_request", "workspaceId": w["id"], "cwd": root}, "create_terminal_response")
	if created["error"] != nil {
		t.Fatal(created)
	}
	id := created["terminal"].(record)["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	if err = daemon.StopInstance(t.Context(), f.home, int(status["pid"].(float64)), status["startedAt"].(string)); err != nil {
		t.Fatal(err)
	}
	f.ok("start")
	after := f.ok("terminal", "ls", "--all")["terminals"].([]any)
	if (len(after) == 0) != (runtime.GOOS == "windows") {
		t.Fatal(after)
	}
}

func TestTerminalSharedWorktree(t *testing.T) {
	f := newWorktreeFixture(t)
	first := f.create(record{"kind": "worktree", "cwd": f.root, "worktreeSlug": "shared"})
	path := first["workspaceDirectory"].(string)
	second := f.create(record{"kind": "directory", "path": path})
	for _, w := range []record{first, second} {
		id := f.ok("terminal", "create", "--workspace", w["id"].(string))["id"].(string)
		defer f.cmd("terminal", "kill", id).Run()
	}
	res := rpc(t, f.c, record{"type": "paseo_worktree_archive_request", "workspaceId": second["id"]}, "paseo_worktree_archive_response")
	list := f.ok("terminal", "ls", "--all")["terminals"].([]any)
	if res["success"] != true || res["removedDirectory"] != false || len(list) != 1 || list[0].(record)["workspaceId"] != first["id"] {
		t.Fatal(res, list)
	}
	res = rpc(t, f.c, record{"type": "paseo_worktree_archive_request", "worktreePath": path, "scope": "worktree"}, "paseo_worktree_archive_response")
	if res["success"] != true || res["removedDirectory"] != true || len(f.ok("terminal", "ls", "--all")["terminals"].([]any)) != 0 {
		t.Fatal(res)
	}
}
