package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/daemonapi"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/selfupdate"
)

// The daemon owns its update: it looks the release up, verifies the download against the published
// checksum, installs it, and holds the pending-restart state every door renders. Installing never
// restarts the daemon — the running image keeps serving until a restart hands off to a successor.

// Phases and update snapshots are shared with local doors through internal/daemonapi.
const (
	UpdatePhaseIdle        = daemonapi.UpdatePhaseIdle
	UpdatePhaseChecking    = daemonapi.UpdatePhaseChecking
	UpdatePhaseDownloading = daemonapi.UpdatePhaseDownloading
	UpdatePhaseInstalling  = daemonapi.UpdatePhaseInstalling
	UpdatePhaseComplete    = daemonapi.UpdatePhaseComplete
)

// Why an install was refused. A refusal never touches the executable.
const (
	UpdateRefusalNotReleaseBuild = daemonapi.UpdateRefusalNotReleaseBuild
	UpdateRefusalNotNewer        = daemonapi.UpdateRefusalNotNewer
	UpdateRefusalChecksumMissing = daemonapi.UpdateRefusalChecksumMissing
	UpdateRefusalAlreadyUpdating = daemonapi.UpdateRefusalAlreadyUpdating
)

// updateProgressInterval keeps byte progress from flooding the socket: a download reads in 32 KB
// chunks, which would be thousands of frames for one release.
const updateProgressInterval = 100 * time.Millisecond

// UpdateProgress is one report of a run in flight.
type UpdateProgress = daemonapi.UpdateProgress

// UpdateOutcome is what one check or install did. Why a run failed travels in the state, so
// every door reads one snapshot rather than a per-request error.
type UpdateOutcome struct {
	Installed bool
	Refusal   string
}

// UpdateState is the snapshot every door renders.
type UpdateState = daemonapi.UpdateState

// UpdateCore is the update the daemon owns: it looks the newest release up, verifies the download
// against the published checksum, installs it over one executable, and holds the state every door
// renders. The daemon runs it in its own process; a CLI process with no daemon to ask runs the
// same core, and there is nothing for that process to restart.
type UpdateCore struct {
	version    string
	executable func() (string, error)

	mu              sync.Mutex
	busy            bool
	installed       string
	installedDigest string
	pendingRestart  bool
	// restartHandedOff marks that the idle watcher has already asked the process owner to restart.
	restartHandedOff bool
	// lastBusyAt is when the idle watcher last saw work in progress.
	lastBusyAt time.Time
	// lastCheckAt is when the daemon last ran its own periodic check.
	lastCheckAt time.Time
	latest      string
	phase       string
	downloaded  int64
	total       int64
	err         string
}

// NewUpdateCore builds the core for a build at version. executable resolves the binary an install
// replaces; nil resolves the one this process runs from.
func NewUpdateCore(version string, executable func() (string, error)) *UpdateCore {
	return &UpdateCore{version: version, executable: executable, phase: UpdatePhaseIdle}
}

// CheckDue reports whether the daemon's own periodic check is due, and records the check when it
// is. The interval is the daemon's preference, read on every pass; what a check does to this
// state belongs here, so the cadence never reaches into it.
func (c *UpdateCore) CheckDue(now time.Time, interval time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.lastCheckAt.IsZero() && now.Sub(c.lastCheckAt) < interval {
		return false
	}
	c.lastCheckAt = now
	return true
}

// RestartHandoffDue reports whether a pending restart may be handed to the process owner now, and
// marks it handed off when it may. busy and quiet are what the idle watcher observed — work in
// progress, and output inside the settle window — and window is how long nothing may be busy
// before a restart goes through. The decision is taken here, under the lock that owns
// pendingRestart, so a restart is handed off exactly once.
func (c *UpdateCore) RestartHandoffDue(now time.Time, window time.Duration, busy, quiet bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if busy {
		c.lastBusyAt = now
	}
	settled := !busy && !quiet && (c.lastBusyAt.IsZero() || now.Sub(c.lastBusyAt) >= window)
	if !settled || !c.pendingRestart || c.restartHandedOff {
		return false
	}
	c.restartHandedOff = true
	return true
}

// HandoffReason says what the successor will be running: an installed update, or the
// configuration the running process cannot pick up. The owner logs it before it goes away.
func (c *UpdateCore) HandoffReason() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.installed != "" {
		return "restarting into the installed update"
	}
	return "restarting to apply a configuration change"
}

func (s *Server) handleDaemonUpdateGetState(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	_ = s.sendSessionMsg(ctx, sink, "daemon.update.get_state.response", map[string]any{
		"requestId": req.RequestID,
		"state":     s.update.Snapshot(),
	})
}

func (s *Server) handleDaemonUpdateCheck(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	s.runDaemonUpdate(ctx, daemonUpdateAsk{sink: sink, requestID: req.RequestID})
	_ = s.sendSessionMsg(ctx, sink, "daemon.update.check.response", map[string]any{
		"requestId": req.RequestID,
		"state":     s.update.Snapshot(),
	})
}

