//go:build windows || (desktop && cgo && ((linux && amd64) || (darwin && arm64)))

package desktop

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const chromeFile = "window-chrome.json"

// Keep the first-paint cache independent from desktop preferences. Persist
// only opaque surface colors supplied by the existing updateChrome event.
type startupChrome struct {
	Version              int    `json:"version"`
	Appearance           string `json:"appearance"`
	BackgroundColor      string `json:"backgroundColor"`
	DarkBackgroundColor  string `json:"darkBackgroundColor,omitempty"`
	LightBackgroundColor string `json:"lightBackgroundColor,omitempty"`
}

func opaqueRGB(s string) (application.RGBA, bool) {
	if len(s) != 7 || s[0] != '#' {
		return application.RGBA{}, false
	}
	c, err := strconv.ParseUint(s[1:], 16, 24)
	return application.NewRGB(uint8(c>>16), uint8(c>>8), uint8(c)), err == nil
}

func (c startupChrome) valid() bool {
	if c.Version != 1 || (c.Appearance != "system" && c.Appearance != "dark" && c.Appearance != "light") {
		return false
	}
	for _, s := range []string{c.BackgroundColor, c.DarkBackgroundColor, c.LightBackgroundColor} {
		if _, ok := opaqueRGB(s); s != "" && !ok {
			return false
		}
	}
	return true
}

func (h *Host) rememberChrome(c startupChrome) error {
	c.Version = 1
	if !c.valid() || h.preferenceWarning != "" {
		return nil
	}
	return save(h.home, chromeFile, c)
}

func (h *Host) loadChrome() (startupChrome, bool) {
	var c startupChrome
	f, err := os.Open(filepath.Join(h.home, chromeFile))
	if err != nil {
		return c, false
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1025))
	ok := err == nil && len(raw) <= 1024 && json.Unmarshal(raw, &c) == nil && c.valid()
	return c, ok
}

func (h *Host) startupColor(dark bool) application.RGBA {
	if c, ok := h.loadChrome(); ok {
		value := c.BackgroundColor
		if c.Appearance == "system" {
			value = c.LightBackgroundColor
			if dark {
				value = c.DarkBackgroundColor
			}
		} else {
			dark = c.Appearance == "dark"
		}
		if rgb, ok := opaqueRGB(value); ok {
			return rgb
		}
	}
	if dark {
		return application.NewRGB(0, 0, 0)
	}
	return application.NewRGB(255, 255, 255)
}
