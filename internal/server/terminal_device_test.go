package server

import (
	"context"
	"encoding/hex"
	"os/exec"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

type terminalViewer struct {
	t        *testing.T
	ctx      context.Context
	conn     *websocket.Conn
	id       string
	slot     uint8
	probeTag string
}

func (v *terminalViewer) attach(restore map[string]any) {
	v.t.Helper()
	sendSessionFrame(v.t, v.ctx, v.conn, map[string]any{"type": "terminal.subscribe.request", "requestId": "attach", "terminalId": v.id, "restore": restore})
	p := readUntilSessionType(v.t, v.ctx, v.conn, "terminal.subscribe.response", "")
	slot, ok := p["slot"].(float64)
	if !ok {
		v.t.Fatal(p)
	}
	v.slot = uint8(slot)
}

func (v terminalViewer) binary(op terminal.Opcode, data []byte) {
	v.t.Helper()
	if err := v.conn.Write(v.ctx, websocket.MessageBinary, terminal.EncodeFrame(op, v.slot, data)); err != nil {
		v.t.Fatal(err)
	}
}

func (v terminalViewer) resize(rows, cols int, intent string) {
	v.t.Helper()
	payload, _ := terminal.EncodeResizePayload(terminal.ResizePayload{Rows: rows, Cols: cols, Intent: intent})
	v.binary(terminal.OpcodeResize, payload)
	readPongTrackingBinary(v.t, v.ctx, v.conn, "fit")
}

func (v terminalViewer) control(message map[string]any) {
	v.t.Helper()
	sendSessionFrame(v.t, v.ctx, v.conn, map[string]any{"type": "terminal.input.request", "requestId": "ctrl", "terminalId": v.id, "message": message})
	kind, p := readSessionResponseForTestRequest(v.t, v.ctx, v.conn, "ctrl")
	if kind != "terminal.input.response" {
		v.t.Fatal(kind, p)
	}
}

func (v terminalViewer) probe(want string) {
	v.t.Helper()
	// A just-attached client may still be reading the previous probes.
	tag := "p"
	if v.probeTag != "" {
		tag = v.probeTag
	}
	v.binary(terminal.OpcodeInput, []byte(tag))
	marker := "PROBE_END" + tag
	got := readTerminalOutputUntil(v.t, v.ctx, v.conn, marker)
	if !strings.Contains(got, "PROBE:"+want+":"+marker) {
		v.t.Fatalf("program saw %q, want %q", got, want)
	}
}

func deviceClients(t *testing.T, script string) (*Server, terminalViewer, terminalViewer) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	srv, ctx, url := openSubscriptionTestServer(t)
	desktop := dialOpenSession(t, ctx, url, "desktop")
	phone := dialOpenSession(t, ctx, url, "phone")
	id := createTerminalInScope(t, ctx, desktop, "device", t.TempDir(), "", node, []string{"-e", script})
	return srv, terminalViewer{t, ctx, desktop, id, 0, "p"}, terminalViewer{t, ctx, phone, id, 0, "q"}
}

func TestTerminalDeviceSizePolicy(t *testing.T) {
	srv, a, b := deviceClients(t, `process.stdin.setRawMode(true);process.stdin.on("data",tag=>{
 const tty=new (require("node:tty").WriteStream)(1);
 console.log("PROBE:"+tty.rows+"x"+tty.columns+":PROBE_END"+tag)
 });console.log("READY")`)
	a.attach(map[string]any{"mode": "live", "size": map[string]int{"rows": 30, "cols": 90}})
	b.attach(map[string]any{"mode": "live"})
	readTerminalOutputUntil(t, a.ctx, a.conn, "READY")
	b.resize(20, 45, "update")
	b.resize(21, 46, "")
	a.probe("30x90")
	a.attach(map[string]any{"mode": "live"})
	a.probeTag = "s"
	a.resize(33, 103, "update")
	a.probe("33x103")
	b.resize(33, 103, "claim")
	a.attach(map[string]any{"mode": "live"})
	a.probeTag = "t"
	a.control(map[string]any{"type": "resize", "rows": 37, "cols": 98, "intent": "update"})
	b.resize(23, 65, "update")
	a.probe("23x65")
	a.resize(65540, 78, "claim")
	a.resize(21, 83, "bogus")
	a.probe("23x65")
	a.control(map[string]any{"type": "resize", "rows": 23, "cols": 65, "intent": "claim"})
	b.resize(21, 66, "update")
	a.probe("23x65")
	srv.SetSinkPermissions(connectionSinkForClientID(t, srv, "phone"), []string{"workspace.read", "daemon.read"})
	b.attach(map[string]any{"mode": "live", "size": map[string]int{"rows": 15, "cols": 42}})
	b.resize(15, 42, "claim")
	a.probe("23x65")
}