// handleDaemonUpdateCheckAndInstall is the one operation the tray's and the web card's "Check for
// updates" trigger. The daemon looks the newest release up and installs what it found only when
// its own auto-download preference allows it; with the preference off it reports the release and
// installs nothing. No door reads the preference or chooses between a check and an install.
func (s *Server) handleDaemonUpdateCheckAndInstall(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	run := s.runDaemonUpdate(ctx, daemonUpdateAsk{
		sink:      sink,
		requestID: req.RequestID,
		install:   s.configuredUpdatePreferences().AutoDownload,
	})
	_ = s.sendSessionMsg(ctx, sink, "daemon.update.check_and_install.response", map[string]any{
		"requestId": req.RequestID,
		"installed": run.Installed,
		"refusal":   nullableUpdateString(run.Refusal),
		"state":     s.update.Snapshot(),
	})
}

func (s *Server) handleDaemonUpdateInstall(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
	}
	_ = json.Unmarshal(raw, &req)
	run := s.runDaemonUpdate(ctx, daemonUpdateAsk{sink: sink, requestID: req.RequestID, install: true})
	_ = s.sendSessionMsg(ctx, sink, "daemon.update.install.response", map[string]any{
		"requestId": req.RequestID,
		"installed": run.Installed,
		"refusal":   nullableUpdateString(run.Refusal),
		"state":     s.update.Snapshot(),
	})
}

// daemonUpdateAsk is one door's ask for a check or an install, and the sink its progress goes to.
type daemonUpdateAsk struct {
	sink      frameSink
	requestID string
	// install asks the run to install what it finds; otherwise it only reports.
	install bool
}

// runDaemonUpdate asks the core for one check or install and streams its progress to the door
// that asked. A phase change always goes out; byte progress inside one phase is throttled.
func (s *Server) runDaemonUpdate(ctx context.Context, ask daemonUpdateAsk) UpdateOutcome {
	lastPhase := ""
	lastProgressAt := time.Time{}
	return s.update.Run(ctx, UpdateRun{
		Install: ask.install,
		Progress: func(progress UpdateProgress) {
			if progress.Phase == lastPhase {
				now := time.Now()
				if now.Sub(lastProgressAt) < updateProgressInterval {
					return
				}
				lastProgressAt = now
			} else {
				lastPhase = progress.Phase
			}
			_ = s.sendSessionMsg(ctx, ask.sink, "daemon.update.progress", map[string]any{
				"requestId":       ask.requestID,
				"phase":           progress.Phase,
				"downloadedBytes": progress.DownloadedBytes,
				"totalBytes":      progress.TotalBytes,
			})
		},
	})
}

// UpdateRun is one run of the update core: what it may do and where its progress goes.
type UpdateRun struct {
	// Install asks the run to install what it finds; otherwise it only reports.
	Install bool
	// Progress receives every phase change and the byte counts a door renders.
	Progress func(UpdateProgress)
}

// Run looks the newest release up and, for an install, downloads it, verifies it against the
// published checksum and replaces the executable. The process keeps running the old image
// afterwards: nothing here asks the process owner for a restart.
func (c *UpdateCore) Run(ctx context.Context, run UpdateRun) UpdateOutcome {
	install, progress := run.Install, run.Progress
	if install && home.DevMode() {
		return UpdateOutcome{Refusal: UpdateRefusalNotReleaseBuild}
	}
	c.mu.Lock()
	if c.busy {
		c.mu.Unlock()
		return UpdateOutcome{Refusal: UpdateRefusalAlreadyUpdating}
	}
	c.busy = true
	c.err = ""
	c.downloaded, c.total = 0, 0
	c.phase = UpdatePhaseChecking
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.busy = false
		c.phase = UpdatePhaseIdle
		c.downloaded, c.total = 0, 0
		c.mu.Unlock()
	}()
	c.report(progress, UpdatePhaseChecking)

	if install && !selfupdate.Released(c.version) {
		return UpdateOutcome{Refusal: UpdateRefusalNotReleaseBuild}
	}

	rel, err := selfupdate.Latest(ctx)
	if err != nil {
		if install && errors.Is(err, selfupdate.ErrNoChecksums) {
			return UpdateOutcome{Refusal: UpdateRefusalChecksumMissing}
		}
		c.recordFailure(err)
		return UpdateOutcome{}
	}
	available := c.recordRelease(rel.Version)

	if !install {
		return UpdateOutcome{}
	}
	if !available {
		return UpdateOutcome{Refusal: UpdateRefusalNotNewer}
	}

	exe, err := c.executablePath()
	if err != nil {
		c.recordFailure(err)
		return UpdateOutcome{}
	}
	bundle := selfupdate.BundleOf(exe)
	assetName := selfupdate.BinaryAsset()
	if bundle != "" {
		assetName = selfupdate.AppAsset()
	}
	asset, ok := rel.Assets[assetName]
	if !ok {
		c.recordFailure(fmt.Errorf("release %s has no %s", rel.Version, assetName))
		return UpdateOutcome{}
	}
	if asset.SHA256 == "" {
		return UpdateOutcome{Refusal: UpdateRefusalChecksumMissing}
	}
	target := exe
	if bundle != "" {
		target = bundle
	}
	if !selfupdate.Writable(filepath.Dir(target)) {
		c.recordFailure(fmt.Errorf("cannot update: %s is not writable", filepath.Dir(target)))
		return UpdateOutcome{}
	}

	c.setPhase(UpdatePhaseDownloading)
	c.report(progress, UpdatePhaseDownloading)
	ctx = selfupdate.WithProgress(ctx, func(done, total int64) {
		c.recordProgress(progress, done, total)
	})
	var stagedApp string
	var stagedBinary *selfupdate.StagedBinary
	if bundle != "" {
		stagedApp, err = selfupdate.StageApp(ctx, rel, bundle)
	} else {
		stagedBinary, err = selfupdate.StageVerifiedBinary(ctx, rel, exe)
	}
	if err != nil {
		c.recordFailure(err)
		return UpdateOutcome{}
	}

	c.setPhase(UpdatePhaseInstalling)
	c.report(progress, UpdatePhaseInstalling)
	if bundle != "" {
		err = selfupdate.InstallApp(stagedApp, bundle)
	} else {
		err = selfupdate.InstallVerifiedBinary(ctx, stagedBinary, exe)
	}
	if err != nil {
		c.recordFailure(err)
		return UpdateOutcome{}
	}

	// Record the verified standalone executable's identity and digest rather than trusting the
	// feed metadata alone. The bundle checksum covers the archive, not the executable inside it.
	installedVersion := rel.Version
	digest := ""
	if bundle == "" {
		installedVersion = stagedBinary.Version
		digest = stagedBinary.SHA256
	}
	c.recordInstalled(installedVersion, digest)
	c.setPhase(UpdatePhaseComplete)
	c.report(progress, UpdatePhaseComplete)
	return UpdateOutcome{Installed: true}
}

