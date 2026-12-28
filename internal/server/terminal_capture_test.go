package server

import (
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
	if kind != "rpc_error" || payload["requestType"] != "terminal.capture.request" ||
		payload["code"] != "handler_error" || payload["error"] != "Terminal not found" {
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
	id := createTerminal(t, ctx, owner, t.TempDir(), node, []string{
		"-e", "console.log('first'); console.log('last'); process.stdin.resume()",
	})
	waitForTerminalOutput(t, ctx, reader, id, "last")

	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "terminal.capture.request", "requestId": "empty", "terminalId": id, "start": 1, "end": 0,
	})
	kind, payload := readSessionResponseForTestRequest(t, ctx, reader, "empty")
	lines, ok := payload["lines"].([]any)
	if kind != "terminal.capture.response" || payload["terminalId"] != id ||
		!ok || len(lines) != 0 || payload["totalLines"] != float64(2) {
		t.Fatalf("empty range = %s %+v", kind, payload)
	}

	other := createTerminal(t, ctx, owner, t.TempDir(), node, []string{
		"-e", "console.log('skip'); console.log('other'); process.stdin.resume()",
	})
	waitForTerminalOutput(t, ctx, reader, other, "other")
	sendSessionFrame(t, ctx, owner, map[string]any{
		"type": "terminal.kill.request", "requestId": "close", "terminalId": id,
	})
	if kind, payload := readSessionResponseForTestRequest(t, ctx, owner, "close"); kind != "terminal.kill.response" || payload["success"] != true {
		t.Fatalf("kill = %s %+v", kind, payload)
	}
	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "terminal.capture.request", "requestId": "closed", "terminalId": id,
	})
	kind, payload = readSessionResponseForTestRequest(t, ctx, reader, "closed")
	if kind != "rpc_error" || payload["error"] != "Terminal not found" {
		t.Fatalf("closed terminal capture = %s %+v", kind, payload)
	}

	sendSessionFrame(t, ctx, reader, map[string]any{
		"type": "terminal.capture.request", "requestId": "tail", "terminalId": other, "start": -1, "end": 99,
	})
	kind, payload = readSessionResponseForTestRequest(t, ctx, reader, "tail")
	lines, _ = payload["lines"].([]any)
	if kind != "terminal.capture.response" || payload["terminalId"] != other ||
		!slices.Equal(lines, []any{"other"}) || payload["totalLines"] != float64(2) {
		t.Fatalf("surviving terminal capture = %s %+v", kind, payload)
	}
}
