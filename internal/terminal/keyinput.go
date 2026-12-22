package terminal

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// KeyInput describes one logical terminal key press.
type KeyInput struct {
	Key   string
	Ctrl  bool
	Alt   bool
	Shift bool
	Meta  bool
}

// InputModeState is the terminal input mode the peer has enabled.
type InputModeState struct {
	KittyKeyboardFlags    int
	Win32InputMode        bool
	ApplicationCursorKeys bool
	BracketedPaste        bool
}

// KeyInputEncodingOptions supplies the active input mode when encoding a key.
type KeyInputEncodingOptions struct {
	InputMode InputModeState
}

const (
	win32LeftAltPressed  = 0x0002
	win32LeftCtrlPressed = 0x0008
	win32ShiftPressed    = 0x0010
)

// InputModeState reports the currently active input modes tracked by the VT grid.
func (v *VTGrid) InputModeState() InputModeState {
	v.mu.Lock()
	defer v.mu.Unlock()
	return InputModeState{
		KittyKeyboardFlags:    v.kittyKeyboardFlags,
		Win32InputMode:        v.win32InputMode,
		ApplicationCursorKeys: v.applicationKeys,
		BracketedPaste:        v.bracketedPaste,
	}
}

// ParseInputModePreamble extracts the input modes restored by a replay preamble.
func ParseInputModePreamble(preamble string) InputModeState {
	if preamble == "" {
		return InputModeState{}
	}
	v := NewVTGrid(24, 80)
	v.Write([]byte(preamble))
	return v.InputModeState()
}

func modifierParam(input KeyInput) int {
	value := 1
	if input.Shift {
		value++
	}
	if input.Alt {
		value += 2
	}
	if input.Ctrl {
		value += 4
	}
	if input.Meta {
		value += 8
	}
	return value
}

func win32ControlKeyState(input KeyInput) int {
	value := 0
	if input.Shift {
		value += win32ShiftPressed
	}
	if input.Ctrl {
		value += win32LeftCtrlPressed
	}
	if input.Alt {
		value += win32LeftAltPressed
	}
	return value
}

func shouldUseWin32InputMode(input KeyInput, options KeyInputEncodingOptions) bool {
	if !options.InputMode.Win32InputMode {
		return false
	}
	return input.Shift || input.Ctrl || input.Alt
}

func shouldUseKittyKeyboardMode(input KeyInput, options KeyInputEncodingOptions) bool {
	if options.InputMode.KittyKeyboardFlags <= 0 {
		return false
	}
	return input.Shift || input.Ctrl || input.Alt || input.Meta
}

func encodeWin32EnterKeyInput(input KeyInput) string {
	return fmt.Sprintf("\x1b[13;28;13;1;%d;1_", win32ControlKeyState(input))
}

func applyAltLikePrefix(sequence string, input KeyInput) string {
	if input.Alt {
		return "\x1b" + sequence
	}
	return sequence
}

func ctrlSymbolCode(char string) (string, bool) {
	switch char {
	case " ", "@", "2":
		return "\x00", true
	case "[", "3":
		return "\x1b", true
	case "\\", "4":
		return "\x1c", true
	case "]", "5":
		return "\x1d", true
	case "^", "6":
		return "\x1e", true
	case "_", "/", "7":
		return "\x1f", true
	case "8", "?":
		return "\x7f", true
	default:
		return "", false
	}
}

func encodeCtrlChar(char string, input KeyInput) string {
	upper := strings.ToUpper(char)
	if len(upper) == 1 && upper[0] >= 'A' && upper[0] <= 'Z' {
		return applyAltLikePrefix(string(rune(upper[0]-64)), input)
	}
	if symbol, ok := ctrlSymbolCode(char); ok {
		return applyAltLikePrefix(symbol, input)
	}
	if utf8.RuneCountInString(char) == 1 {
		r, _ := utf8.DecodeRuneInString(char)
		return applyAltLikePrefix(string(rune(r&0x1f)), input)
	}
	return applyAltLikePrefix(char, input)
}

func encodePrintableKey(input KeyInput) string {
	char := input.Key
	if input.Shift {
		char = strings.ToUpper(char)
	}
	if input.Ctrl {
		return encodeCtrlChar(char, input)
	}
	return applyAltLikePrefix(char, input)
}

func csiWithModifier(finalByte string, input KeyInput) string {
	mod := modifierParam(input)
	if mod == 1 {
		return "\x1b[" + finalByte
	}
	return fmt.Sprintf("\x1b[1;%d%s", mod, finalByte)
}

func ss3WithModifier(finalByte string, input KeyInput) string {
	if modifierParam(input) == 1 {
		return "\x1bO" + finalByte
	}
	return csiWithModifier(finalByte, input)
}

