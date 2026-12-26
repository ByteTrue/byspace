package server

import (
	"context"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/selfupdate"
)

// The daemon's own update cadence: the periodic check it runs for itself and the idle watcher
// that hands a pending restart to the process owner as soon as nothing is busy.

// updateWatchInterval is how often the cadence wakes.
const updateWatchInterval = 5 * time.Second

// updateSettleWindow is how long nothing may be busy before a pending restart is handed off.
const updateSettleWindow = 10 * time.Second

// defaultUpdateCheckInterval is how often the daemon looks for a new release unless its
// configuration says otherwise.
const defaultUpdateCheckInterval = 6 * time.Hour

// updateRunTimeout bounds one scheduled check or install.
const updateRunTimeout = 10 * time.Minute

// UpdatePreferences are the daemon's own update preferences. They live in its configuration and
// are read on every pass, so a change takes effect without a restart.
type UpdatePreferences struct {
	AutoCheck       bool
	AutoDownload    bool
	IdleAutoRestart bool
	CheckInterval   time.Duration
}

// configuredUpdatePreferences reads the `update` block of the daemon configuration.
func (s *Server) configuredUpdatePreferences() UpdatePreferences {
	stored, _ := s.store.LoadDaemonConfig()["update"].(map[string]any)
	return ResolveUpdatePreferences(stored)
}

// ResolveUpdatePreferences turns a stored `update` block into the preferences the daemon acts on.
// Every preference is on unless the configuration turns it off. A door that renders preferences
// reads the configuration through the one channel and resolves it here, so the defaults live in
// one place.
func ResolveUpdatePreferences(stored map[string]any) UpdatePreferences {
	prefs := UpdatePreferences{
		AutoCheck:       true,
		AutoDownload:    true,
		IdleAutoRestart: true,
		CheckInterval:   defaultUpdateCheckInterval,
	}
	if home.DevMode() {
		prefs.AutoCheck = false
		prefs.AutoDownload = false
		prefs.IdleAutoRestart = false
		return prefs
	}
	if stored == nil {
		return prefs
	}
	if value, ok := stored["autoCheck"].(bool); ok {
		prefs.AutoCheck = value
	}
	if value, ok := stored["autoDownload"].(bool); ok {
		prefs.AutoDownload = value
	}
	if value, ok := stored["idleAutoRestart"].(bool); ok {
		prefs.IdleAutoRestart = value
	}
	if minutes, ok := stored["checkIntervalMinutes"].(float64); ok && minutes > 0 {
		prefs.CheckInterval = time.Duration(minutes) * time.Minute
	}
	return prefs
}

// StartUpdateWatcher starts the daemon's update cadence. The daemon entry points call it once the
// server is up; New leaves it off because constructing a server is also how tests and offline
// commands build one, and the cadence reaches the release feed.
func (s *Server) StartUpdateWatcher() {
	if home.DevMode() {
		return
	}
	s.updateWatchOnce.Do(func() {
		if !s.registerBackgroundGoroutine() {
			return
		}
		go func() {
			defer s.bgWg.Done()
			ticker := time.NewTicker(s.updateWatchTick())
			defer ticker.Stop()
			for {
				select {
				case <-s.pollStop:
					return
				case <-ticker.C:
					s.updateWatchPass(s.updateClockNow())
				}
			}
		}()
	})
}

func (s *Server) updateWatchTick() time.Duration {
	if s.updateWatchInterval > 0 {
		return s.updateWatchInterval
	}
	return updateWatchInterval
}

func (s *Server) updateClockNow() time.Time {
	if s.updateNow != nil {
		return s.updateNow()
	}
	return time.Now()
}

// updateWatchPass is one wake of the cadence.
func (s *Server) updateWatchPass(now time.Time) {
	prefs := s.configuredUpdatePreferences()
	s.scheduledUpdateCheck(now, prefs)
	s.idleRestartPass(now, prefs)
}

