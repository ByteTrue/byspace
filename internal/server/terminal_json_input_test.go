package server

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

// The sender starts without a stream slot, like a second client typing into
// a terminal already visible on another device.
func TestSecondClientTerminalInputOrder(t *testing.T) {
	f := newSessionScopeFixture(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the echo terminal fixture")
	}
	start := func(label, dir, workspace string) string {
		t.Helper()
		script := `process.stdin.setRawMode(true);process.stdin.on("data",b=>process.stdout.write(b));process.stdout.write("READY")`
		id := createTerminalInScope(t, f.ctx, f.ownerWS, label, dir, workspace, node, []string{"-e", script})
		waitForTerminalOutput(t, f.ctx, f.ownerWS, id, "READY")
		return id
	}
	a := start("one", f.dirA, f.workspaceA.WorkspaceID)
	b := start("two", f.dirB, f.workspaceB.WorkspaceID)
	sessionID := f.sessionIDForOtherConnection(t)
	observer := dialOpenSession(t, f.ctx, f.wsURL, "observer")
	subscribeTerminalStream(t, f.ctx, observer, a)
	readTerminalOutputUntil(t, f.ctx, observer, "READY")
	input := func(id, requestID, text string) map[string]any {
		return map[string]any{
			"type": "terminal.input.request", "terminalId": id, "requestId": requestID,
			"message": map[string]any{"type": "input", "data": text},
		}
	}
	burst := strings.Repeat("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", 10)[:600]
	for i, char := range burst {
		sendSessionFrame(t, f.ctx, f.scopedWS, input(a, fmt.Sprintf("key%d", i), string(char)))
		if i == 300 {
			sendTerminalInput(t, f.ctx, f.ownerWS, b, "peer")
		}
	}
	waitForTerminalOutput(t, f.ctx, f.ownerWS, b, "READYpeer")
	sendSessionFrame(t, f.ctx, f.scopedWS, input(a, "end", "!"))
	readSessionResponseForRequest(t, f.ctx, f.scopedWS, "terminal.input.response", "end")
	if got := readTerminalOutputUntil(t, f.ctx, observer, "!"); got != burst+"!" {
		t.Fatalf("echo %q", got)
	}

	// Retire the sender's binding halfway through a second burst. Unbound
	// JSON input still targets A until the owner revokes that scope.
	subscribeTerminalStream(t, f.ctx, f.scopedWS, a)
	for i, char := range "before" {
		if i == 3 {
			unsubscribeTerminalsScope(t, f.ctx, f.scopedWS, f.dirA, f.workspaceA.WorkspaceID)
		}
		sendSessionFrame(t, f.ctx, f.scopedWS, input(a, fmt.Sprintf("before%d", i), string(char)))
	}
	readSessionResponseForRequest(t, f.ctx, f.scopedWS, "terminal.input.response", "before5")
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "switch", "sessionId": sessionID,
		"scope": map[string]any{
			"projectIds":   []string{f.projectB.ProjectID},
			"workspaceIds": []string{f.workspaceB.WorkspaceID},
			"pathPrefixes": []string{f.dirB},
		},
	})
	if reply := readUntilSessionType(t, f.ctx, f.ownerWS, "access.session.set_scope.response", ""); reply["updated"] != true {
		t.Fatalf("switch %v", reply)
	}
	expectScopedAccessDenied(t, f, input(a, "old", "wrong"))
	sendTerminalInput(t, f.ctx, f.scopedWS, b, "new")
	waitForTerminalOutput(t, f.ctx, f.ownerWS, b, "READYpeernew")
	sendSessionFrame(t, f.ctx, f.scopedWS, map[string]any{
		"type": "terminal.subscribe.request", "terminalId": b, "requestId": "bind",
		"restore": map[string]any{"mode": "live"},
	})
	reply := readUntilSessionType(t, f.ctx, f.scopedWS, "terminal.subscribe.response", "")
	slot, ok := reply["slot"].(float64)
	if !ok {
		t.Fatalf("binding %v", reply)
	}
	// Send adjacent JSON and binary frames without waiting for the JSON reply.
	sendSessionFrame(t, f.ctx, f.scopedWS, input(b, "prefix", "-"))
	if err := f.scopedWS.Write(f.ctx, websocket.MessageBinary, terminal.EncodeFrame(terminal.OpcodeInput, uint8(slot), []byte("typed"))); err != nil {
		t.Fatal(err)
	}
	waitForTerminalOutput(t, f.ctx, f.ownerWS, b, "READYpeernew-typed")
	sendTerminalInput(t, f.ctx, f.ownerWS, a, "#")
	if got := readTerminalOutputUntil(t, f.ctx, observer, "#"); got != "before#" {
		t.Fatalf("old terminal got %q", got)
	}
}