func csiTilde(base int, input KeyInput) string {
	mod := modifierParam(input)
	if mod == 1 {
		return fmt.Sprintf("\x1b[%d~", base)
	}
	return fmt.Sprintf("\x1b[%d;%d~", base, mod)
}

func encodeFunctionKey(key string, input KeyInput) (string, bool) {
	switch key {
	case "F1":
		if modifierParam(input) == 1 {
			return "\x1bOP", true
		}
		return csiWithModifier("P", input), true
	case "F2":
		if modifierParam(input) == 1 {
			return "\x1bOQ", true
		}
		return csiWithModifier("Q", input), true
	case "F3":
		if modifierParam(input) == 1 {
			return "\x1bOR", true
		}
		return csiWithModifier("R", input), true
	case "F4":
		if modifierParam(input) == 1 {
			return "\x1bOS", true
		}
		return csiWithModifier("S", input), true
	case "F5":
		return csiTilde(15, input), true
	case "F6":
		return csiTilde(17, input), true
	case "F7":
		return csiTilde(18, input), true
	case "F8":
		return csiTilde(19, input), true
	case "F9":
		return csiTilde(20, input), true
	case "F10":
		return csiTilde(21, input), true
	case "F11":
		return csiTilde(23, input), true
	case "F12":
		return csiTilde(24, input), true
	default:
		return "", false
	}
}

func encodeArrowKey(finalByte string, input KeyInput, options KeyInputEncodingOptions) string {
	if options.InputMode.ApplicationCursorKeys {
		return ss3WithModifier(finalByte, input)
	}
	return csiWithModifier(finalByte, input)
}

func encodeNavigationKey(key string, input KeyInput, options KeyInputEncodingOptions) (string, bool) {
	switch key {
	case "ArrowUp":
		return encodeArrowKey("A", input, options), true
	case "ArrowDown":
		return encodeArrowKey("B", input, options), true
	case "ArrowRight":
		return encodeArrowKey("C", input, options), true
	case "ArrowLeft":
		return encodeArrowKey("D", input, options), true
	case "Home":
		return csiWithModifier("H", input), true
	case "End":
		return csiWithModifier("F", input), true
	case "Insert":
		return csiTilde(2, input), true
	case "Delete":
		return csiTilde(3, input), true
	case "PageUp":
		return csiTilde(5, input), true
	case "PageDown":
		return csiTilde(6, input), true
	default:
		return "", false
	}
}

// EncodeKeyInput encodes a key using the reference terminal key protocol.
func EncodeKeyInput(input KeyInput, options KeyInputEncodingOptions) string {
	key := input.Key
	if key == "" {
		return ""
	}
	if utf8.RuneCountInString(key) == 1 {
		return encodePrintableKey(input)
	}
	switch key {
	case "Enter":
		mod := modifierParam(input)
		if mod > 1 && shouldUseWin32InputMode(input, options) {
			return encodeWin32EnterKeyInput(input)
		}
		if mod > 1 && shouldUseKittyKeyboardMode(input, options) {
			return fmt.Sprintf("\x1b[13;%du", mod)
		}
		return "\r"
	case "Tab":
		if input.Shift && !input.Ctrl && !input.Alt && !input.Meta {
			return "\x1b[Z"
		}
		return applyAltLikePrefix("\t", input)
	case "Backspace":
		return applyAltLikePrefix("\x7f", input)
	case "Escape":
		return "\x1b"
	}
	if nav, ok := encodeNavigationKey(key, input, options); ok {
		return nav
	}
	if fn, ok := encodeFunctionKey(key, input); ok {
		return fn
	}
	return ""
}

// ResolveTerminalKeyToken interprets an MCP key token or literal text.
func ResolveTerminalKeyToken(keys string, literal bool, preamble string) string {
	if literal {
		return keys
	}
	index := 0
	for index+2 <= len(keys) && keys[index+1] == '-' {
		switch keys[index] {
		case 'C', 'M', 'S':
			index += 2
		default:
			goto parsed
		}
	}
parsed:
	modifiers := keys[:index]
	token := keys[index:]
	if token == "" {
		return keys
	}
	aliases := map[string]string{
		"Up":     "ArrowUp",
		"Down":   "ArrowDown",
		"Left":   "ArrowLeft",
		"Right":  "ArrowRight",
		"BSpace": "Backspace",
		"Space":  " ",
	}
	key := token
	if alias, ok := aliases[token]; ok {
		key = alias
	}
	encoded := EncodeKeyInput(KeyInput{
		Key:   key,
		Ctrl:  strings.Contains(modifiers, "C-"),
		Alt:   strings.Contains(modifiers, "M-"),
		Shift: strings.Contains(modifiers, "S-"),
	}, KeyInputEncodingOptions{InputMode: ParseInputModePreamble(preamble)})
	if encoded == "" {
		return keys
	}
	return encoded
}
