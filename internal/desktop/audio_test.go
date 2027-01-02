package desktop

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
)

// No real sound server, system command, or desktop bus is used.
func TestDesktopMuteDeviceRestore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no output mute support")
	}
	for _, tc := range []struct {
		name, platform, inspect, current, volume string
		want                                     string
	}{
		{"wireplumber", "linux", "speaker", "speaker", "Volume: 0.32", "wpctl set-mute 31 1;wpctl set-mute 31 0"},
		{"reused-id", "linux", "speaker", "headset", "Volume: 0.4", "wpctl set-mute 31 1"},
		{"already-muted", "linux", "speaker", "speaker", "Volume: 0.41 [MUTED]", ""},
		{"pulse", "linux", "", "", "Mute: no", "pactl set-sink-mute usb 1;pactl set-sink-mute usb 0"},
		{"pulse-muted", "linux", "", "", "Mute: yes", ""},
		{"mac", "darwin", "", "", "muted", "mute;restore"},
		{"mac-muted", "darwin", "", "", "", "mute"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var actions []string
			run := func(bin string, args ...string) (string, error) {
				cmd := strings.Join(append([]string{bin}, args...), " ")
				switch cmd {
				case "wpctl inspect @DEFAULT_AUDIO_SINK@":
					if tc.inspect == "" {
						return "", errors.New("unavailable")
					}
					return "id 31, type PipeWire:Interface:Node\n  * node.name = \"" + tc.inspect + "\"", nil
				case "wpctl inspect 31":
					return "id 31\n node.name = \"" + tc.current + "\"", nil
				case "wpctl get-volume 31", "pactl get-sink-mute usb":
					return tc.volume, nil
				case "pactl get-default-sink":
					return "usb\n", nil
				}
				if bin == "osascript" {
					if strings.Contains(cmd, "if output muted") {
						actions = append(actions, "mute")
						return tc.volume, nil
					}
					if strings.Contains(cmd, "set volume output muted false") {
						actions = append(actions, "restore")
						return "", nil
					}
				}
				actions = append(actions, cmd)
				return "", nil
			}
			h, err := New(TempHome(t))
			if err != nil {
				t.Fatal(err)
			}
			h.MuteIfUnmuted = func() (func() error, error) { return muteOutput(tc.platform, run) }
			w := h.Window(nil)
			const app = "wails://localhost/"
			if _, err := w.Invoke(t.Context(), app, app, "set_output_mute_desired", json.RawMessage(`{"muted":true}`)); err != nil {
				t.Fatal(err)
			}
			w.Close()
			if got := strings.Join(actions, ";"); got != tc.want {
				t.Fatalf("%s, expected %s", got, tc.want)
			}
		})
	}
}
