package terminal

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	csiInputModeRe           = regexp.MustCompile(`\x1b\[(?:(?P<kittyPrefix>[<>=?]?)(?P<kittyParams>[0-9;]*)u|\?(?P<decParams>[0-9;]*)(?P<decFinal>[hl]))`)
	incompleteCSIInputModeRe = regexp.MustCompile(`\x1b\[[<>=?]?[0-9;]*$`)
	idxKittyPrefix           = csiInputModeRe.SubexpIndex("kittyPrefix")
	idxKittyParams           = csiInputModeRe.SubexpIndex("kittyParams")
	idxDecParams             = csiInputModeRe.SubexpIndex("decParams")
	idxDecFinal              = csiInputModeRe.SubexpIndex("decFinal")
)

// Cell represents a single character cell in the virtual terminal grid.
type Cell struct {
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
	Rows            int      `json:"rows"`
	Cols            int      `json:"cols"`
	Grid            [][]Cell `json:"grid"`
	Scrollback      [][]Cell `json:"scrollback"`
	Cursor          Cursor   `json:"cursor"`
	AlternateScreen bool     `json:"-"`
	BracketedPaste  bool     `json:"-"`
	ApplicationKeys bool     `json:"-"`
	MouseTracking   bool     `json:"-"`
	ReplayPreamble  string   `json:"-"`
}

// VTGrid maintains a lightweight pure-Go virtual terminal screen buffer and input mode tracker.
type VTGrid struct {
	mu                 sync.Mutex
	rows               int
	cols               int
	cursorX            int
	cursorY            int
	cursorVisible      bool
	alternateScreen    bool
	bracketedPaste     bool
	applicationKeys    bool
	mouseTracking      bool
	win32InputMode     bool
	kittyKeyboardFlags int
	kittyKeyboardStack []int
	inputModePending   string
	grid               [][]Cell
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

// Resize adjusts the virtual screen dimensions.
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

	s := string(data)
	// Track DEC private modes (?1h/l, ?2004h/l, ?1000h/l, ?1006h/l, ?1049h/l, ?25h/l)
	v.trackModesLocked(s)

	i := 0
	runes := []rune(s)
	for i < len(runes) {
		ch := runes[i]
		if ch == '\x1b' {
			// Skip CSI / OSC escape sequences when updating printable cells
			i++
			if i >= len(runes) {
				break
			}
			switch runes[i] {
			case '[':
				i++
				for i < len(runes) && (runes[i] < 0x40 || runes[i] > 0x7e) {
					i++
				}
				if i < len(runes) {
					if runes[i] == 'H' || runes[i] == 'J' {
						v.cursorX = 0
						v.cursorY = 0
					}
					i++
				}
			case ']':
				i++
				for i < len(runes) && runes[i] != '\x07' {
					if runes[i] == '\x1b' && i+1 < len(runes) && runes[i+1] == '\\' {
						i++
						break
					}
					i++
				}
				if i < len(runes) {
					i++
				}
			default:
				i++
			}
			continue
		}

		switch ch {
		case '\r':
			v.cursorX = 0
		case '\n':
			v.lineFeedLocked()
		case '\b':
			if v.cursorX > 0 {
				v.cursorX--
			}
		case '\t':
			v.cursorX = (v.cursorX + 8) &^ 7
			if v.cursorX >= v.cols {
				v.cursorX = 0
				v.lineFeedLocked()
			}
		default:
			if ch >= 0x20 {
				if v.cursorX >= v.cols {
					v.cursorX = 0
					v.lineFeedLocked()
				}
				if v.cursorY >= 0 && v.cursorY < v.rows && v.cursorX >= 0 && v.cursorX < v.cols {
					v.grid[v.cursorY][v.cursorX] = Cell{Char: string(ch)}
					v.cursorX++
				}
			}
		}
		i++
	}
}

func (v *VTGrid) lineFeedLocked() {
	if v.cursorY+1 < v.rows {
		v.cursorY++
		return
	}
	copy(v.grid[0:], v.grid[1:])
	last := make([]Cell, v.cols)
	for c := 0; c < v.cols; c++ {
		last[c] = Cell{Char: " "}
	}
	v.grid[v.rows-1] = last
}