// scheduledUpdateCheck looks the newest release up once the check interval has elapsed and, with
// auto-download on, installs it. A run that fails is left to the next interval or to a door.
func (s *Server) scheduledUpdateCheck(now time.Time, prefs UpdatePreferences) {
	if !prefs.AutoCheck {
		return
	}
	if !s.update.CheckDue(now, prefs.CheckInterval) {
		return
	}
	ctx, cancel := context.WithTimeout(s.bgCtx, updateRunTimeout)
	defer cancel()
	// A build that is not a release build has no release executable to replace, so its check only
	// reports what the feed publishes.
	s.runDaemonUpdate(ctx, daemonUpdateAsk{
		sink:    discardFrameSink{},
		install: prefs.AutoDownload && selfupdate.Released(s.version),
	})
}

// idleRestartPass hands a pending restart to the process owner once nothing has been busy for the
// settle window. A restart that was already handed off is not asked for again: the owner is on its
// way out.
func (s *Server) idleRestartPass(now time.Time, prefs UpdatePreferences) {
	if !prefs.IdleAutoRestart {
		return
	}
	// Output already carries the settle window, so it holds the restart without arming the timer
	// again: a terminal that stops printing is quiet ten seconds later, not twenty.
	if s.commitIdleRestart(now) {
		s.RequestRestart(s.update.HandoffReason())
	}
}

// Decide under the same lock that admits prompts and setup runs. An admission either
// vetoes this pass or arrives after the handoff and is refused. Provider sessions are
// probed from the runtime snapshot before taking Server.mu; the snapshot is then compared
// again so a runtime replacement or newly admitted work keeps the restart waiting.
func (s *Server) commitIdleRestart(now time.Time) bool {
	snapshots := s.snapshotAgentRuntimes()
	if agentRuntimeWorkInProgress(snapshots) || agentSessionWorkPending(snapshots) {
		s.update.RestartHandoffDue(now, updateSettleWindow, true, false)
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.snapshotAgentRuntimesLocked()
	stable := sameAgentRuntimeMembership(snapshots, current)
	busy := !stable || agentRuntimeWorkInProgress(current) || s.nonAgentWorkInProgressLocked()
	output := s.terminalProducedOutputWithinLocked(now, updateSettleWindow)
	if !s.update.RestartHandoffDue(now, updateSettleWindow, busy, output) {
		return false
	}
	s.idleRestartCommitted = true
	return true
}

// nonAgentWorkInProgressLocked reports work outside Agent runtimes that a restart would interrupt:
// a workspace script, a worktree setup run, or a terminal whose job is running.
func (s *Server) nonAgentWorkInProgressLocked() bool {
	if s.workspaceSetupRunning() {
		return true
	}
	for _, entry := range s.workspaceScripts {
		if entry.Status == "running" {
			return true
		}
	}
	return s.terminalJobRunningLocked()
}

// terminalJobRunningLocked belongs to the terminal owner; the idle-restart check keeps its
// existing terminal veto until that owner provides a snapshot outside Server.mu.
func (s *Server) terminalJobRunningLocked() bool {
	for _, sess := range s.terminals {
		if sess != nil && sess.Activity() == "working" {
			return true
		}
	}
	return false
}

// workspaceSetupRunning reports whether a worktree setup run is in progress. Setup runs the
// project's own commands; a restart in the middle of one leaves a half-provisioned worktree, and
// nothing else reports it as busy.
func (s *Server) workspaceSetupRunning() bool {
	s.setupRunsMu.Lock()
	defer s.setupRunsMu.Unlock()
	return len(s.setupRuns) > 0
}

// terminalProducedOutputWithinLocked reports whether any terminal emitted output in the last window.
func (s *Server) terminalProducedOutputWithinLocked(now time.Time, window time.Duration) bool {
	for _, sess := range s.terminals {
		if sess == nil {
			continue
		}
		if at := sess.LastOutputAt(); !at.IsZero() && now.Sub(at) < window {
			return true
		}
	}
	return false
}

// discardFrameSink is where a run nobody asked for reports its progress.
type discardFrameSink struct{}

func (discardFrameSink) SendText(context.Context, string) error   { return nil }
func (discardFrameSink) SendBinary(context.Context, []byte) error { return nil }
func (discardFrameSink) Close(websocket.StatusCode, string) error { return nil }
