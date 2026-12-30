package main_test

import (
	"context"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/desktop"
)

func TestBrowserToolApproval(t *testing.T) {
	f, addr := codexFixture(t)
	remote, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	create := func() string {
		out := rpc(t, remote, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir()}, "initialPrompt": toolPrompt("browser_snapshot", record{})}, "agent.create.response")
		return out["agent"].(record)["id"].(string)
	}
	if got := waitAgentTool(t, remote, create(), "idle"); !strings.Contains(got["lastMessage"].(string), "Tool not allowed") {
		t.Fatal(got)
	}
	rpc(t, remote, record{"type": "set_daemon_config_request", "config": record{"tools": record{"groups": record{"browser": true, "orchestration": false}}}}, "set_daemon_config_response")
	id := create()
	answerTool(t, remote, id, "allow")
	if got := waitAgentTool(t, remote, id, "idle"); !strings.Contains(got["lastMessage"].(string), "desktop") {
		t.Fatal(got)
	}
	server := f.ok("status")["serverId"].(string)
	local, err := daemon.DialDesktop(t.Context(), f.home, server)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	send(t, local, hello())
	receive(t, local)
	id = create()
	state := waitAgentTool(t, remote, id, "permission")["final"].(record)
	pending := state["pendingPermissions"].([]any)[0].(record)
	send(t, local, record{"type": "session", "message": record{"type": "agent_permission_response", "requestId": pending["id"], "agentId": id, "response": record{"behavior": "allow"}}})
	req := receive(t, local)
	if req["type"] != "desktop.browser" || req["message"].(record)["workspaceId"] != state["workspaceId"] || req["message"].(record)["agentId"] != id {
		t.Fatal(req)
	}
	reply := func(value string) record {
		return record{"type": "desktop.browser.result", "message": record{"id": req["message"].(record)["id"], "value": value}}
	}
	send(t, remote, reply("different device"))
	send(t, local, record{"type": "desktop.browser.result", "message": record{"id": req["message"].(record)["id"], "ready": true}})
	receive(t, local)
	if got := receive(t, local); got["type"] != "desktop.browser" || got["message"].(record)["execute"] != true {
		t.Fatal(got)
	}
	send(t, local, reply("test controls"))
	if got := settledToolResult(t, remote, id); got["snapshot"] != "test controls" {
		t.Fatal(got)
	}
}

type visibleTestPage struct{ requests chan context.Context }

func (visibleTestPage) Open(context.Context, string, int) error { return nil }
func (page visibleTestPage) Do(ctx context.Context, id int, cmd string, _ desktop.GuestAction) (string, error) {
	switch cmd {
	case "inspect":
		return "http://127.0.0.1:3412/test", nil
	case "browser_snapshot":
		if id == 3 {
			page.requests <- ctx
			return "title text input", nil
		}
	}
	return "", nil
}

func TestBrowserWorkspaceIPC(t *testing.T) {
	f, addr := codexFixture(t)
	remote, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, remote, record{"type": "set_daemon_config_request", "config": record{"tools": record{"groups": record{"browser": true}}}}, "set_daemon_config_response")
	server := f.ok("status")["serverId"].(string)
	h, err := desktop.New(f.home)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan any, 16)
	w := h.Window(func(e any) { events <- e })
	defer w.Close()
	requests := make(chan context.Context, 1)
	w.Browser = visibleTestPage{requests: requests}
	w.ConfirmBrowser = func(string) bool { return true }
	call := func(cmd string, args record) any {
		raw, _ := json.Marshal(args)
		const app = "http://wails.localhost/"
		v, e := w.Invoke(t.Context(), app, app, cmd, raw)
		if e != nil {
			t.Fatal(cmd, e)
		}
		return v
	}
	status := call("desktop_daemon_status", nil).(record)
	kind := "socket"
	if runtime.GOOS == "windows" {
		kind = "pipe"
	}
	call("open_local_daemon_transport", record{"sessionId": "s", "target": record{"transportType": kind, "transportPath": status["ownerEndpoint"]}})
	sendLocal := func(msg record) {
		b, _ := json.Marshal(msg)
		call("send_local_daemon_transport_message", record{"sessionId": "s", "text": string(b)})
	}
	sendLocal(hello())
	for _, kind := range []string{"open", "message"} {
		select {
		case event := <-events:
			if event.(record)["kind"] != kind {
				t.Fatal(event)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("desktop session did not open")
		}
	}
	out := rpc(t, remote, record{"type": "agent.create.request", "config": record{"provider": "codex", "cwd": t.TempDir()}, "initialPrompt": toolPrompt("browser_snapshot", record{"browserId": "test"})}, "agent.create.response")
	id := out["agent"].(record)["id"].(string)
	state := waitAgentTool(t, remote, id, "permission")["final"].(record)
	for n, workspace := range []any{"other", state["workspaceId"]} {
		tab := n + 2
		call("guest.attach", record{"serverId": server, "workspaceId": workspace, "webContentsId": tab, "browserId": "test", "partition": "persist:byspace-browser"})
		call("guest.bounds", record{"webContentsId": tab, "right": 300, "bottom": 200})
		call("guest.navigate", record{"webContentsId": tab, "url": "http://127.0.0.1:3412/test"})
	}
	pending := state["pendingPermissions"].([]any)[0].(record)
	sendLocal(record{"type": "session", "message": record{"type": "agent_permission_response", "requestId": pending["id"], "agentId": id, "response": record{"behavior": "allow"}}})
	if got := settledToolResult(t, remote, id); got["snapshot"] != "title text input" {
		t.Fatal(got)
	}
	request := <-requests // the snapshot above has already returned
	select {
	case <-request.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("completed browser request is still active while its window remains open")
	}
}
