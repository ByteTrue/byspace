package desktop

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalPreferenceRecovery(t *testing.T) {
	for _, bad := range []string{`{"releaseChannel":"nightly",`, `{"releaseChannel":"nightly","notifications":{"playSound":4}}`, `null`, `{"updates":{"mode":"unknown"}}`, `{"updates":null}`, `{"daemon":{"manageBuiltInDaemon":null}}`} {
		dir := TempHome(t)
		path := filepath.Join(dir, "desktop.json")
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		h, err := New(dir)
		if err != nil {
			t.Error(err)
			continue
		}
		if h.preferenceWarning == "" {
			t.Error("missing recovery warning")
		}
		if h.settings.Channel != "stable" || h.settings.Updates.Mode != "off" || h.settings.Daemon.Manage || !h.settings.Notifications.PlaySound {
			t.Errorf("unsafe recovery %#v", h.settings)
		}
		w := h.Window(func(any) {})
		const origin = "http://wails.localhost/"
		if _, err = w.Invoke(t.Context(), origin, origin, "patch_desktop_settings", json.RawMessage(`{"notifications":{"playSound":false}}`)); err == nil {
			t.Error("damaged file writable")
		}
		if b, e := os.ReadFile(path); e != nil || string(b) != bad {
			t.Error("original changed")
		}
	}
}

func TestLocalPreferenceRecoverMute(t *testing.T) {
	for _, tc := range []struct {
		sound string
		want  bool
	}{{"false", false}, {"null", true}, {"\"false\"", true}, {"0", true}} {
		dir := TempHome(t)
		path := filepath.Join(dir, "desktop.json")
		bad := `{"notifications":{"playSound":` + tc.sound + `},"updates":{"mode":"unknown"},"daemon":{"manageBuiltInDaemon":true,"keepRunningAfterQuit":true}}`
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		h, e := New(dir)
		if e != nil {
			t.Fatal(e)
		}
		if h.settings.Notifications.PlaySound != tc.want {
			t.Errorf("expected playSound=%t for %s", tc.want, tc.sound)
		}
		if h.preferenceWarning == "" || h.settings.Daemon.Manage || h.settings.Daemon.Keep || h.settings.Updates.Mode != "off" {
			t.Fatal("unsafe recovery")
		}
		const origin = "http://wails.localhost/"
		if _, e = h.Window(func(any) {}).Invoke(t.Context(), origin, origin, "patch_desktop_settings", json.RawMessage(`{"notifications":{"playSound":true}}`)); e == nil {
			t.Fatal("writable")
		}
		if b, e := os.ReadFile(path); e != nil || string(b) != bad {
			t.Fatal("changed file")
		}
	}
}

func TestLocalPreferencePersistence(t *testing.T) {
	dir := TempHome(t)
	h, e := New(dir)
	if e != nil {
		t.Fatal(e)
	}
	const origin = "http://wails.localhost/"
	if _, e = h.Window(func(any) {}).Invoke(t.Context(), origin, origin, "patch_desktop_settings", json.RawMessage(`{"notifications":{"playSound":false}}`)); e != nil {
		t.Fatal(e)
	}
	fresh, e := New(dir)
	if e != nil || fresh.settings.Notifications.PlaySound || fresh.settings.Channel != "stable" || fresh.settings.Updates.Mode != "automatic" {
		t.Fatal("ordinary settings did not persist", e)
	}
}
