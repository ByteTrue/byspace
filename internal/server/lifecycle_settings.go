package server

import (
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/store"
)

// The daemon's own lifecycle settings: the update preferences, keep-awake and start-at-login.
// They live in its configuration and are read and written through the one configuration channel.
// The view built here carries the resolved settings, so the defaults live in one place and a door
// renders what the daemon reports instead of keeping a settings store of its own.

// The keep-awake levels a daemon acts on: "system" and "display" hold sleep off while agents
// work, "always-system" and "always-display" hold it off continuously, and "off" holds nothing.
// The configuration validates against the same list, so a level the daemon acts on is always one
// the daemon accepts.
const (
	KeepAwakeOff           = store.KeepAwakeOff
	KeepAwakeSystem        = store.KeepAwakeSystem
	KeepAwakeDisplay       = store.KeepAwakeDisplay
	KeepAwakeAlwaysSystem  = store.KeepAwakeAlwaysSystem
	KeepAwakeAlwaysDisplay = store.KeepAwakeAlwaysDisplay
)

// ResolveKeepAwake turns a stored keep-awake level into the level the daemon acts on. Anything
// that is not a level the daemon knows — an absent key, a hand-written typo — is the system level.
func ResolveKeepAwake(stored any) string {
	switch level, _ := stored.(string); level {
	case KeepAwakeOff, KeepAwakeSystem, KeepAwakeDisplay, KeepAwakeAlwaysSystem, KeepAwakeAlwaysDisplay:
		return level
	default:
		return KeepAwakeSystem
	}
}

// ResolveStartAtLogin turns a stored start-at-login preference into the one the daemon acts on.
// It is enabled unless the configuration turns it off.
func ResolveStartAtLogin(stored any) bool {
	if home.DevMode() {
		return false
	}
	enabled, isBool := stored.(bool)
	if !isBool {
		return true
	}
	return enabled
}

// updatePreferencesView is the `update` block the wire carries: every preference resolved, so a
// door renders the daemon's answer rather than resolving defaults of its own.
func updatePreferencesView(prefs UpdatePreferences) map[string]any {
	return map[string]any{
		"autoCheck":            prefs.AutoCheck,
		"autoDownload":         prefs.AutoDownload,
		"idleAutoRestart":      prefs.IdleAutoRestart,
		"checkIntervalMinutes": prefs.CheckInterval / time.Minute,
	}
}

// withLifecycleSettingsView replaces the stored lifecycle settings with the resolved ones.
func withLifecycleSettingsView(cfg map[string]any) map[string]any {
	stored, _ := cfg["update"].(map[string]any)
	cfg["update"] = updatePreferencesView(ResolveUpdatePreferences(stored))
	cfg["keepAwake"] = ResolveKeepAwake(cfg["keepAwake"])
	cfg["startAtLogin"] = ResolveStartAtLogin(cfg["startAtLogin"])
	return cfg
}

// SetStartAtLoginApplier installs the executor that registers BySpace to start at login.
//
// The daemon owns the preference; the registration itself stays where it is, and a process that
// constructs a server without an executor — a test, an offline command — leaves the machine alone.
func (s *Server) SetStartAtLoginApplier(apply store.LoginChange) {
	s.startAtLoginMu.Lock()
	s.startAtLoginApplier = apply
	s.startAtLoginMu.Unlock()
}

// applyStartAtLogin makes the machine's login registration match a preference.
func (s *Server) applyStartAtLogin(enabled bool, persist func() error) error {
	s.startAtLoginMu.Lock()
	apply := s.startAtLoginApplier
	s.startAtLoginMu.Unlock()
	if apply == nil {
		return persist()
	}
	return apply(enabled, persist)
}

// ApplyStartAtLogin makes the machine's login registration match the preference the daemon
// resolves. The daemon applies it when it starts, so a home that never wrote the setting gets the
// registration it reports instead of a default on paper, and a reload applies it again.
func (s *Server) ApplyStartAtLogin() error {
	cfg, err := s.store.LoadDaemonConfigChecked()
	if err != nil {
		return err
	}
	return s.applyStartAtLogin(ResolveStartAtLogin(cfg["startAtLogin"]), func() error { return nil })
}
