package terminal

import (
	"encoding/hex"
	"fmt"
)

// DefaultColors are the opaque sRGB colors presented by the renderer.
type DefaultColors struct {
	Foreground string `json:"foreground"`
	Background string `json:"background"`
	Cursor     string `json:"cursor"`
}

type palette [3]string

var headless = palette{"rgb:e6e6/e6e6/e6e6", "rgb:0b0b/0b0b/0b0b", "rgb:e6e6/e6e6/e6e6"}

func (colors *DefaultColors) resolve() (palette, bool) {
	if colors == nil {
		return palette{}, false
	}
	var p palette
	for i, value := range []string{colors.Foreground, colors.Background, colors.Cursor} {
		if len(value) != 7 || value[0] != '#' {
			return palette{}, false
		}
		rgb, err := hex.DecodeString(value[1:])
		if err != nil {
			return palette{}, false
		}
		p[i] = fmt.Sprintf("rgb:%04x/%04x/%04x", uint16(rgb[0])*257, uint16(rgb[1])*257, uint16(rgb[2])*257)
	}
	return p, true
}

func (s *Session) ApplyPalette(owner string, colors *DefaultColors, intent SizeIntent) bool {
	p, ok := colors.resolve()
	if !ok {
		return false
	}
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if !canApply(owner, s.paletteOwner, intent) {
		return false
	}
	if s.colors != p && !s.setColors(p) {
		return false
	}
	s.paletteOwner = owner
	return true
}

func (s *Session) colorReply(digit byte) string {
	s.deviceMu.Lock()
	defer s.deviceMu.Unlock()
	if s.colors == (palette{}) {
		return headless[digit-'0']
	}
	return s.colors[digit-'0']
}