// The process asks for colors on launch and again on each probe. Print hex
// so that terminal escape processing cannot hide or answer the evidence.
func TestTerminalDevicePalette(t *testing.T) {
	const script = `
 process.stdin.setRawMode(true);
 let bytes=Buffer.alloc(0), tag="launch";
 function query(){process.stdout.write("\x1b]11;?\x07\x1b]10;?\x1b\\\x1b]12;?\x07")}
 process.stdin.on("data",chunk=>{
 if(/^[pqr]$/.test(chunk.toString())){tag=chunk;query();return}
 bytes=Buffer.concat([bytes,chunk]);
 if(bytes.toString().split("\x1b\\").length>=4){
 console.log("PROBE:"+bytes.toString("hex")+":PROBE_END"+tag);bytes=Buffer.alloc(0)
 }
 });
 query();`
	srv, ctx, url := openSubscriptionTestServer(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	a := terminalViewer{t: t, ctx: ctx, conn: dialOpenSession(t, ctx, url, "desktop")}
	b := terminalViewer{t: t, ctx: ctx, conn: dialOpenSession(t, ctx, url, "phone"), probeTag: "q"}
	light := map[string]string{"foreground": "#123456", "background": "#ffffff", "cursor": "#789aBC"}
	dark := map[string]string{"foreground": "#ffffff", "background": "#123456", "cursor": "#123456"}
	const lightReply = "\x1b]11;rgb:ffff/ffff/ffff\x1b\\\x1b]10;rgb:1212/3434/5656\x1b\\\x1b]12;rgb:7878/9a9a/bcbc\x1b\\"
	const darkReply = "\x1b]11;rgb:1212/3434/5656\x1b\\\x1b]10;rgb:ffff/ffff/ffff\x1b\\\x1b]12;rgb:1212/3434/5656\x1b\\"
	const fallback = "\x1b]11;rgb:0b0b/0b0b/0b0b\x1b\\\x1b]10;rgb:e6e6/e6e6/e6e6\x1b\\\x1b]12;rgb:e6e6/e6e6/e6e6\x1b\\"
	hexReply := func(s string) string { return hex.EncodeToString([]byte(s)) }
	sendSessionFrame(t, ctx, a.conn, map[string]any{"type": "terminal.create.request", "requestId": "launch", "cwd": t.TempDir(), "command": node, "args": []string{"-e", script}, "defaultColors": light})
	created := readUntilSessionType(t, ctx, a.conn, "terminal.create.response", "")
	a.id = created["terminal"].(map[string]any)["id"].(string)
	b.id = a.id
	a.attach(map[string]any{"mode": "live"})
	if got := readTerminalOutputUntil(t, ctx, a.conn, "PROBE_END"); !strings.Contains(got, hexReply(lightReply)) {
		t.Fatalf("launch colors: %s", got)
	}
	b.attach(map[string]any{"mode": "live", "defaultColors": dark})
	a.resize(36, 116, "claim")
	a.probe(hexReply(darkReply))
	a.control(map[string]any{"type": "palette", "intent": "update", "defaultColors": light})
	a.probe(hexReply(darkReply))
	b.control(map[string]any{"type": "palette", "intent": "update", "defaultColors": light})
	a.probe(hexReply(lightReply))
	a.control(map[string]any{"type": "palette", "intent": "claim", "defaultColors": dark})
	b.control(map[string]any{"type": "palette", "intent": "claim", "defaultColors": map[string]string{"foreground": "#123456", "background": "#123456", "cursor": "invalid"}})
	b.control(map[string]any{"type": "palette", "intent": "update", "defaultColors": light})
	a.probe(hexReply(darkReply))
	sink := connectionSinkForClientID(t, srv, "desktop")
	if err := a.conn.Close(websocket.StatusNormalClosure, "detach"); err != nil {
		t.Fatal(err)
	}
	waitForSinkReleased(t, srv, sink)
	b.control(map[string]any{"type": "palette", "intent": "update", "defaultColors": light})
	readPongTrackingBinary(t, ctx, b.conn, "flush")
	b.probe(hexReply(fallback))
	b.control(map[string]any{"type": "palette", "intent": "claim", "defaultColors": light})
	b.probe(hexReply(lightReply))

	// Revocation releases the current owner. A new read-only binding can
	// observe the replacement's colors but cannot claim them at attach.
	c := terminalViewer{t: t, ctx: ctx, conn: dialOpenSession(t, ctx, url, "replacement"), id: b.id, probeTag: "r"}
	c.attach(map[string]any{"mode": "live"})
	srv.SetSinkPermissions(connectionSinkForClientID(t, srv, "phone"), []string{"workspace.read", "daemon.read"})
	b.attach(map[string]any{"mode": "live", "defaultColors": light})
	c.probe(hexReply(fallback))
	c.control(map[string]any{"type": "palette", "intent": "claim", "defaultColors": dark})
	b.attach(map[string]any{"mode": "live", "defaultColors": light})
	c.probe(hexReply(darkReply))
}
