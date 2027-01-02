package main_test

import (
	"encoding/json"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestDesktopTerminalProfiles(t *testing.T) {
	f, _ := startPrivate(t)
	save := func(profiles []any) {
		t.Helper()
		c, err := daemon.DialDesktop(t.Context(), f.home, f.ok("status")["serverId"].(string))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		send(t, c, hello())
		receive(t, c)
		got := rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"terminalProfiles": profiles}}, "set_daemon_config_response")
		if saved := got["config"].(record)["terminalProfiles"]; !reflect.DeepEqual(saved, profiles) {
			t.Fatalf("live profiles: %#v, want %#v", saved, profiles)
		}
	}
	checkRestart := func(want []any) {
		t.Helper()
		f.ok("restart")
		if got := f.ok("status")["terminalProfiles"]; !reflect.DeepEqual(got, want) {
			t.Fatalf("reloaded profiles: %#v, want %#v", got, want)
		}
	}
	profile := record{"id": "demo", "name": "Demo", "command": "example", "args": []any{"one two", "{{{prompt}}}"}, "icon": "terminal"}
	profiles := []any{profile}
	save(profiles)
	profile["name"] = "Renamed"
	save(profiles)
	checkRestart(profiles)
	save([]any{})
	checkRestart([]any{})
}

func TestDesktopOnlyPrivateOwner(t *testing.T) {
	f, addr := startPrivate(t)
	status := f.ok("status")
	id := status["serverId"].(string)
	if c, err := daemon.DialDesktop(t.Context(), f.home, id+"other"); err == nil {
		c.Close()
		t.Fatal("wrong daemon accepted")
	}
	c, err := daemon.DialDesktop(t.Context(), f.home, id)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	send(t, c, hello())
	data := receive(t, c)["message"].(record)["payload"].(record)
	if data["serverId"] != id || data["currentAccount"].(record)["id"] != "owner" {
		t.Fatal(data)
	}
	network := socket(t, addr, "")
	defer network.Close()
	spoof := hello()
	spoof["private"] = true
	spoof["localCredentialAuth"] = true
	spoof["serverId"] = id
	send(t, network, spoof)
	if got := receive(t, network); got["type"] != "hello.rejected" {
		t.Fatal(got)
	}
}

func TestDesktopLifecycleMatchesOwner(t *testing.T) {
	f, _ := startPrivate(t)
	status := f.ok("status")
	pid, stamp := int(status["pid"].(float64)), status["startedAt"].(string)
	if err := daemon.StopInstance(t.Context(), f.home, pid, stamp+"stale"); err == nil {
		t.Fatal("stale identity accepted")
	}
	if f.ok("status")["pid"] != status["pid"] {
		t.Fatal("stopped replacement")
	}
	if err := daemon.StopInstance(t.Context(), f.home, pid, stamp); err != nil {
		t.Fatal(err)
	}
}

func TestExpoTransportPerWindow(t *testing.T) {
	f, _ := startPrivate(t)
	h, err := desktop.New(f.home)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan any, 4)
	w := h.Window(func(event any) { events <- event })
	other := h.Window(func(any) {})
	call := func(w *desktop.Window, cmd string, args record) (any, error) {
		b, _ := json.Marshal(args)
		return w.Invoke(t.Context(), "http://wails.localhost/", "http://wails.localhost/", cmd, b)
	}
	raw, err := call(w, "start_desktop_daemon", nil)
	if err != nil {
		t.Fatal(err)
	}
	s := raw.(record)
	if _, err := call(w, "restart_desktop_daemon", nil); err == nil {
		t.Fatal("restarted a manual daemon")
	}
	if s["ownedByDesktop"] != false {
		t.Fatal(s)
	}
	kind := "socket"
	if runtime.GOOS == "windows" {
		kind = "pipe"
	}
	args := record{"sessionId": "s1", "target": record{"transportType": kind, "transportPath": s["ownerEndpoint"]}}
	if _, err := call(w, "open_local_daemon_transport", args); err != nil {
		t.Fatal(err)
	}
	if _, err := call(other, "send_local_daemon_transport_message", record{"sessionId": "s1", "text": "bad"}); err == nil {
		t.Fatal("session shared")
	}
	text, _ := json.Marshal(hello())
	if _, err := call(w, "send_local_daemon_transport_message", record{"sessionId": "s1", "text": string(text)}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"open", "message"} {
		select {
		case e := <-events:
			data := e.(record)
			if data["kind"] != kind {
				t.Fatal(data)
			}
			if kind == "message" {
				var msg record
				if json.Unmarshal([]byte(data["text"].(string)), &msg) != nil || msg["type"] != "session" {
					t.Fatal(data)
				}
			}
		case <-time.After(3 * time.Second):
			t.Fatal("transport timeout")
		}
	}
	w.Close()
	if _, err := call(w, "stop_desktop_daemon", record{"reason": "quit"}); err != nil {
		t.Fatal(err)
	}
	if f.ok("status")["localDaemon"] != "running" {
		t.Fatal("stopped manually started instance")
	}
}

