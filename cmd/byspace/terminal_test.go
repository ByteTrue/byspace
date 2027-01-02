package main_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/gorilla/websocket"
)

func TestTerminalWorkspaceRestart(t *testing.T) {
	f, addr := startPrivate(t)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	r := record{"type": "create_terminal_request", "workspaceId": w["id"], "cwd": t.TempDir(), "terminalId": "first"}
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
	shell, greeting, size := "/bin/sh", "echo 你好; /bin/stty size\r", "/bin/stty size\r"
	if runtime.GOOS == "windows" {
		shell = filepath.Join(t.TempDir(), "size.exe")
		if b, err := exec.Command("go", "build", "-o", shell, "./testdata/terminal-size").CombinedOutput(); err != nil {
			t.Fatalf("build terminal size probe: %v: %s", err, b)
		}
		greeting, size = "你好\r", "size\r"
	}
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	root := t.TempDir()
	w := rpc(t, owner, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	created := rpc(t, owner, record{"type": "create_terminal_request", "workspaceId": w["id"], "cwd": root, "terminalId": "first", "command": shell}, "create_terminal_response")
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
	write(owner, 2, x, greeting)
	if b := read(owner, 1, x, "31 92"); !strings.Contains(b, "你好") || strings.Contains(b, "EARLY") {
		t.Fatal(b)
	}
	t.Log("input to size output", time.Since(start))
	other, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	y := attach(other)
	if b := read(other, 5, y, ""); !strings.Contains(b, "你好") || strings.Contains(b, "EARLY") {
		t.Fatal(b)
	}
	write(other, 3, y, `{"intent":"update","rows":10,"cols":20}`)
	write(other, 2, y, size)
	read(other, 1, y, "31 92")
	write(other, 3, y, `{"intent":"claim","rows":12,"cols":35}`)
	write(other, 2, y, size)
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
	write(other, 2, y, size)
	if b := read(guest, 1, z, "12 35"); strings.Contains(b, "FORBIDDEN") {
		t.Fatal(b)
	}
}

func TestTerminalCLI(t *testing.T) {
	f, addr := startPrivate(t)
	root := t.TempDir()
	profiles := `[{"id":"shell","name":"Local","command":"/bin/sh","args":["{{{prompt}}}"]}]`
	pwd := "pwd"
	if runtime.GOOS == "windows" {
		profiles = `[{"id":"shell","name":"Local","command":"cmd.exe","args":["/d","/k","{{{prompt}}}"]}]`
		pwd = "cd"
	}
	f.ok("daemon", "config", "set", "daemon.terminalProfiles", profiles)
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	sub := rpc(t, c, record{"type": "subscribe_terminals_request", "cwd": root}, "terminals_changed")
	info := f.ok("terminal", "create", "--cwd", root, "--profile", "shell")
	id := info["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	changed := receive(t, c)["message"].(record)["payload"].(record)
	if changed["subscriptionId"] != sub["subscriptionId"] || changed["terminals"].([]any)[0].(record)["name"] != "Local" {
		t.Fatal(changed)
	}
	f.ok("terminal", "send-keys", id, pwd, "Enter")
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := f.ok("terminal", "capture", id)
		if slices.Contains(got["lines"].([]any), any(root)) {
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
	f, addr := startPrivate(t)
	root := t.TempDir()
	const payload = 5 << 20
	// Keep both markers out of the echoed command. ConPTY may also insert
	// window title updates between the CR and LF of the final line.
	burst := fmt.Sprintf("/usr/bin/head -c %d /dev/zero; echo DRAI'NED'\r", payload)
	finish, expected := "echo fin'ished'; exit 7\r", "\r\nfinished\r\n"
	marker := byte(0)
	if runtime.GOOS == "windows" {
		marker = '~'
		line := strings.Repeat("~", 64) + "\r\n"
		if err := os.WriteFile(filepath.Join(root, "burst.txt"), []byte(strings.Repeat(line, payload/64)+"DRAINED\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "end.txt"), []byte("finished\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		burst, finish = "type burst.txt\r", "type end.txt&exit 7\r"
		expected = "finished"
	}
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
	start := time.Now()
	active.SetReadDeadline(start.Add(40 * time.Second))
	if err := active.WriteMessage(2, append([]byte{2, 0}, []byte(burst)...)); err != nil {
		t.Fatal(err)
	}
	count := 0
	const drained = "DRAINED"
	var suffix []byte
	for {
		k, b, err := active.ReadMessage()
		if err != nil || k != 2 || len(b) < 2 {
			t.Fatalf("lost active client after %d bytes (%d, %v)", count, k, err)
		}
		count += bytes.Count(b[2:], []byte{marker})
		// WebSocket frame boundaries need not align with the marker.
		suffix = append(suffix, b[2:]...)
		if bytes.Contains(suffix, []byte(drained)) {
			if count != payload {
				t.Fatalf("received %d of %d payload bytes", count, payload)
			}
			break
		}
		n := min(len(suffix), len(drained)-1)
		suffix = append(suffix[:0], suffix[len(suffix)-n:]...)
	}
	t.Logf("active device received %d payload bytes alongside stalled observer in %v", count, time.Since(start))
	slow.Close()
	restored, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, restored, record{"type": "subscribe_terminal_request", "terminalId": id, "restore": record{"mode": "visible-snapshot", "scrollbackLines": 3}}, "subscribe_terminal_response")
	k, replay, err := restored.ReadMessage()
	if err != nil || k != 2 || len(replay) < 2 || replay[0] != 5 || len(replay) > 4096 || !bytes.Contains(replay, []byte("DRAINED")) {
		t.Fatalf("failed to resume slow device: %d bytes (%v)", len(replay), err)
	}

	if err := active.WriteMessage(2, append([]byte{2, 0}, []byte(finish)...)); err != nil {
		t.Fatal(err)
	}
	var tail string
	for {
		k, b, err := active.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if k == 1 {
			if !strings.Contains(string(b), "terminal_stream_exit") || !strings.Contains(tail, expected) {
				t.Fatalf("exit %s after %q", b, tail)
			}
			break
		}
		tail += string(b[2:])
	}
}

func TestTerminalCrashRecovery(t *testing.T) {
	f, _ := startPrivate(t)
	root := t.TempDir()
	id := f.ok("terminal", "create", "--cwd", root)["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	setMarker, readMarker := "marker=survived_crash", "echo $marker"
	if runtime.GOOS == "windows" {
		setMarker, readMarker = "set marker=survived_crash", "echo %marker%"
	}
	f.ok("terminal", "send-keys", id, setMarker, "Enter")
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
	f.ok("terminal", "send-keys", id, readMarker, "Enter")
	for {
		got := f.ok("terminal", "capture", id)
		if slices.Contains(got["lines"].([]any), any("survived_crash")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(got)
		}
	}
}

// Only session essentials belong in the PTY, never arbitrary daemon settings.
func TestTerminalPrivateEnvironment(t *testing.T) {
	f := isolated(t)
	f.env = append(f.env, "TEST_DAEMON_ONLY=synthetic-marker", "CODEX_HOME=qa-codex", "PI_CODING_AGENT_DIR=qa-pi", "OPENCODE_CONFIG_DIR=qa-oc", "OPENCODE_DISABLE_PROJECT_CONFIG=true", "CLAUDE_CONFIG_DIR=qa-cl", "XDG_CONFIG_HOME=qa-xdg")
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("start")
	defer f.cmd("stop").Run()
	id := f.ok("terminal", "create", "--cwd", t.TempDir())["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	probe := "echo value=$TEST_DAEMON_ONLY:$TERM"
	if runtime.GOOS == "windows" {
		probe = "if defined TEST_DAEMON_ONLY (echo %TEST_DAEMON_ONLY%) else (echo value=:%TERM%)"
	}
	f.ok("terminal", "send-keys", id, probe, "Enter")
	dirs := "echo $CODEX_HOME:$PI_CODING_AGENT_DIR:$OPENCODE_CONFIG_DIR:$CLAUDE_CONFIG_DIR:$XDG_CONFIG_HOME:$OPENCODE_DISABLE_PROJECT_CONFIG"
	if runtime.GOOS == "windows" {
		dirs = "echo %CODEX_HOME%:%PI_CODING_AGENT_DIR%:%OPENCODE_CONFIG_DIR%:%CLAUDE_CONFIG_DIR%:%XDG_CONFIG_HOME%:%OPENCODE_DISABLE_PROJECT_CONFIG%"
	}
	f.ok("terminal", "send-keys", id, dirs, "Enter")
	deadline := time.Now().Add(3 * time.Second)
	for {
		got := fmt.Sprint(f.ok("terminal", "capture", id)["lines"])
		if strings.Contains(got, "synthetic-marker") {
			t.Fatal("private daemon environment exposed")
		}
		if strings.Contains(got, "value=:xterm-256color") && strings.Contains(got, "qa-codex:qa-pi:qa-oc:qa-cl:qa-xdg:true") {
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
	// Give the archive calls their own read budget after cold VT compilation.
	f.c.SetReadDeadline(time.Now().Add(8 * time.Second))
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

func windowsTerminalProbe(t *testing.T) string {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "replay.exe")
	if b, err := exec.Command("go", "build", "-o", probe, "./testdata/terminal-replay").CombinedOutput(); err != nil {
		t.Fatalf("build terminal replay probe: %v: %s", err, b)
	}
	return probe
}

func TestTerminalParsedReplay(t *testing.T) {
	f, addr := startPrivate(t)
	root := t.TempDir()
	args := []string{"terminal", "create", "--cwd", root}
	if runtime.GOOS == "windows" {
		probe := windowsTerminalProbe(t)
		profiles, err := json.Marshal([]record{{"id": "replay", "name": "Replay", "command": probe, "args": []string{}}})
		if err != nil {
			t.Fatal(err)
		}
		f.ok("daemon", "config", "set", "daemon.terminalProfiles", string(profiles))
		args = append(args, "--profile", "replay")
	}
	id := f.ok(args...)["id"].(string)
	defer f.cmd("terminal", "kill", id).Run()
	if runtime.GOOS != "windows" {
		f.ok("terminal", "send-keys", id, "printf '\\033[2J\\033[HPRIMARY界\\033[?1049h\\033[2J\\033[HOUTDATED\\r\\033[2K'; /usr/bin/head -c 2400000 /dev/zero; printf '\\033[2;3H\\033[31mALT界\\033[0m\\033[?2004h\\033[5 q\\033]4;1;rgb:aa/bb/cc\\007'; read answer", "Enter")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		lines := fmt.Sprint(f.ok("terminal", "capture", id)["lines"])
		if strings.Contains(lines, "ALT界") && !strings.Contains(lines, "printf") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("alternate screen not parsed (%d bytes)", len(lines))
		}
		time.Sleep(60 * time.Millisecond)
	}
	c, server := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	if f := server["features"].(record); f["terminal-grapheme-widths"] != true || f["terminal-input-mode-replay"] != true {
		t.Fatal("terminal replay feature contract missing")
	}
	rpc(t, c, record{"type": "subscribe_terminal_request", "terminalId": id, "restore": record{"mode": "full-snapshot"}}, "subscribe_terminal_response")
	k, b, err := c.ReadMessage()
	if err != nil || k != 2 || len(b) < 2 || b[0] != 5 || !bytes.Contains(b, []byte("PRIMARY界")) || !bytes.Contains(b, []byte("ALT界")) || bytes.Contains(b, []byte("OUTDATED")) || bytes.Contains(b[2:], []byte{0}) || !bytes.Contains(b, []byte("?2004h")) {
		t.Logf("snapshot %q", b[:min(len(b), 1024)])
		t.Fatalf("expected parsed primary and alternate buffers with paste mode, got %d bytes (%v)", len(b), err)
	}

	if !bytes.Contains(b, []byte("\x1b[5 q")) || !bytes.Contains(b, []byte("]4;1;rgb:aa/bb/cc")) {
		t.Fatalf("missing cursor or palette: %q", b)
	}
	if err := c.WriteMessage(2, append([]byte{3, 0}, []byte(`{"rows":18,"cols":64,"intent":"claim"}`)...)); err != nil {
		t.Fatal(err)
	}
	if err := c.WriteMessage(2, []byte{2, 0, '\r'}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := c.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	_, key, _ := ed25519.GenerateKey(nil)
	h := hello()
	h["capabilities"].(record)["terminal_chunked_replay"] = true
	h["invite"] = f.ok("access", "invite", "--add-device", "owner")["token"]
	other := socket(t, addr, "")
	info(t, sendProof(t, other, h, key, false))
	rpc(t, other, record{"type": "subscribe_terminal_request", "terminalId": id, "restore": record{"mode": "visible-snapshot", "scrollbackLines": 0}}, "subscribe_terminal_response")
	_, data, err := other.ReadMessage()
	var meta record
	if err != nil || len(data) < 3 || data[0] != 6 || json.Unmarshal(data[2:], &meta) != nil || meta["rows"] != float64(18) || meta["cols"] != float64(64) {
		t.Fatal(meta, err)
	}
	_, data, err = other.ReadMessage()
	if err != nil || data[0] != 7 || !bytes.Contains(data, []byte("ALT界")) {
		t.Fatal(err, string(data))
	}
	_, data, err = other.ReadMessage()
	if err != nil || data[0] != 8 {
		t.Fatal(err, data)
	}
}
