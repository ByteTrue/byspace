package server

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/ByteTrue/byspace/internal/terminal"
)

func TestStaleTerminalMetadataCannotLaunch(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	raw, err := json.Marshal([]map[string]any{{"id": "term_restored", "name": "original", "cwd": cwd, "command": os.Args[0], "args": []string{"-test.run=^$"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(terminal.TerminalSessionsFile(home), raw, 0600); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "loss")
	for i, scope := range []string{cwd, t.TempDir()} {
		sendSessionFrame(t, ctx, ws, map[string]any{"type": "terminal.list.request", "requestId": "tabs", "cwd": scope})
		_, payload := readSessionResponseForTestRequest(t, ctx, ws, "tabs")
		losses, _ := payload["lostTerminals"].([]any)
		if len(terminalPayloadIDs(payload)) != 0 || len(losses) != 1-i {
			t.Fatalf("expected scoped loss without any live tab, got %v", payload)
		}
	}
	if s := srv.queries().terminalSession("term_restored"); s != nil {
		t.Fatalf("stale metadata launched PID %d", s.Pid())
	}
}
