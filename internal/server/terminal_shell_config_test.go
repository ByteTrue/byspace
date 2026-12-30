package server

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

func pickAlternateInstalledShell(t *testing.T) (autoDefault, alternate string) {
	t.Helper()
	shells := terminal.DetectInstalledShells()
	if len(shells) < 2 {
		t.Skip("need at least two installed shells to verify configured override")
	}
	return shells[0].Path, shells[1].Path
}

func writeDaemonTerminalDefaultShell(t *testing.T, srv *Server, shell string) {
	t.Helper()
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{
		"terminalDefaultShell": shell,
	}); err != nil {
		t.Fatalf("save daemon config: %v", err)
	}
}

func TestTerminalShellDetectReportsAutoResolvedDefaultWhenConfigured(t *testing.T) {
	autoDefault, alternate := pickAlternateInstalledShell(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	writeDaemonTerminalDefaultShell(t, srv, alternate)

	sink := &recordingSink{}
	req, _ := json.Marshal(map[string]any{
		"type":      "terminal.shell.detect.request",
		"requestId": "req_detect_1",
	})
	srv.handleSessionMessage(context.Background(), sink, req)

	if len(sink.texts) != 1 {
		t.Fatalf("expected 1 response frame, got %d", len(sink.texts))
	}
	var envelope struct {
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				ResolvedDefault string `json:"resolvedDefault"`
				Configured      string `json:"configured"`
			} `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.texts[0]), &envelope); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	resp := envelope.Message
	if resp.Type != "terminal.shell.detect.response" {
		t.Fatalf("response type = %q, want terminal.shell.detect.response (raw=%s)", resp.Type, sink.texts[0])
	}
	if resp.Payload.Configured != alternate {
		t.Fatalf("configured = %q, want %q", resp.Payload.Configured, alternate)
	}
	if resp.Payload.ResolvedDefault != autoDefault {
		t.Fatalf("resolvedDefault = %q, want auto default %q", resp.Payload.ResolvedDefault, autoDefault)
	}
}

// A second tab can rename a terminal as soon as terminals_changed announces it,
// before the original tab receives terminal.create.response.
func TestCreateTerminalIncludesTitleSetDuringAnnouncement(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	creator := addTestClient(srv)
	observer := addTestClient(srv)
	cwd := t.TempDir()
	if !srv.subscribeTerminalDirectory(observer, cwd, "") {
		t.Fatal("could not subscribe terminal observer")
	}
	var renamed atomic.Bool
	observer.mu.Lock()
	observer.onText = func(text string) {
		var frame struct {
			Message struct {
				Type    string `json:"type"`
				Payload struct {
					Terminals []struct{ ID string } `json:"terminals"`
				} `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(text), &frame) != nil || frame.Message.Type != "terminals_changed" || len(frame.Message.Payload.Terminals) != 1 {
			return
		}
		if renamed.CompareAndSwap(false, true) {
			srv.handleSessionMessage(t.Context(), observer, request(t, map[string]any{
				"type": "terminal.rename.request", "requestId": "rename", "title": "Build tab",
				"terminalId": frame.Message.Payload.Terminals[0].ID,
			}))
		}
	}
	observer.mu.Unlock()
	cmd, args := tokenWritingShell(t)
	srv.handleSessionMessage(t.Context(), creator, request(t, map[string]any{
		"type": "terminal.create.request", "requestId": "create", "cwd": cwd,
		"command": cmd, "args": args, "name": "Shell",
	}))
	if reply := lastSessionPayload[map[string]any](t, observer, "terminal.rename.response"); reply["success"] != true {
		t.Fatalf("rename failed: %+v", reply)
	}
	created := lastSessionPayload[map[string]any](t, creator, "terminal.create.response")
	info, ok := created["terminal"].(map[string]any)
	if !ok || info["title"] != "Build tab" || info["name"] != "Shell" {
		t.Fatalf("create did not preserve both the rename and shell name: %+v", created)
	}
}

