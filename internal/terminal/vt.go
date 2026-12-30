package terminal

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// Cell represents a single character cell in the virtual terminal grid.
type Cell struct {
	sgr  string
	Char string `json:"char"`
	Fg   int    `json:"fg,omitempty"`
	Bg   int    `json:"bg,omitempty"`
	Bold bool   `json:"bold,omitempty"`
}

// Cursor represents the terminal cursor position and visibility in TerminalStateSchema.
type Cursor struct {
	Row    int  `json:"row"`
	Col    int  `json:"col"`
	Hidden bool `json:"hidden,omitempty"`
}

// StateSnapshot mirrors TerminalStateSchema in @bytetrue/protocol/messages sent via OpcodeSnapshot (0x04).
type StateSnapshot struct {
	Rows              int          `json:"rows"`
	Cols              int          `json:"cols"`
	Grid              [][]Cell     `json:"grid"`
	Scrollback        [][]Cell     `json:"scrollback"`
	GridWrapped       []bool       `json:"gridWrapped"`
	ScrollbackWrapped []bool       `json:"scrollbackWrapped"`
	Cursor            Cursor       `json:"cursor"`
	AlternateScreen   bool         `json:"-"`
	BracketedPaste    bool         `json:"-"`
	ApplicationKeys   bool         `json:"-"`
	MouseTracking     bool         `json:"-"`
	ReplayPreamble    string       `json:"replayPreamble,omitempty"`
	PendingBytes      []byte       `json:"pendingBytes,omitempty"`
	NormalScreen      *savedScreen `json:"normalScreen,omitempty"`
}

// VTGrid maintains a lightweight pure-Go virtual terminal screen buffer and input mode tracker.
type VTGrid struct {
	sgr                string
	mu                 sync.Mutex
	rows               int
	cols               int
	cursorX            int
	cursorY            int
	cursorVisible      bool
	alternateScreen    bool
	normal             *savedScreen
	bracketedPaste     bool
	applicationKeys    bool
	mouseTracking      bool
	win32InputMode     bool
	kittyKeyboardFlags int
	kittyKeyboardStack []int
	grid               [][]Cell
	wrapped            []bool
	history            []screenRow
	historyCells       int
	pending            []byte
}

// NewVTGrid creates a virtual terminal screen buffer of the given dimensions.
func NewVTGrid(rows, cols int) *VTGrid {
	if rows <= 0 {
		rows = 24
	}
	if cols <= 0 {
		cols = 80
	}
	v := &VTGrid{
		rows:          rows,
		cols:          cols,
		cursorVisible: true,
	}
	v.resetGridLocked()
	return v
}

func (v *VTGrid) resetGridLocked() {
	v.wrapped = make([]bool, v.rows)
	v.grid = make([][]Cell, v.rows)
	for r := 0; r < v.rows; r++ {
		v.grid[r] = make([]Cell, v.cols)
		for c := 0; c < v.cols; c++ {
			v.grid[r][c] = Cell{Char: " "}
		}
	}
	v.cursorX = 0
	v.cursorY = 0
}

// Size reports the grid dimensions under the write lock.
func (v *VTGrid) Size() (rows, cols int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.rows, v.cols
}

func (v *VTGrid) Resize(rows, cols int) {
	if rows <= 0 || cols <= 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.resizeLocked(rows, cols)
}

func (v *VTGrid) resizeLocked(rows, cols int) {
	newGrid := make([][]Cell, rows)
	for r := 0; r < rows; r++ {
		newGrid[r] = make([]Cell, cols)
		for c := 0; c < cols; c++ {
			if r < len(v.grid) && c < len(v.grid[r]) {
				newGrid[r][c] = v.grid[r][c]
			} else {
				newGrid[r][c] = Cell{Char: " "}
			}
		}
	}
	v.rows = rows
	v.cols = cols
	v.grid = newGrid
	flags := make([]bool, rows)
	copy(flags, v.wrapped)
	v.wrapped = flags
	if v.cursorX >= cols {
		v.cursorX = cols - 1
	}
	if v.cursorY >= rows {
		v.cursorY = rows - 1
	}
}

