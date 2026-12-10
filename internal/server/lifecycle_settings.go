package server

import (
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

// The daemon's own lifecycle settings: the update preferences, keep-awake and start-at-login.
// They live in its configuration and are read and written through the one configuration channel.
// The view built here carries the resolved settings, so the defaults live in one place and a door
// renders what the daemon reports instead of keeping a settings store of its own.

// The keep-awake levels a daemon acts on: "system" holds system sleep off while agents work and
// lets the display dim, "display" holds both, and "off" holds nothing. The configuration validates
// against the same list, so a level the daemon acts on is always one the daemon accepts.
const (
	KeepAwakeOff     = store.KeepAwakeOff
	KeepAwakeSystem  = store.KeepAwakeSystem
	KeepAwakeDisplay = store.KeepAwakeDisplay
)

// ResolveKeepAwake turns a stored keep-awake level into the level the daemon acts on. Anything
// that is not a level the daemon knows — an absent key, a hand-written typo — is the system level.
func ResolveKeepAwake(stored any) string {
	switch level, _ := stored.(string); level {
	case KeepAwakeOff, KeepAwakeDisplay:
		return level
	default:
		return KeepAwakeSystem
	}
}

// ResolveStartAtLogin turns a stored start-at-login preference into the one the daemon acts on.
// It is enabled unless the configuration turns it off.
func ResolveStartAtLogin(stored any) bool {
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
func (s *Server) SetStartAtLoginApplier(apply func(enabled bool) error) {
	s.startAtLoginMu.Lock()
	s.startAtLoginApplier = apply
	s.startAtLoginMu.Unlock()
}

// applyStartAtLogin makes the machine's login registration match a preference.
func (s *Server) applyStartAtLogin(enabled bool) error {
	s.startAtLoginMu.Lock()
	apply := s.startAtLoginApplier
	s.startAtLoginMu.Unlock()
	if apply == nil {
		return nil
	}
	return apply(enabled)
}

// applyStoredStartAtLogin makes the machine's login registration match the preference the stored
// configuration states, which is what a reload of a hand-edited config.json asks for. A
// configuration that says nothing about it leaves the machine alone: the daemon reports the
// default without touching a registration nobody asked for.
func (s *Server) applyStoredStartAtLogin() error {
	stated, isBool := s.store.LoadDaemonConfig()["startAtLogin"].(bool)
	if !isBool {
		return nil
	}
	return s.applyStartAtLogin(stated)
}
