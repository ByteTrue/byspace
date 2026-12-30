package terminal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVTGridMatchesSharedInputModeFixtures(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "input-mode-cases.json"))
	if err != nil {
		t.Fatalf("read shared input-mode fixtures: %v", err)
	}
	var cases []struct {
		Name             string   `json:"name"`
		Chunks           []string `json:"chunks"`
		ExpectedPreamble string   `json:"expectedPreamble"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatalf("unmarshal shared input-mode fixtures: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			vt := NewVTGrid(24, 80)
			for _, chunk := range tc.Chunks {
				vt.Write([]byte(chunk))
			}
			if got := vt.ReplayPreamble(); got != tc.ExpectedPreamble {
				t.Fatalf("ReplayPreamble() = %q, want %q", got, tc.ExpectedPreamble)
			}
		})
	}
}

func TestVTGridTracksAndReplaysWin32AndKittyInputModes(t *testing.T) {
	vt := NewVTGrid(24, 80)

	// Split across chunks so partial CSI sequences still track properly.
	vt.Write([]byte("\x1b[?90"))
	vt.Write([]byte("01h"))
	if got := vt.ReplayPreamble(); !strings.Contains(got, "\x1b[?9001h") {
		t.Fatalf("expected win32 input mode in replay preamble, got %q", got)
	}

	// Split right between ESC and '['.
	vt.Write([]byte("\x1b"))
	vt.Write([]byte("[?9001h"))
	if got := vt.ReplayPreamble(); !strings.Contains(got, "\x1b[?9001h") {
		t.Fatalf("expected win32 input mode after ESC/[ split, got %q", got)
	}

	// Sequential toggle within the same chunk: final state wins (disabled).
	vt.Write([]byte("\x1b[?9001h\x1b[?9001l"))
	if got := vt.ReplayPreamble(); strings.Contains(got, "\x1b[?9001h") {
		t.Fatalf("expected win32 input mode cleared after ?9001l, got %q", got)
	}

	// Kitty push / pop / set / bitwise OR (mode 2) / bitwise clear (mode 3) / reset (mode 0).
	vt.Write([]byte("\x1b[>1u\x1b[>7"))
	vt.Write([]byte("u"))
	if got := vt.ReplayPreamble(); !strings.Contains(got, "\x1b[=7;1u") {
		t.Fatalf("expected kitty flags=7 in replay preamble, got %q", got)
	}

	vt.Write([]byte("\x1b[=8;2u"))
	if got := vt.ReplayPreamble(); !strings.Contains(got, "\x1b[=15;1u") {
		t.Fatalf("expected kitty flags=15 after OR mode, got %q", got)
	}

	vt.Write([]byte("\x1b[=2;3u"))
	if got := vt.ReplayPreamble(); !strings.Contains(got, "\x1b[=13;1u") {
		t.Fatalf("expected kitty flags=13 after clear-bits mode, got %q", got)
	}

	vt.Write([]byte("\x1b[<u"))
	if got := vt.ReplayPreamble(); !strings.Contains(got, "\x1b[=1;1u") {
		t.Fatalf("expected kitty flags=1 after pop, got %q", got)
	}

	vt.Write([]byte("\x1b[=0;0u"))
	if got := vt.ReplayPreamble(); strings.Contains(got, "u") {
		t.Fatalf("expected kitty flags cleared after =0;0u, got %q", got)
	}
}

func TestSplitTerminalRows(t *testing.T) {
	v := NewVTGrid(2, 5)
	for _, b := range []byte("old\r\n\x1b]0;title\x1b\\\x1b[?2004h中🙂aB\r\n\r\n\x1b[2;2H!") {
		v.Write([]byte{b})
	}
	_, frame := v.SnapshotWithScrollback(1, 2)
	var s StateSnapshot
	if err := json.Unmarshal(frame[2:], &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Scrollback) != 2 || len(s.Scrollback[0]) != 5 || s.Scrollback[0][0].Char != "中" || s.Scrollback[0][1].Char != "" || s.Scrollback[0][2].Char != "🙂" || s.Scrollback[0][4].Char != "a" || s.Scrollback[1][0].Char != "B" || s.Grid[0][0].Char != " " || s.Grid[1][1].Char != "!" || s.Cursor.Col != 2 || v.ReplayPreamble() != "\x1b[?2004h" {
		t.Fatalf("snapshot %s modes %q", frame[2:], v.ReplayPreamble())
	}
}

func TestAlternateScreenRestoresNormalCursor(t *testing.T) {
	v := NewVTGrid(2, 10)
	v.Write([]byte("shell\x1b[?1049hother"))
	snap, _ := v.Snapshot(1)
	if !snap.AlternateScreen || snap.Grid[0][0].Char != "o" {
		t.Fatalf("alternate %+v", snap)
	}
	v.Write([]byte("\x1b[?1049l!"))
	snap, _ = v.Snapshot(1)
	if snap.AlternateScreen || snap.Grid[0][0].Char != "s" || snap.Grid[0][5].Char != "!" || snap.Cursor.Col != 6 {
		t.Fatalf("normal %+v", snap)
	}
}
