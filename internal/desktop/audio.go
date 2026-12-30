package desktop

import (
	"errors"
	"regexp"
	"strings"
)

type audioCommand func(string, ...string) (string, error)

var sinkID = regexp.MustCompile(`(?m)^id\s+([0-9]+)\b`)
var nodeName = regexp.MustCompile(`(?m)^\s*\*?\s*node\.name\s*=\s*"([^"]+)"`)

func muteOutput(platform string, run audioCommand) (func() error, error) {
	switch platform {
	case "darwin":
		out, err := run("osascript", "-e", "if output muted of (get volume settings) is false then", "-e", "set volume output muted true", "-e", `return "muted"`, "-e", "end if")
		if err != nil || strings.TrimSpace(out) != "muted" {
			return nil, err
		}
		return func() error { _, err := run("osascript", "-e", "set volume output muted false"); return err }, nil
	case "linux":
		inspect, err := run("wpctl", "inspect", "@DEFAULT_AUDIO_SINK@")
		id, name := sinkID.FindStringSubmatch(inspect), nodeName.FindStringSubmatch(inspect)
		if err == nil && id != nil && name != nil {
			volume, err := run("wpctl", "get-volume", id[1])
			state := strings.ToUpper(strings.TrimSpace(volume))
			if err == nil && strings.HasPrefix(state, "VOLUME:") {
				if strings.Contains(state, "[MUTED]") {
					return nil, nil
				}
				if _, err := run("wpctl", "set-mute", id[1], "1"); err != nil {
					return nil, err
				}
				return func() error {
					current, err := run("wpctl", "inspect", id[1])
					now := nodeName.FindStringSubmatch(current)
					if err != nil || now == nil || now[1] != name[1] {
						return errors.New("audio device changed, skipping restore")
					}
					_, err = run("wpctl", "set-mute", id[1], "0")
					return err
				}, nil
			}
		}
		out, err := run("pactl", "get-default-sink")
		if err != nil {
			return nil, err
		}
		sink := strings.TrimSpace(out)
		if sink == "" || strings.HasPrefix(sink, "-") || strings.HasPrefix(sink, "@") || strings.ContainsAny(sink, "\r\n\x00") {
			return nil, errors.New("invalid default audio sink")
		}
		volume, err := run("pactl", "get-sink-mute", sink)
		if err != nil || !strings.EqualFold(strings.TrimSpace(volume), "Mute: no") {
			return nil, err
		}
		if _, err = run("pactl", "set-sink-mute", sink, "1"); err != nil {
			return nil, err
		}
		return func() error { _, err := run("pactl", "set-sink-mute", sink, "0"); return err }, nil
	default:
		return nil, nil
	}
}
