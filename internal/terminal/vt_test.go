package terminal

import (
	"strings"
	"testing"
)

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