// Write feeds raw PTY output bytes into the virtual terminal state machine.
func (v *VTGrid) Write(data []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()

	for _, b := range data {
		if len(v.pending) == 0 && b < utf8.RuneSelf && b != 27 {
			v.putLocked(rune(b))
			continue
		}
		v.pending = append(v.pending, b)
		if v.pending[0] != 27 {
			if !utf8.FullRune(v.pending) {
				continue
			}
			for len(v.pending) > 0 && utf8.FullRune(v.pending) {
				r, n := utf8.DecodeRune(v.pending)
				v.pending = v.pending[n:]
				v.putLocked(r)
			}
			continue
		}
		n := len(v.pending)
		if n < 2 {
			continue
		}
		switch v.pending[1] {
		case '[':
			if n >= 4096 {
				v.pending = v.pending[:2]
				continue
			}
			if n == 2 || b < 0x40 || b > 0x7e {
				continue
			}
			v.csiLocked(string(v.pending))
		case ']', 'P', '^', '_', 'X':
			if b != 7 && !(b == '\\' && v.pending[n-2] == 27) {
				if n >= 4096 {
					v.pending = v.pending[:2]
					v.pending = append(v.pending, b)
				}
				continue
			}
		case '(', ')', '#', '%':
			if n == 2 {
				continue
			}
		}
		v.pending = v.pending[:0]
	}
}

func (v *VTGrid) csiLocked(seq string) {
	final := seq[len(seq)-1]
	if final == 'h' || final == 'l' || final == 'u' {
		v.trackModesLocked(seq)
		return
	}
	args := strings.Split(seq[2:len(seq)-1], ";")
	n, _ := strconv.Atoi(args[0])
	step := min(max(n, 1), max(v.rows, v.cols))
	switch final {
	case 'm':
		if seq == "\x1b[0m" || seq == "\x1b[m" {
			v.sgr = ""
		} else if len(seq) <= 64 {
			v.sgr = seq
		}
	case 'H', 'f':
		col := 1
		if len(args) > 1 {
			col, _ = strconv.Atoi(args[1])
		}
		v.cursorX = min(max(col, 1), v.cols) - 1
		v.cursorY = min(step, v.rows) - 1
	case 'G':
		v.cursorX = min(step, v.cols) - 1
	case 'd':
		v.cursorY = min(step, v.rows) - 1
	case 'A':
		v.cursorY = max(0, v.cursorY-step)
	case 'B':
		v.cursorY = min(v.rows-1, v.cursorY+step)
	case 'C':
		v.cursorX = min(v.cols-1, v.cursorX+step)
	case 'D':
		v.cursorX = max(0, v.cursorX-step)
	case 'J', 'K':
		if final == 'J' && n == 3 {
			v.history = nil
			v.historyCells = 0
			return
		}
		for y, row := range v.grid {
			if final == 'K' && y != v.cursorY {
				continue
			}
			for x := range row {
				offset := (y-v.cursorY)*v.cols + x - v.cursorX
				if n == 2 || n == 0 && offset >= 0 || n == 1 && offset <= 0 {
					row[x] = Cell{Char: " "}
				}
			}
			if n == 2 || n == 0 && y >= v.cursorY {
				v.wrapped[y] = false
			}
		}
	}
}

func (v *VTGrid) putLocked(ch rune) {
	switch ch {
	case '\r':
		v.cursorX = 0
	case '\n', '\v', '\f':
		v.lineFeedLocked()
	case '\b':
		v.cursorX = max(0, v.cursorX-1)
	case '\t':
		v.cursorX = min(v.cols-1, (v.cursorX+8)&^7)
	default:
		if ch < 32 || ch == 127 {
			return
		}
		w := 1
		if ch >= 128 {
			if unicode.Is(unicode.Mn, ch) || ch == 0x200d {
				x := v.cursorX - 1
				if x > 0 && v.grid[v.cursorY][x].Char == "" {
					x--
				}
				if x >= 0 && len(v.grid[v.cursorY][x].Char) < 32 {
					v.grid[v.cursorY][x].Char += string(ch)
				}
				return
			}
			kind := width.LookupRune(ch).Kind()
			if v.cols > 1 && (kind == width.EastAsianWide || kind == width.EastAsianFullwidth) {
				w = 2
			}
		}
		if v.cursorX+w > v.cols {
			v.wrapped[v.cursorY] = true
			v.cursorX = 0
			v.lineFeedLocked()
		}
		row := v.grid[v.cursorY]
		row[v.cursorX] = Cell{Char: string(ch), sgr: v.sgr}
		if w == 2 {
			row[v.cursorX+1] = Cell{}
		}
		v.cursorX += w
	}
}

type screenRow struct {
	cells   []Cell
	wrapped bool
}

const MaxScrollbackRows = 1000
const maxHistoryCells = 128 * 1024