func TestRestartFromSettings(t *testing.T) {
	f, addr := startPrivate(t)
	owner, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	invite := rpc(t, owner, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Reader", "targetPermissions": []string{"daemon.read"}}, "access.invitation.create.response")
	reader, _ := invited(t, addr, invite["token"])
	root := t.TempDir()
	w := rpc(t, owner, record{"type": "workspace.create.request", "source": record{"kind": "directory", "path": root}}, "workspace.create.response")["workspace"].(record)
	if got := rpc(t, owner, record{"type": "create_terminal_request", "workspaceId": w["id"], "cwd": root, "terminalId": "qa"}, "create_terminal_response"); got["error"] != nil {
		t.Fatal(got)
	}
	t.Cleanup(func() { f.cmd("terminal", "kill", "qa").Run() })
	for _, kill := range []bool{false, true} {
		req := record{"type": "restart_server_request", "killTerminals": kill}
		if got := rpc(t, reader, req, "rpc_error"); got["code"] != "permission_denied" {
			t.Fatal(got)
		}
		old := f.ok("status")
		if got := rpc(t, owner, req, "status"); got["status"] != "restart_requested" {
			t.Fatal(got)
		}
		var next record
		for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
			next = f.ok("status")
			if next["workerPid"] != old["workerPid"] && next["localDaemon"] == "running" {
				break
			}
		}
		if next["workerPid"] == old["workerPid"] || next["pid"] != old["pid"] {
			t.Fatal(next)
		}
		addr = next["listen"].(string)
		owner, _ = invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
		status := rpc(t, owner, record{"type": "daemon.get_status.request"}, "daemon.get_status.response")
		if status["terminalCleanupUnconfirmed"] != nil {
			t.Fatal(status)
		}
		got := rpc(t, owner, record{"type": "list_terminals_request", "workspaceId": w["id"]}, "list_terminals_response")
		if (len(got["terminals"].([]any)) == 0) != kill {
			t.Fatal(got)
		}
		if !kill {
			invite = rpc(t, owner, record{"type": "access.invitation.create.request", "targetKind": "new_account", "targetLabel": "Reader2", "targetPermissions": []string{"daemon.read"}}, "access.invitation.create.response")
			reader, _ = invited(t, addr, invite["token"])
		}
	}
}

func TestDesktopOwnerRestartRequest(t *testing.T) {
	f, _ := startPrivate(t)
	status := f.ok("status")
	req := record{"type": "restart_server_request", "reason": "settings"}
	c, err := daemon.DialDesktop(t.Context(), f.home, status["serverId"].(string))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	h := hello()
	send(t, c, h)
	receive(t, c)
	if got := rpc(t, c, req, "status"); got["status"] != "restart_requested" || got["requestId"] != "call" || got["clientId"] != h["clientId"] || got["reason"] != "settings" {
		t.Fatal(got)
	}
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); time.Sleep(50 * time.Millisecond) {
		got := f.ok("status")
		if got["pid"] == status["pid"] && got["workerPid"] != status["workerPid"] && got["localDaemon"] == "running" {
			return
		}
	}
	t.Fatal("worker did not restart")
}
