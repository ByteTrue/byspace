package server

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

func TestTerminalNaturalExitDrainsBothSubscribers(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	_, ctx, url := openSubscriptionTestServer(t)
	driver := dialOpenSession(t, ctx, url, "driver")
	a := dialOpenSession(t, ctx, url, "first")
	b := dialOpenSession(t, ctx, url, "second")
	cwd := t.TempDir()
	id := createTerminalInScope(t, ctx, driver, "direct", cwd, "", node, []string{"-e", `process.stdin.once("data",()=>{process.stdin.pause();process.stdout.write("before\r\n");process.stdout.write("last-byte\r\n")})`})
	for _, ws := range []*websocket.Conn{a, b} {
		subscribeTerminalsScope(t, ctx, ws, cwd, "")
		subscribeTerminalStream(t, ctx, ws, id)
	}
	sendTerminalInput(t, ctx, driver, id, "go\r")
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, ws := range []*websocket.Conn{a, b} {
		output := readThroughTerminalExit(t, ctx, ws, id)
		if !strings.Contains(output, "last-byte") {
			t.Fatalf("exit before final output: %q", output)
		}
		if list := readUntilSessionType(t, ctx, ws, "terminals_changed", ""); terminalPayloadHasID(list, id) {
			t.Fatalf("dead terminal listed: %v", list)
		}
		seen, _ := readPongTrackingBinary(t, ctx, ws, "exit-barrier")
		assertAbsentSessionTypes(t, seen, "terminal_stream_exit")
	}
	seen, _ := readPongTrackingBinary(t, ctx, driver, "driver-barrier")
	assertAbsentSessionTypes(t, seen, "terminal_stream_exit")
}

func readThroughTerminalExit(t *testing.T, ctx context.Context, ws *websocket.Conn, id string) string {
	t.Helper()
	var output strings.Builder
	for {
		kind, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("missing exit for %s after %q: %v", id, output.String(), err)
		}
		if kind == websocket.MessageBinary {
			frame, err := terminal.DecodeFrame(data)
			if err == nil && frame.Opcode == terminal.OpcodeOutput {
				output.Write(frame.Payload)
			}
		} else if payload, ok := matchSessionFrame(data, "terminal_stream_exit", ""); ok {
			if payload["terminalId"] != id {
				t.Fatalf("wrong exit %v", payload)
			}
			return output.String()
		}
	}
}

// Exercise all 256 addresses without launching 256 shells.
func TestTerminalCapacityRefusesBeforeSpawn(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	cwd := t.TempDir()
	launch := terminalCreateInput{Cwd: cwd, Command: cwd + "/absent"}
	if _, err := srv.commands().createTerminal(t.Context(), launch); err == nil {
		t.Fatal("missing command launched")
	}
	srv.mu.Lock()
	for i := range 256 {
		id := fmt.Sprintf("fixture-%d", i)
		srv.terminals[uint8(i)] = &terminal.Session{ID: id, Cwd: cwd}
		srv.terminalSlotsByID[id] = uint8(i)
	}
	srv.mu.Unlock()
	defer func() { srv.mu.Lock(); clear(srv.terminals); clear(srv.terminalSlotsByID); srv.mu.Unlock() }()
	if _, err := srv.commands().createTerminal(t.Context(), launch); err == nil || !strings.Contains(err.Error(), "capacity") {
		t.Fatalf("wanted capacity error before spawn, got %v", err)
	}
	rows, err := srv.queries().listTerminals(cwd, "", 0)
	if err != nil || len(rows) != 256 || srv.queries().terminalSession("fixture-0") == nil {
		t.Fatal("capacity replaced an existing session")
	}
}

func TestTerminalKillAndReuseRejectsStaleBinaryFrames(t *testing.T) {
	srv, ctx, url := openSubscriptionTestServer(t)
	owner := dialOpenSession(t, ctx, url, "owner")
	viewer := dialOpenSession(t, ctx, url, "viewer")
	peer := dialOpenSession(t, ctx, url, "peer")
	cwd := t.TempDir()
	attach := func(id string) uint8 {
		t.Helper()
		sendSessionFrame(t, ctx, viewer, map[string]any{"type": "terminal.subscribe.request", "terminalId": id, "requestId": "attach-" + id})
		payload := readUntilSessionType(t, ctx, viewer, "terminal.subscribe.response", "")
		slot, ok := payload["slot"].(float64)
		if !ok {
			t.Fatalf("attach failed: %v", payload)
		}
		return uint8(slot)
	}
	first := createTerminalInScope(t, ctx, owner, "first", cwd, "", "", nil)
	old := attach(first)
	subscribeTerminalStream(t, ctx, peer, first)
	sendSessionFrame(t, ctx, owner, map[string]any{"type": "terminal.kill.request", "terminalId": first, "requestId": "kill"})
	if reply := readUntilSessionType(t, ctx, owner, "terminal.kill.response", ""); reply["success"] != true {
		t.Fatal(reply)
	}
	readThroughTerminalExit(t, ctx, viewer, first)
	readThroughTerminalExit(t, ctx, peer, first)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	next := createTerminalInScope(t, ctx, owner, "next", cwd, "", node, []string{"-e", `process.stdin.on("data", data=>process.stdout.write("received:"+data))`})
	current := attach(next)
	resize := func(conn *websocket.Conn, slot uint8, rows int) {
		t.Helper()
		payload, _ := terminal.EncodeResizePayload(terminal.ResizePayload{Rows: rows, Cols: 92})
		if err := conn.Write(ctx, websocket.MessageBinary, terminal.EncodeFrame(terminal.OpcodeResize, slot, payload)); err != nil {
			t.Fatal(err)
		}
		seen, _ := readPongTrackingBinary(t, ctx, conn, "resized")
		assertAbsentSessionTypes(t, seen, "terminal_stream_exit")
	}
	for _, write := range []struct {
		slot uint8
		data string
	}{{old, "stale-557"}, {current, "current-557\r"}} {
		if err := viewer.Write(ctx, websocket.MessageBinary, terminal.EncodeFrame(terminal.OpcodeInput, write.slot, []byte(write.data))); err != nil {
			t.Fatal(err)
		}
	}
	if output := readTerminalOutputUntil(t, ctx, viewer, "received:current-557"); strings.Contains(output, "stale-557") {
		t.Fatal("stale input reached replacement")
	}
	resize(viewer, current, 31)
	resize(peer, old, 41)
	resize(viewer, old, 51)
	rows, _ := srv.queries().terminalSession(next).Size()
	if rows != 31 {
		t.Fatalf("stale resize reached replacement: rows=%d", rows)
	}
	srv.SetSinkPermissions(connectionSinkForClientID(t, srv, "viewer"), []string{"workspace.read", "daemon.read"})
	resize(viewer, current, 61)
	if rows, _ := srv.queries().terminalSession(next).Size(); rows != 31 {
		t.Fatalf("revoked resize reached PTY: rows=%d", rows)
	}
}