func (v *VTGrid) lineFeedLocked() {
	if v.cursorY+1 < v.rows {
		v.cursorY++
		return
	}
	if !v.alternateScreen {
		v.history = append(v.history, screenRow{v.grid[0], v.wrapped[0]})
		v.historyCells += len(v.grid[0])
		for len(v.history) > MaxScrollbackRows || v.historyCells > maxHistoryCells {
			v.historyCells -= len(v.history[0].cells)
			v.history[0] = screenRow{}
			v.history = v.history[1:]
		}
	}
	copy(v.grid, v.grid[1:])
	copy(v.wrapped, v.wrapped[1:])
	v.wrapped[v.rows-1] = false
	row := make([]Cell, v.cols)
	for i := range row {
		row[i].Char = " "
	}
	v.grid[v.rows-1] = row
}

func (v *VTGrid) trackModesLocked(s string) {
	if strings.HasPrefix(s, "\x1b[?") && (strings.HasSuffix(s, "h") || strings.HasSuffix(s, "l")) {
		enabled := strings.HasSuffix(s, "h")
		for _, mode := range strings.Split(s[3:len(s)-1], ";") {
			switch mode {
			case "1":
				v.applicationKeys = enabled
			case "9001":
				v.win32InputMode = enabled
			case "2004":
				v.bracketedPaste = enabled
			case "25":
				v.cursorVisible = !enabled
			case "1000", "1002", "1003", "1006":
				v.mouseTracking = enabled
			case "1049", "1047", "47":
				if enabled == v.alternateScreen {
					continue
				}
				v.alternateScreen = enabled
				if enabled {
					v.normal = &savedScreen{v.grid, v.wrapped, Cursor{Col: v.cursorX, Row: v.cursorY}}
					v.resetGridLocked()
				} else {
					v.grid, v.wrapped = v.normal.Grid, v.normal.Wrapped
					v.cursorX, v.cursorY = v.normal.Cursor.Col, v.normal.Cursor.Row
					v.normal = nil
					if len(v.grid) != v.rows || len(v.grid[0]) != v.cols {
						v.resizeLocked(v.rows, v.cols)
					}
				}
			}
		}
	}
	if len(s) >= 4 && strings.HasSuffix(s, "u") && strings.ContainsAny(s[2:3], "><=") {
		v.applyKittyKeyboardModeLocked(s[2:3], s[3:len(s)-1])
	}
}

type savedScreen struct {
	Grid    [][]Cell `json:"grid"`
	Wrapped []bool   `json:"wrapped"`
	Cursor  Cursor   `json:"cursor"`
}

func (v *VTGrid) applyKittyKeyboardModeLocked(prefix, params string) {
	parts := strings.Split(params, ";")
	parseOptInt := func(idx int) (int, bool) {
		if idx >= len(parts) || parts[idx] == "" {
			return 0, false
		}
		n, err := strconv.Atoi(parts[idx])
		if err != nil || n < 0 {
			return 0, false
		}
		return n, true
	}
	switch prefix {
	case ">":
		if len(v.kittyKeyboardStack) >= 64 {
			v.kittyKeyboardStack = v.kittyKeyboardStack[1:]
		}
		v.kittyKeyboardStack = append(v.kittyKeyboardStack, v.kittyKeyboardFlags)
		flags, ok := parseOptInt(0)
		if !ok {
			flags = 1
		}
		v.kittyKeyboardFlags = flags
	case "=":
		flags, _ := parseOptInt(0)
		mode, ok := parseOptInt(1)
		if !ok {
			mode = 1
		}
		switch mode {
		case 0:
			v.kittyKeyboardFlags = 0
		case 2:
			v.kittyKeyboardFlags |= flags
		case 3:
			v.kittyKeyboardFlags &^= flags
		default:
			v.kittyKeyboardFlags = flags
		}
	case "<":
		count, ok := parseOptInt(0)
		if !ok || count < 1 {
			count = 1
		}
		count = min(count, len(v.kittyKeyboardStack)+1)
		for i := 0; i < count; i++ {
			if n := len(v.kittyKeyboardStack); n > 0 {
				v.kittyKeyboardFlags = v.kittyKeyboardStack[n-1]
				v.kittyKeyboardStack = v.kittyKeyboardStack[:n-1]
			} else {
				v.kittyKeyboardFlags = 0
			}
		}
	}
}

// ReplayPreamble returns the ANSI sequence needed to restore active DEC private modes on reconnect.
func (v *VTGrid) ReplayPreamble() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.replayPreambleLocked(false)
}

