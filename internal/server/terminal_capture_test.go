package server

import (
	"fmt"
	"os/exec"
	"slices"
	"testing"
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