func TestTerminalExitSharedDirectoryMembership(t *testing.T) {
	f := newSessionScopeFixture(t)
	sibling, err := f.srv.store.CreateScheduledLocalWorkspace(f.dirA, "same-directory")
	if err != nil {
		t.Fatal(err)
	}
	both := dialOpenSession(t, f.ctx, f.wsURL, "both")
	// The browser uses forward slashes as its query key even on Windows.
	key := filepath.ToSlash(f.dirA)
	subscribeTerminalsScope(t, f.ctx, both, key, f.workspaceA.WorkspaceID)
	subscribeTerminalsScope(t, f.ctx, both, key, sibling.WorkspaceID)
	other := f.createTerminal(t, f.dirA, sibling.WorkspaceID)
	list := readUntilSessionType(t, f.ctx, both, "terminals_changed", "")
	if list["cwd"] != key {
		t.Errorf("terminal update key = %q, want %q", list["cwd"], key)
	}
	if !terminalPayloadHasID(list, f.terminalA) || !terminalPayloadHasID(list, other) {
		t.Errorf("same-directory snapshot replaced a sibling: %v", terminalPayloadIDs(list))
	}
	seen, _ := readPongTrackingBinary(t, f.ctx, f.scopedWS, "sibling")
	assertAbsentSessionTypes(t, seen, "terminals_changed")
	expectScopedAccessDenied(t, f, map[string]any{"type": "terminal.subscribe.request", "terminalId": other, "requestId": "sibling-sub"})
	subscribeTerminalStream(t, f.ctx, f.scopedWS, f.terminalA)
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{"type": "terminal.kill.request", "terminalId": f.terminalA, "requestId": "close"})
	if reply := readUntilSessionType(t, f.ctx, f.ownerWS, "terminal.kill.response", ""); reply["success"] != true {
		t.Fatal(reply)
	}
	seen, _ = readPongTrackingBinary(t, f.ctx, f.scopedWS, "after-close")
	if !slices.Contains(seen, "terminal_stream_exit") || !slices.Contains(seen, "terminals_changed") {
		t.Errorf("scoped exit missing: %v", seen)
	}
	list = readUntilSessionType(t, f.ctx, both, "terminals_changed", "")
	if list["cwd"] != key || !slices.Equal(terminalPayloadIDs(list), []string{other}) {
		t.Fatalf("sibling list after close at %q: %v", list["cwd"], terminalPayloadIDs(list))
	}
}

func TestTerminalImmediateExitAndConcurrentKill(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	srv, ctx, url := openSubscriptionTestServer(t)
	owner := dialOpenSession(t, ctx, url, "first-killer")
	other := dialOpenSession(t, ctx, url, "second-killer")
	viewer := dialOpenSession(t, ctx, url, "reader")
	cwd := t.TempDir()
	immediate := createTerminalInScope(t, ctx, owner, "quick", cwd, "", node, []string{"-e", "process.exit(0)"})
	waitForCondition(t, 5*time.Second, func() bool {
		return srv.queries().terminalSession(immediate) == nil && len(terminal.LoadPersistedTerminals(srv.homeDir)) == 0
	}, "immediate exit removed from live and persisted tabs")
	id := createTerminalInScope(t, ctx, owner, "wait", cwd, "", node, []string{"-e", "process.stdin.resume()"})
	subscribeTerminalStream(t, ctx, viewer, id)
	for _, conn := range []*websocket.Conn{owner, other} {
		sendSessionFrame(t, ctx, conn, map[string]any{"type": "terminal.kill.request", "terminalId": id, "requestId": "close"})
	}
	first := readUntilSessionType(t, ctx, owner, "terminal.kill.response", "")
	second := readUntilSessionType(t, ctx, other, "terminal.kill.response", "")
	if first["success"] != true && second["success"] != true {
		t.Fatalf("both closes failed: %v %v", first, second)
	}
	readThroughTerminalExit(t, ctx, viewer, id)
	seen, _ := readPongTrackingBinary(t, ctx, viewer, "both-closed")
	assertAbsentSessionTypes(t, seen, "terminal_stream_exit")
	if live := srv.queries().terminalSession(id); live != nil {
		t.Fatal("killed session still live")
	}
}