func (v *VTGrid) trackModesLocked(s string) {
	if strings.Contains(s, "\x1b[?2004h") {
		v.bracketedPaste = true
	}
	if strings.Contains(s, "\x1b[?2004l") {
		v.bracketedPaste = false
	}
	if strings.Contains(s, "\x1b[?1h") {
		v.applicationKeys = true
	}
	if strings.Contains(s, "\x1b[?1l") {
		v.applicationKeys = false
	}
	if strings.Contains(s, "\x1b[?1049h") {
		v.alternateScreen = true
		v.resetGridLocked()
	}
	if strings.Contains(s, "\x1b[?1049l") {
		v.alternateScreen = false
		v.resetGridLocked()
	}
	if strings.Contains(s, "\x1b[?1000h") || strings.Contains(s, "\x1b[?1002h") || strings.Contains(s, "\x1b[?1003h") || strings.Contains(s, "\x1b[?1006h") {
		v.mouseTracking = true
	}
	if strings.Contains(s, "\x1b[?1000l") || strings.Contains(s, "\x1b[?1002l") || strings.Contains(s, "\x1b[?1003l") {
		v.mouseTracking = false
	}
	if strings.Contains(s, "\x1b[?25l") {
		v.cursorVisible = false
	}
	if strings.Contains(s, "\x1b[?25h") {
		v.cursorVisible = true
	}
	v.trackInputModesLocked(s)
}

func captureGroup(text string, loc []int, group int) (string, bool) {
	start, end := loc[group*2], loc[group*2+1]
	if start < 0 || end < 0 {
		return "", false
	}
	return text[start:end], true
}

// trackInputModesLocked tracks ConPTY win32-input-mode (?9001h/l) and Kitty keyboard protocol
// sequences sequentially across chunk boundaries so snapshot restores keep keyboard encoding in
// sync with the PTY.
func (v *VTGrid) trackInputModesLocked(data string) {
	if data == "" {
		return
	}
	text := v.inputModePending + data
	v.inputModePending = ""
	consumedUntil := 0
	for _, loc := range csiInputModeRe.FindAllStringSubmatchIndex(text, -1) {
		consumedUntil = loc[1]
		if final, ok := captureGroup(text, loc, idxDecFinal); ok {
			params, _ := captureGroup(text, loc, idxDecParams)
			v.applyWin32InputModeLocked(params, final)
			continue
		}
		prefix, _ := captureGroup(text, loc, idxKittyPrefix)
		params, _ := captureGroup(text, loc, idxKittyParams)
		v.applyKittyKeyboardModeLocked(prefix, params)
	}
	tail := text[consumedUntil:]
	if pendingStart := strings.LastIndex(tail, "\x1b["); pendingStart >= 0 {
		pending := tail[pendingStart:]
		if incompleteCSIInputModeRe.MatchString(pending) {
			v.inputModePending = pending
		}
	} else if strings.HasSuffix(tail, "\x1b") {
		v.inputModePending = "\x1b"
	}
}

func (v *VTGrid) applyWin32InputModeLocked(params, final string) {
	for _, part := range strings.Split(params, ";") {
		if part == "9001" {
			v.win32InputMode = final == "h"
		}
	}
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
	return v.replayPreambleLocked()
}

func (v *VTGrid) replayPreambleLocked() string {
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
	if v.kittyKeyboardFlags > 0 {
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
	if scrollbackLines <= 0 {
		return v.Snapshot(slot)
	}
	v.mu.Lock()
	defer v.mu.Unlock()

	snap, frame := v.snapshotLocked(slot)
	if len(snap.Scrollback) > scrollbackLines {
		snap.Scrollback = snap.Scrollback[len(snap.Scrollback)-scrollbackLines:]
	}
	return snap, frame
}

func (v *VTGrid) Snapshot(slot uint8) (StateSnapshot, []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.snapshotLocked(slot)
}

// snapshotLocked builds the snapshot; callers hold v.mu.
func (v *VTGrid) snapshotLocked(slot uint8) (StateSnapshot, []byte) {
	grid := make([][]Cell, v.rows)
	for r := 0; r < v.rows; r++ {
		cells := make([]Cell, v.cols)
		copy(cells, v.grid[r])
		grid[r] = cells
	}
	snap := StateSnapshot{
		Rows:       v.rows,
		Cols:       v.cols,
		Grid:       grid,
		Scrollback: [][]Cell{},
		Cursor: Cursor{
			Row:    v.cursorY,
			Col:    v.cursorX,
			Hidden: !v.cursorVisible,
		},
		AlternateScreen: v.alternateScreen,
		BracketedPaste:  v.bracketedPaste,
		ApplicationKeys: v.applicationKeys,
		MouseTracking:   v.mouseTracking,
		ReplayPreamble:  v.replayPreambleLocked(),
	}
	payload, _ := json.Marshal(snap)
	return snap, EncodeFrame(OpcodeSnapshot, slot, payload)
}

// ValidateActivityToken performs a constant-time comparison of a terminal activity token.
func (s *Session) ValidateActivityToken(candidate string) bool {
	if s == nil || s.ActivityToken == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(s.ActivityToken), []byte(candidate)) == 1
}
