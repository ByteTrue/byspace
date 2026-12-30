package server

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"slices"
	"testing"

	"github.com/ByteTrue/byspace/internal/terminal"
)

func TestTerminalCaptureMissing(t *testing.T) {
	srv := newFactoryTestServer(t, t.TempDir())
	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "capture")
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "terminal.capture.request", "requestId": "missing", "terminalId": "unknown",
	})
	kind, payload := readSessionResponseForTestRequest(t, ctx, ws, "missing")
	correlated := kind == "rpc_error" && payload["requestType"] == "terminal.capture.request"
	missing := payload["code"] == "handler_error" && payload["error"] == "Terminal not found"
	if !correlated || !missing {
		t.Fatalf("missing terminal capture = %s %+v", kind, payload)
	}
}

func TestTerminalCaptureBeforeAndAfterKill(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the terminal fixture")
	}
	srv := newFactoryTestServer(t, t.TempDir())
	ctx, url := directHelloGate(t, srv)
	owner := dialOpenSession(t, ctx, url, "owner")
	reader := dialOpenSession(t, ctx, url, "reader")
	startTerminal := func(marker string) string {
		t.Helper()
		script := fmt.Sprintf("console.log('first'); console.log('%s'); process.stdin.resume()", marker)
		id := createTerminal(t, ctx, owner, t.TempDir(), node, []string{"-e", script})
		waitForTerminalOutput(t, ctx, reader, id, marker)
		return id
	}
	id := startTerminal("last")

	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "terminal.capture.request", "requestId": "empty", "terminalId": id, "start": 1, "end": 0,
	})
	kind, payload := readSessionResponseForTestRequest(t, ctx, reader, "empty")
	lines, ok := payload["lines"].([]any)
	captured := kind == "terminal.capture.response" && payload["terminalId"] == id
	emptyRange := ok && len(lines) == 0 && payload["totalLines"] == float64(2)
	if !captured || !emptyRange {
		t.Fatalf("empty range = %s %+v", kind, payload)
	}

	other := startTerminal("other")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.kill.request", "requestId": "close", "terminalId": id,
	})
	kind, payload = readSessionResponseForTestRequest(t, ctx, owner, "close")
	killed := kind == "terminal.kill.response" && payload["success"] == true
	if !killed {
		t.Fatalf("kill = %s %+v", kind, payload)
	}
	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "terminal.capture.request", "requestId": "closed", "terminalId": id,
	})
	kind, payload = readSessionResponseForTestRequest(t, ctx, reader, "closed")
	closed := kind == "rpc_error" && payload["error"] == "Terminal not found"
	if !closed {
		t.Fatalf("closed terminal capture = %s %+v", kind, payload)
	}

	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "terminal.capture.request", "requestId": "tail", "terminalId": other, "start": -1, "end": 99,
	})
	kind, payload = readSessionResponseForTestRequest(t, ctx, reader, "tail")
	lines, _ = payload["lines"].([]any)
	capturedOther := kind == "terminal.capture.response" && payload["terminalId"] == other
	tail := slices.Equal(lines, []any{"other"}) && payload["totalLines"] == float64(2)
	if !capturedOther || !tail {
		t.Fatalf("surviving terminal capture = %s %+v", kind, payload)
	}
}

func TestTerminalCaptureAfterEviction(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	srv := newFactoryTestServer(t, t.TempDir())
	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "capture-eviction")
	ws.SetReadLimit(2 << 20)
	id := createTerminal(t, ctx, ws, t.TempDir(), node, []string{"-e", `process.stdin.setRawMode(true); process.stdin.once("data",()=>process.stdout.write("x".repeat(1000100)+"\r\n\x1b[31m中🙂\x1b[0m   \r\n\r\nlast  \r\n"));process.stdout.write("start")`})
	waitForTerminalOutput(t, ctx, ws, id, "start")
	attach := func(resume bool) {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "terminal.subscribe.request", "requestId": "snapshot", "terminalId": id, "restore": map[string]any{"mode": "visible-snapshot", "resume": resume, "scrollbackLines": 2}})
		_ = readUntilSessionType(t, ctx, ws, "terminal.subscribe.response", "")
		_, frames := readPongTrackingBinary(t, ctx, ws, "attached")
		if len(frames) != 1 || frames[0][0] != byte(terminal.OpcodeSnapshot) {
			t.Fatalf("expected a single snapshot, got %d frames", len(frames))
		}
		var state terminal.StateSnapshot
		if err := json.Unmarshal(frames[0][2:], &state); err != nil {
			t.Fatal(err)
		}
		if resume && len(state.Scrollback) != 2 {
			t.Fatalf("expired cursor returned %d scrollback rows", len(state.Scrollback))
		}
	}
	attach(false)
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "terminal.unsubscribe.request", "requestId": "hide", "terminalId": id})
	_ = readUntilSessionType(t, ctx, ws, "terminal.unsubscribe.response", "")
	sendTerminalInput(t, ctx, ws, id, "x")
	waitForTerminalOutput(t, ctx, ws, id, "last")
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "terminal.capture.request", "requestId": "tail", "terminalId": id, "start": -3, "end": 99999, "stripAnsi": true})
	kind, payload := readSessionResponseForTestRequest(t, ctx, ws, "tail")
	lines, _ := payload["lines"].([]any)
	if kind != "terminal.capture.response" || !slices.Equal(lines, []any{"中🙂", "", "last"}) {
		t.Fatalf("capture %s %v", kind, payload)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{"type": "terminal.capture.request", "requestId": "raw", "terminalId": id, "start": -3, "end": -3, "stripAnsi": false})
	_, payload = readSessionResponseForTestRequest(t, ctx, ws, "raw")
	lines, _ = payload["lines"].([]any)
	if !slices.Equal(lines, []any{"\x1b[31m中🙂\x1b[0m"}) {
		t.Fatalf("raw capture %v", payload)
	}
	attach(true)
}