// Snapshot is the state every door renders.
func (c *UpdateCore) Snapshot() UpdateState {
	c.mu.Lock()
	defer c.mu.Unlock()
	return UpdateState{
		CurrentVersion:   c.version,
		InstalledVersion: nullableUpdateString(c.installed),
		PendingRestart:   c.pendingRestart,
		LatestVersion:    nullableUpdateString(c.latest),
		UpdateAvailable:  c.updateAvailableLocked(),
		Phase:            c.phase,
		DownloadedBytes:  c.downloaded,
		TotalBytes:       c.total,
		Error:            nullableUpdateString(c.err),
	}
}

// executablePath is the binary an install replaces: this process's own.
func (c *UpdateCore) executablePath() (string, error) {
	if c.executable != nil {
		return c.executable()
	}
	return runningExecutable()
}

// updateExecutablePath is the binary the daemon's own install replaces.
func (s *Server) updateExecutablePath() (string, error) {
	if s.updateExecutable != "" {
		return s.updateExecutable, nil
	}
	return runningExecutable()
}

// runningExecutable is this process's own binary, the one an install replaces.
func runningExecutable() (string, error) {
	exe, err := selfupdate.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot locate the running binary: %w", err)
	}
	return exe, nil
}

// recordRelease remembers the feed result and returns the same availability every door renders.
func (c *UpdateCore) recordRelease(version string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.latest = version
	return c.updateAvailableLocked()
}

func (c *UpdateCore) installedImage() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.installed, c.installedDigest
}

func (c *UpdateCore) recordInstalled(version, digest string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.installed = version
	c.installedDigest = digest
	c.pendingRestart = true
	// A new executable is a new pending restart, even when an earlier one was already handed off:
	// the owner may have failed to relaunch, and this install would otherwise never be applied.
	c.restartHandedOff = false
	c.latest = version
}

// markRestartPending records that the running process has to be replaced for a change to take
// effect. It writes the same pending-restart state an install writes, so the idle watcher hands it
// to the process owner once nothing is busy, and asks again even when a restart was already handed
// off: the owner may have failed to relaunch.
func (c *UpdateCore) markRestartPending() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pendingRestart = true
	c.restartHandedOff = false
}

func (c *UpdateCore) recordFailure(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err.Error()
}

func (c *UpdateCore) setPhase(phase string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.phase = phase
}

func (c *UpdateCore) recordProgress(progress func(UpdateProgress), done, total int64) {
	c.mu.Lock()
	c.downloaded, c.total = done, total
	c.mu.Unlock()
	c.report(progress, UpdatePhaseDownloading)
}

func (c *UpdateCore) report(progress func(UpdateProgress), phase string) {
	if progress == nil {
		return
	}
	c.mu.Lock()
	downloaded, total := c.downloaded, c.total
	c.mu.Unlock()
	progress(UpdateProgress{Phase: phase, DownloadedBytes: downloaded, TotalBytes: total})
}

// updateAvailableLocked requires a release newer than both the running image and any install
// awaiting restart. Release-build and checksum checks apply only when an install is requested.
func (c *UpdateCore) updateAvailableLocked() bool {
	return selfupdate.Newer(c.latest, c.version) && (c.installed == "" || selfupdate.Newer(c.latest, c.installed))
}

func nullableUpdateString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
