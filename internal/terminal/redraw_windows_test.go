package terminal

import (
	"bytes"
	"strings"
	"testing"
)

// ConPTY paints the entire resized screen, including the empty rows below
// the prompt. A second viewer keeps its smaller local grid.
func TestConsoleRedraw(t *testing.T) {
	small := Size{Cols: 100, Rows: 12}
	v, err := newVT(small, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	frame := []byte("\x1b[?25l\x1b[8;65;235t\x1b[HQA_你好\x1b[K\r\nprompt>" + strings.Repeat("\x1b[K\r\n", 63) + "\x1b[K\x1b[2;8H\x1b[?25h")
	d := &console{}
	d.redraw.begin(65)
	// A pipe read can end anywhere, including inside a CSI or a UTF-8 code point.
	for i := range frame {
		v.feed(d.observerOutput(frame[i:i+1]), small)
	}
	snap, err := v.snapshot(0, false)
	if err != nil {
		t.Fatal(err)
	}
	if snap.History != 0 || !bytes.Contains(snap.Bytes, []byte("QA_你好")) || !bytes.Contains(snap.Bytes, []byte("prompt>")) {
		t.Fatalf("redraw scrolled the observer: history=%d, screen=%q", snap.History, snap.Bytes)
	}
}

func TestConsoleRedrawBoundaries(t *testing.T) {
	const line = "a\x1b[K\r\n"
	const header = "\x1b[?25l\x1b[H"
	const end = "\x1b[?25h"
	d := &console{}
	// An application's own cursor movement outside a resize must pass through.
	if got := string(d.observerOutput([]byte(header + line + end))); got != header+line+end {
		t.Fatalf("changed ordinary output: %q", got)
	}
	d.redraw.begin(65)
	frame := []byte(header + line + end + line)
	got := d.observerOutput(frame)
	if string(got) != header+"a\x1b[K\r\x1b[B"+end+line {
		t.Fatalf("changed output after repaint: %q", got)
	}
	if string(frame) != header+line+end+line {
		t.Fatal("modified the size owner's output")
	}
	d.redraw.begin(65)
	if got := string(d.observerOutput([]byte("\x1b[H" + line))); got != "\x1b[H"+line {
		t.Fatalf("changed unrelated cursor movement: %q", got)
	}
}
