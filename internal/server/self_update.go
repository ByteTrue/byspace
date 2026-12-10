package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

// The daemon owns its update: it looks the release up, verifies the download against the published
// checksum, installs it, and holds the pending-restart state every door renders. Installing never
// restarts the daemon — the running image keeps serving until a restart hands off to a successor.

// Phases of a run in flight, rendered by every door.
const (
	updatePhaseIdle        = "idle"
	updatePhaseChecking    = "checking"
	updatePhaseDownloading = "downloading"
	updatePhaseInstalling  = "installing"
	updatePhaseComplete    = "complete"
)

// Why an install was refused. A refusal never touches the executable.
const (
	updateRefusalNotReleaseBuild = "not_a_release_build"
	updateRefusalNotNewer        = "not_newer"
	updateRefusalChecksumMissing = "checksum_missing"
	updateRefusalAlreadyUpdating = "already_updating"
)

// updateProgressInterval keeps byte progress from flooding the socket: a download reads in 32 KB
// chunks, which would be thousands of frames for one release.
const updateProgressInterval = 100 * time.Millisecond

type daemonUpdate struct {
	mu             sync.Mutex
	busy           bool
	installed      string
	pendingRestart bool
	// restartHandedOff marks that the idle watcher has already asked the process owner to restart.
	restartHandedOff bool
	// lastBusyAt is when the idle watcher last saw work in progress.
	lastBusyAt time.Time
	// lastCheckAt is when the daemon last ran its own periodic check.
	lastCheckAt    time.Time
	latest         string
	phase          string
	downloaded     int64
	total          int64
	err            string
	lastProgressAt time.Time
}

// updateRun is the outcome of one check or install. Why a run failed travels in the state, so
// every door reads one snapshot rather than a per-request error.
type updateRun struct {
	installed bool
	refusal   string
}

func (s *Server) handleDaemonUpdateGetState(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	_ = sendSessionMsg(ctx, sink, "daemon.update.get_state.response", map[string]any{
		"requestId": req.RequestID,
		"state":     s.updateStatePayload(),
	})
}

func (s *Server) handleDaemonUpdateCheck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	s.runDaemonUpdate(ctx, sink, req.RequestID, false)
	_ = sendSessionMsg(ctx, sink, "daemon.update.check.response", map[string]any{
		"requestId": req.RequestID,
		"state":     s.updateStatePayload(),
	})
}

func (s *Server) handleDaemonUpdateInstall(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	run := s.runDaemonUpdate(ctx, sink, req.RequestID, true)
	_ = sendSessionMsg(ctx, sink, "daemon.update.install.response", map[string]any{
		"requestId": req.RequestID,
		"installed": run.installed,
		"refusal":   nullableUpdateString(run.refusal),
		"state":     s.updateStatePayload(),
	})
}

// runDaemonUpdate looks the newest release up and, for an install, downloads it, verifies it
// against the published checksum and replaces the executable. The daemon keeps running the old
// image afterwards: nothing here asks the process owner for a restart.
func (s *Server) runDaemonUpdate(ctx context.Context, sink frameSink, requestID string, install bool) updateRun {
	s.update.mu.Lock()
	if s.update.busy {
		s.update.mu.Unlock()
		return updateRun{refusal: updateRefusalAlreadyUpdating}
	}
	s.update.busy = true
	s.update.err = ""
	s.update.downloaded, s.update.total = 0, 0
	s.update.phase = updatePhaseChecking
	s.update.mu.Unlock()
	defer func() {
		s.update.mu.Lock()
		s.update.busy = false
		s.update.phase = updatePhaseIdle
		s.update.downloaded, s.update.total = 0, 0
		s.update.mu.Unlock()
	}()
	s.emitUpdateProgress(ctx, sink, requestID, updatePhaseChecking)

	if install && !selfupdate.Released(s.version) {
		return updateRun{refusal: updateRefusalNotReleaseBuild}
	}

	rel, err := selfupdate.Latest(ctx)
	if err != nil {
		if install && errors.Is(err, selfupdate.ErrNoChecksums) {
			return updateRun{refusal: updateRefusalChecksumMissing}
		}
		s.recordUpdateFailure(err)
		return updateRun{}
	}
	s.recordUpdateRelease(rel.Version)

	if !install {
		return updateRun{}
	}
	if !selfupdate.Newer(rel.Version, s.version) || rel.Version == s.updateInstalledVersion() {
		return updateRun{refusal: updateRefusalNotNewer}
	}

	exe, err := s.updateExecutablePath()
	if err != nil {
		s.recordUpdateFailure(err)
		return updateRun{}
	}
	bundle := selfupdate.BundleOf(exe)
	assetName := selfupdate.BinaryAsset()
	if bundle != "" {
		assetName = selfupdate.AppAsset()
	}
	asset, ok := rel.Assets[assetName]
	if !ok {
		s.recordUpdateFailure(fmt.Errorf("release %s has no %s", rel.Version, assetName))
		return updateRun{}
	}
	if asset.SHA256 == "" {
		return updateRun{refusal: updateRefusalChecksumMissing}
	}
	target := exe
	if bundle != "" {
		target = bundle
	}
	if !selfupdate.Writable(filepath.Dir(target)) {
		s.recordUpdateFailure(fmt.Errorf("cannot update: %s is not writable", filepath.Dir(target)))
		return updateRun{}
	}

	s.setUpdatePhase(updatePhaseDownloading)
	s.emitUpdateProgress(ctx, sink, requestID, updatePhaseDownloading)
	ctx = selfupdate.WithProgress(ctx, func(done, total int64) {
		s.recordUpdateProgress(ctx, sink, requestID, done, total)
	})
	var staged string
	if bundle != "" {
		staged, err = selfupdate.StageApp(ctx, rel, bundle)
	} else {
		staged, err = selfupdate.StageBinary(ctx, rel, exe)
	}
	if err != nil {
		s.recordUpdateFailure(err)
		return updateRun{}
	}

	s.setUpdatePhase(updatePhaseInstalling)
	s.emitUpdateProgress(ctx, sink, requestID, updatePhaseInstalling)
	if bundle != "" {
		err = selfupdate.InstallApp(staged, bundle)
	} else {
		err = selfupdate.InstallBinary(staged, exe)
	}
	if err != nil {
		s.recordUpdateFailure(err)
		return updateRun{}
	}

	s.recordUpdateInstalled(rel.Version)
	s.setUpdatePhase(updatePhaseComplete)
	s.emitUpdateProgress(ctx, sink, requestID, updatePhaseComplete)
	return updateRun{installed: true}
}

