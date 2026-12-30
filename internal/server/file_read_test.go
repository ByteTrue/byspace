package server

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

func TestFileReadWindow(t *testing.T) {
	f := newSessionScopeFixture(t)
	body := bytes.Repeat([]byte("文abc"), (9<<20)/6)
	file := filepath.Join(f.dirA, "large.txt")
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	ws := f.scopedWS
	ws.SetReadLimit(128 << 10)
	start := func(id string) {
		sendSessionFrame(t, f.ctx, ws, map[string]any{"type": "file.explorer.request", "cwd": f.dirA, "path": "large.txt", "mode": "file", "acceptBinary": true, "readWindow": true, "requestId": id})
	}
	receive := func(id string) *terminal.FileFrame {
		t.Helper()
		for {
			kind, data, err := ws.Read(f.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if kind != websocket.MessageBinary {
				if bytes.Contains(data, []byte("file.explorer.response")) {
					t.Fatalf("unexpected JSON %.180s", data)
				}
				continue
			}
			fr, err := terminal.DecodeFileFrame(data)
			if err != nil {
				t.Fatal(err)
			}
			if fr.RequestID != id {
				t.Fatalf("wrong transfer %v %v", fr.RequestID, err)
			}
			return fr
		}
	}
	control := func(id string, n int) {
		frame := append([]byte{0x13, byte(len(id))}, id...)
		if err := ws.Write(f.ctx, websocket.MessageBinary, binary.BigEndian.AppendUint32(frame, uint32(n))); err != nil {
			t.Fatal(err)
		}
	}
	const window = 512 << 10
	start("cancel")
	if receive("cancel").Opcode != terminal.OpcodeFileBegin {
		t.Fatal("missing begin")
	}
	pending := 0
	for pending < window {
		pending += len(receive("cancel").Payload)
	}
	sendSessionFrame(t, f.ctx, ws, map[string]any{"type": "file.explorer.request", "cwd": f.dirA, "path": ".", "mode": "list", "requestId": "other"})
	for {
		kind, data, err := ws.Read(f.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if kind == websocket.MessageBinary {
			t.Fatal("exceeded pending window before ACK")
		}
		if bytes.Contains(data, []byte("other")) {
			break
		}
	}
	if pending != window {
		t.Fatalf("peak %d", pending)
	}
	t.Logf("withheld ACKs, peak pending payload %d bytes, listing completed", pending)
	control("cancel", 0)
	waitForRelease := func() {
		t.Helper()
		for i := 0; i < 200; i++ {
			f.srv.mu.Lock()
			pending := len(f.srv.fileReads)
			f.srv.mu.Unlock()
			if pending == 0 {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("read did not release")
	}
	waitForRelease()
	start("retry")
	if begin := receive("retry"); begin.Metadata == nil || begin.Metadata.Size != int64(len(body)) {
		t.Fatal("wrong size")
	}
	var got []byte
	for len(got) < len(body) {
		frame := receive("retry")
		if len(frame.Payload) == 0 {
			t.Fatal("early end")
		}
		got = append(got, frame.Payload...)
		if len(got)%window == 0 || len(got) == len(body) {
			control("retry", len(got))
		}
	}
	if receive("retry").Opcode != terminal.OpcodeFileEnd || !bytes.Equal(body, got) {
		t.Fatal("bad retry")
	}
	start("changed")
	receive("changed")
	for i := 0; i < window; {
		i += len(receive("changed").Payload)
	}
	if err := os.Truncate(file, 1); err != nil {
		t.Fatal(err)
	}
	control("changed", window)
	_, msg := readSessionResponseForTestRequest(t, f.ctx, ws, "changed")
	if msg["error"] == nil {
		t.Fatalf("changed accepted %v", msg)
	}
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	// Replacing the grant invalidates even a blocked read whose path is
	// still accessible. A new request can use the replacement grant.
	start("revoked")
	receive("revoked")
	for i := 0; i < window; {
		i += len(receive("revoked").Payload)
	}
	sendSessionFrame(t, f.ctx, f.ownerWS, map[string]any{
		"type": "access.session.set_scope.request", "requestId": "switch",
		"sessionId": f.sessionIDForOtherConnection(t), "scope": map[string]any{"pathPrefixes": []string{f.dirA, f.dirB}},
	})
	if readUntilSessionType(t, f.ctx, f.ownerWS, "access.session.set_scope.response", "")["updated"] != true {
		t.Fatal("scope unchanged")
	}
	waitForRelease()
	kind, denied := readSessionResponseForTestRequest(t, f.ctx, ws, "revoked")
	if kind != "rpc_error" || denied["code"] != "access_denied" {
		t.Fatalf("expected original grant to be denied, got %s %v", kind, denied)
	}
	start("disconnect")
	receive("disconnect")
	_ = ws.CloseNow()
	waitForRelease()
}