func (v *VTGrid) replayPreambleLocked(includeStack bool) string {
	var sb strings.Builder
	if v.alternateScreen {
		sb.WriteString("\x1b[?1049h")
	}
	if v.bracketedPaste {
		sb.WriteString("\x1b[?2004h")
	}
	if v.applicationKeys {
		sb.WriteString("\x1b[?1h")
	}
	if v.mouseTracking {
		sb.WriteString("\x1b[?1000h\x1b[?1006h")
	}
	if !v.cursorVisible {
		sb.WriteString("\x1b[?25l")
	}
	if includeStack && len(v.kittyKeyboardStack) > 0 {
		// Restore previous flags as well as the top, so a later pop is exact.
		fmt.Fprintf(&sb, "\x1b[=%d;1u", v.kittyKeyboardStack[0])
		for _, flags := range v.kittyKeyboardStack[1:] {
			fmt.Fprintf(&sb, "\x1b[>%du", flags)
		}
		fmt.Fprintf(&sb, "\x1b[>%du", v.kittyKeyboardFlags)
	} else if v.kittyKeyboardFlags > 0 {
		fmt.Fprintf(&sb, "\x1b[=%d;1u", v.kittyKeyboardFlags)
	}
	if v.win32InputMode {
		sb.WriteString("\x1b[?9001h")
	}
	return sb.String()
}

// Snapshot returns a serializable StateSnapshot and its encoded OpcodeSnapshot (0x04) frame.
// SnapshotWithScrollback emits the snapshot bounded to the last `scrollbackLines` rows of
// scrollback plus the visible grid.
//
// Ported from extractScrollback: a reconnect only needs enough context to look continuous, not
// the entire history, which is what makes "visible-snapshot" cheaper than a full one.
func (v *VTGrid) SnapshotWithScrollback(slot uint8, scrollbackLines int) (StateSnapshot, []byte) {
	snap := v.snapshot(scrollbackLines)
	return snap, snap.frame(slot)
}

func (v *VTGrid) Snapshot(slot uint8) (StateSnapshot, []byte) {
	return v.SnapshotWithScrollback(slot, MaxScrollbackRows)
}

// SnapshotFrame pairs one screen with its publication watermark. Encoding and
// transport happen outside both locks, so a slow viewer cannot hold up the PTY.
func (s *Session) SnapshotFrame(slot uint8, lines int) ([]byte, int64) {
	if s.worker != nil {
		r, err := s.worker.call(request{Op: "snapshot", Slot: slot, Lines: lines})
		if err != nil {
			return nil, 0
		}
		return r.Bytes, r.Revision
	}
	s.mu.Lock()
	rev := s.revision
	snap := s.vt.snapshot(lines)
	s.mu.Unlock()
	return snap.frame(slot), rev
}

func (v *VTGrid) snapshot(limit int) StateSnapshot {
	v.mu.Lock()
	defer v.mu.Unlock()
	limit = max(limit, 0)
	grid := make([][]Cell, v.rows)
	for r := 0; r < v.rows; r++ {
		cells := make([]Cell, v.cols)
		copy(cells, v.grid[r])
		grid[r] = cells
	}
	snap := StateSnapshot{
		Rows:              v.rows,
		Cols:              v.cols,
		Grid:              grid,
		Scrollback:        [][]Cell{},
		GridWrapped:       append([]bool(nil), v.wrapped...),
		ScrollbackWrapped: []bool{},
		Cursor: Cursor{
			Row:    v.cursorY,
			Col:    v.cursorX,
			Hidden: !v.cursorVisible,
		},
		AlternateScreen: v.alternateScreen,
		BracketedPaste:  v.bracketedPaste,
		ApplicationKeys: v.applicationKeys,
		MouseTracking:   v.mouseTracking,
		ReplayPreamble:  v.replayPreambleLocked(true),
	}
	for _, r := range v.history[max(0, len(v.history)-limit):] {
		snap.Scrollback = append(snap.Scrollback, append([]Cell(nil), r.cells...))
		snap.ScrollbackWrapped = append(snap.ScrollbackWrapped, r.wrapped)
	}
	snap.PendingBytes = append([]byte(nil), v.pending...)
	if v.normal != nil {
		normal := *v.normal
		normal.Wrapped = append([]bool(nil), normal.Wrapped...)
		normal.Grid = make([][]Cell, len(v.normal.Grid))
		for i, row := range v.normal.Grid {
			normal.Grid[i] = append([]Cell(nil), row...)
		}
		snap.NormalScreen = &normal
	}
	return snap
}

func (snap StateSnapshot) frame(slot uint8) []byte {
	payload, _ := json.Marshal(snap)
	return EncodeFrame(OpcodeSnapshot, slot, payload)
}

// ValidateActivityToken performs a constant-time comparison of a terminal activity token.
func (s *Session) ValidateActivityToken(candidate string) bool {
	if s == nil || s.ActivityToken == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(s.ActivityToken), []byte(candidate)) == 1
}