// updateExecutablePath is the binary an install replaces: the daemon's own.
func (s *Server) updateExecutablePath() (string, error) {
	if s.updateExecutable != "" {
		return s.updateExecutable, nil
	}
	exe, err := selfupdate.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot locate the running binary: %w", err)
	}
	return exe, nil
}

func (s *Server) updateInstalledVersion() string {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	return s.update.installed
}

// recordUpdateRelease remembers what the newest published release is, so a door that only renders
// state can say whether an install is possible without looking the feed up again.
func (s *Server) recordUpdateRelease(version string) {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	s.update.latest = version
}

func (s *Server) recordUpdateInstalled(version string) {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	s.update.installed = version
	s.update.pendingRestart = true
	// A new executable is a new pending restart, even when an earlier one was already handed off:
	// the owner may have failed to relaunch, and this install would otherwise never be applied.
	s.update.restartHandedOff = false
	s.update.latest = version
}

func (s *Server) recordUpdateFailure(err error) {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	s.update.err = err.Error()
}

func (s *Server) setUpdatePhase(phase string) {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	s.update.phase = phase
}

func (s *Server) recordUpdateProgress(ctx context.Context, sink frameSink, requestID string, done, total int64) {
	s.update.mu.Lock()
	s.update.downloaded, s.update.total = done, total
	now := time.Now()
	emit := now.Sub(s.update.lastProgressAt) >= updateProgressInterval
	phase := s.update.phase
	if emit {
		s.update.lastProgressAt = now
	}
	s.update.mu.Unlock()
	if emit {
		s.emitUpdateProgress(ctx, sink, requestID, phase)
	}
}

func (s *Server) emitUpdateProgress(ctx context.Context, sink frameSink, requestID, phase string) {
	s.update.mu.Lock()
	downloaded, total := s.update.downloaded, s.update.total
	s.update.mu.Unlock()
	_ = sendSessionMsg(ctx, sink, "daemon.update.progress", map[string]any{
		"requestId":       requestID,
		"phase":           phase,
		"downloadedBytes": downloaded,
		"totalBytes":      total,
	})
}

// updateStatePayload is the snapshot every door renders.
func (s *Server) updateStatePayload() map[string]any {
	s.update.mu.Lock()
	defer s.update.mu.Unlock()
	return map[string]any{
		"currentVersion":   s.version,
		"installedVersion": nullableUpdateString(s.update.installed),
		"pendingRestart":   s.update.pendingRestart,
		"latestVersion":    nullableUpdateString(s.update.latest),
		"updateAvailable":  s.updateIsInstallableLocked(),
		"phase":            s.update.phase,
		"downloadedBytes":  s.update.downloaded,
		"totalBytes":       s.update.total,
		"error":            nullableUpdateString(s.update.err),
	}
}

// updateIsInstallableLocked reports whether an install would be accepted right now: the running
// build is a release build, the newest release is newer than it, and it is not already installed.
func (s *Server) updateIsInstallableLocked() bool {
	return selfupdate.Released(s.version) &&
		selfupdate.Newer(s.update.latest, s.version) &&
		s.update.latest != s.update.installed
}

func nullableUpdateString(value string) any {
	if value == "" {
		return nil
	}
	return value
}