func TestCreateTerminalUsesConfiguredDefaultShell(t *testing.T) {
	_, alternate := pickAlternateInstalledShell(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	writeDaemonTerminalDefaultShell(t, srv, alternate)

	sink := &recordingSink{}
	req, _ := json.Marshal(map[string]any{
		"type":      "terminal.create.request",
		"cwd":       t.TempDir(),
		"name":      "Configured Shell",
		"requestId": "req_create_1",
	})
	srv.handleSessionMessage(context.Background(), sink, req)

	if len(sink.texts) < 1 {
		t.Fatalf("expected terminal.create.response, got %v", sink.texts)
	}
	var termID string
	for _, text := range sink.texts {
		var envelope struct {
			Message struct {
				Type    string `json:"type"`
				Payload struct {
					Terminal struct {
						ID string `json:"id"`
					} `json:"terminal"`
				} `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(text), &envelope); err == nil && envelope.Message.Type == "terminal.create.response" {
			termID = envelope.Message.Payload.Terminal.ID
		}
	}
	if termID == "" {
		t.Fatalf("missing terminal id in responses: %v", sink.texts)
	}
	srv.mu.Lock()
	slot, ok := srv.terminalSlotsByID[termID]
	sess := srv.terminals[slot]
	srv.mu.Unlock()
	if !ok || sess == nil {
		t.Fatalf("created terminal %q not registered", termID)
	}
	if !strings.EqualFold(sess.Command(), alternate) {
		t.Fatalf("created terminal command = %q, want %q", sess.Command(), alternate)
	}
}

func TestEnsureTerminalSlotUsesConfiguredDefaultShell(t *testing.T) {
	_, alternate := pickAlternateInstalledShell(t)
	srv := newIsolatedTestServer(t, t.TempDir())
	writeDaemonTerminalDefaultShell(t, srv, alternate)

	ctx, url := directHelloGate(t, srv)
	ws := dialOpenSession(t, ctx, url, "configured")
	if err := ws.Write(ctx, websocket.MessageBinary, terminal.EncodeFrame(terminal.OpcodeInput, 0, []byte("\r"))); err != nil {
		t.Fatal(err)
	}
	readPongTrackingBinary(t, ctx, ws, "after-first-use")
	sess := srv.queries().terminalSession("term_0")
	if sess == nil {
		t.Fatal("ensureTerminalSlot returned nil")
	}
	if !strings.EqualFold(sess.Command(), alternate) {
		t.Fatalf("slot terminal command = %q, want %q", sess.Command(), alternate)
	}
}

func TestRestorePersistedTerminalsUsesConfiguredDefaultShell(t *testing.T) {
	_, alternate := pickAlternateInstalledShell(t)
	homeDir := t.TempDir()
	cwd := t.TempDir()
	sessions := []terminal.PersistedTerminalSession{{
		ID:   "term_restore_cfg",
		Cwd:  cwd,
		Name: "restored",
	}}
	payload, err := json.Marshal(sessions)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(terminal.TerminalSessionsFile(homeDir), payload, 0o600); err != nil {
		t.Fatal(err)
	}

	// Startup restores automatically. Configure before startup so this tests
	// the original shell, not a duplicate launch under the same ID.
	if _, err := store.New(homeDir).SaveDaemonConfigChecked(map[string]any{"terminalDefaultShell": alternate}); err != nil {
		t.Fatal(err)
	}
	srv := newIsolatedTestServer(t, homeDir)

	srv.mu.Lock()
	slot, ok := srv.terminalSlotsByID["term_restore_cfg"]
	sess := srv.terminals[slot]
	srv.mu.Unlock()
	if !ok || sess == nil {
		t.Fatal("restored terminal not registered")
	}
	if !strings.EqualFold(sess.Command(), alternate) {
		t.Fatalf("restored terminal command = %q, want %q", sess.Command(), alternate)
	}
}
