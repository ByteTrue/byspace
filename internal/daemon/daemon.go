// Package daemon owns what the BySpace executable registers on a machine, and how a running
// daemon is found: the login registration that starts it at login, the service definitions an
// operator can render for their own service manager, the pid lock, and the listen targets it binds.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/netguard"
	"github.com/ByteTrue/byspace/internal/proc"
)

const (
	ServiceName  = "byspace"
	LaunchdLabel = "com.bytetrue.byspace.serve"
	SystemdUnit  = "byspace.service"
)

var carriedEnvVars = []string{
	"PATH",
	"BYSPACE_HOME",
	"BYSPACE_LISTEN",
	"BYSPACE_RELAY_ENDPOINT",
	"BYSPACE_RELAY_USE_TLS",
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"http_proxy", "https_proxy", "all_proxy", "no_proxy",
}

// CarriedEnviron collects the current process environment variables that should be
// preserved inside a launchd or systemd service definition.
func CarriedEnviron() []string {
	var out []string
	for _, k := range carriedEnvVars {
		if v, ok := os.LookupEnv(k); ok && strings.TrimSpace(v) != "" {
			out = append(out, k+"="+v)
		}
	}
	return out
}

// LaunchdPlistPath returns ~/Library/LaunchAgents/com.bytetrue.byspace.serve.plist.
func LaunchdPlistPath(userHome string) string {
	return filepath.Join(userHome, "Library", "LaunchAgents", LaunchdLabel+".plist")
}

// SystemdUnitPath returns ~/.config/systemd/user/byspace.service.
func SystemdUnitPath(userHome string) string {
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(userHome, ".config")
	}
	return filepath.Join(xdg, "systemd", "user", SystemdUnit)
}

// RenderLaunchdPlist generates the macOS LaunchAgent XML plist for running the executable.
func RenderLaunchdPlist(exe string, args, env []string, logFile string) string {
	s := func(v string) string { return "<string>" + html.EscapeString(v) + "</string>" }
	env = append(append([]string{}, env...), ServiceManagedEnv+"=1")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by byspace daemon install -->
<plist version="1.0">
<dict>
	<key>Label</key>` + s(LaunchdLabel) + `
	<key>ProgramArguments</key>
	<array>` + s(exe))
	for _, a := range args {
		b.WriteString(s(a))
	}
	b.WriteString(`</array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key>
	<dict><key>SuccessfulExit</key><false/></dict>
	<key>ThrottleInterval</key><integer>5</integer>
	<key>ProcessType</key><string>Background</string>
`)
	if logFile != "" {
		b.WriteString("\t<key>StandardOutPath</key>" + s(logFile) + "\n")
		b.WriteString("\t<key>StandardErrorPath</key>" + s(logFile) + "\n")
	}
	if len(env) > 0 {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			b.WriteString("\t\t<key>" + html.EscapeString(k) + "</key>" + s(v) + "\n")
		}
		b.WriteString("\t</dict>\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

// RenderSystemdUnit generates the Linux systemd user unit text for running the executable.
func RenderSystemdUnit(exe string, args, env []string) string {
	env = append(append([]string{}, env...), ServiceManagedEnv+"=1")
	var b strings.Builder
	b.WriteString("# Written by byspace daemon install\n")
	b.WriteString("[Unit]\nDescription=BySpace AI coding agent daemon\nWants=network-online.target\nAfter=network-online.target\n\n")
	b.WriteString("[Service]\nType=simple\n")
	b.WriteString("ExecStart=" + unitQuote(exe))
	for _, a := range args {
		b.WriteString(" " + unitQuote(a))
	}
	b.WriteString("\nRestart=on-failure\nRestartSec=5\n")
	for _, kv := range env {
		b.WriteString("Environment=" + unitQuote(kv) + "\n")
	}
	b.WriteString("\n[Install]\nWantedBy=default.target\n")
	return b.String()
}

func unitQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "\n", " ").Replace(s)
	return `"` + s + `"`
}

// PIDPath returns $BYSPACE_HOME/byspace.pid.
func PIDPath(homeDir string) string {
	return filepath.Join(homeDir, home.PIDFilename)
}

// LogPath returns $BYSPACE_HOME/daemon.log.
func LogPath(homeDir string) string {
	return filepath.Join(homeDir, "daemon.log")
}

// PIDLockInfo records both the OS process (ProcessIdentity) and this acquisition of
// the home's lock (StartedAt). A pid alone can be recycled even by the same binary.
type PIDLockInfo struct {
	PID             int     `json:"pid"`
	ProcessIdentity string  `json:"processIdentity"`
	StartedAt       string  `json:"startedAt"`
	Hostname        string  `json:"hostname"`
	UID             int     `json:"uid"`
	Listen          *string `json:"listen"`
	OwnerEndpoint   string  `json:"ownerEndpoint,omitempty"`
	ServerID        string  `json:"serverId,omitempty"`
	// ExeName is the base name of the binary that was launched. Recorded so `daemon stop` can
	// verify the pid belongs to this daemon even when the binary was renamed or symlinked — the
	// alternative is a literal "byspace" check that silently declines to stop it.
	ExeName   string `json:"exeName,omitempty"`
	Heartbeat bool   `json:"heartbeat,omitempty"`
}

// PidLockStaleAfter is how long a lock may go without a heartbeat before it is reclaimed.
// Node uses five minutes: well above an ordinary event-loop stall, so a busy daemon is not
// mistaken for a dead one.
const PidLockStaleAfter = 5 * time.Minute

// WithCleanupOwner serializes offline cleanup against a concurrent launch.
// It never publishes a listener or replaces a running daemon.
func WithCleanupOwner(dir, host string, cleanup func(PIDLockInfo) error) error {
	lock, err := AcquirePIDLock(dir, PIDLockInfo{PID: os.Getpid(), ServerID: host})
	if err != nil {
		return err
	}
	defer RemovePID(dir, lock)
	return cleanup(lock)
}

// WritePID acquires the home's pid lock for pid.
func WritePID(homeDir string, pid int) error {
	return WritePIDLock(homeDir, PIDLockInfo{PID: pid})
}

// WritePIDLock records a process for callers that do not manage its heartbeat.
func WritePIDLock(homeDir string, info PIDLockInfo) error {
	_, err := AcquirePIDLock(homeDir, info)
	return err
}

// AcquirePIDLock returns the elected owner from the locked operation, including on
// ErrPIDLockHeld. A contender never needs a second, racy read to learn who won.
func AcquirePIDLock(homeDir string, info PIDLockInfo) (PIDLockInfo, error) {
	if info.StartedAt == "" {
		info.StartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if info.Hostname == "" {
		info.Hostname, _ = os.Hostname()
	}
	if info.UID == 0 {
		info.UID = processUID()
	}
	if info.ExeName == "" && info.PID == os.Getpid() {
		if exe, err := os.Executable(); err == nil {
			info.ExeName = filepath.Base(exe)
		}
	}
	info.ProcessIdentity = proc.CaptureProcessIdentity(info.PID)
	info.Heartbeat = true
	err := withLockedPIDFile(homeDir, true, func(f *os.File, existing PIDLockInfo, valid bool) error {
		if valid && !IsStale(homeDir, existing) {
			info = existing
			return lockHeldError(existing)
		}
		if info.ProcessIdentity == "" && proc.ProcessAlive(info.PID) {
			return fmt.Errorf("cannot establish the start identity of daemon pid %d", info.PID)
		}
		return writePIDLockFile(f, info)
	})
	return info, err
}

func (info PIDLockInfo) sameOwner(other PIDLockInfo) bool {
	return info.PID == other.PID && info.StartedAt != "" && info.StartedAt == other.StartedAt &&
		info.ProcessIdentity == other.ProcessIdentity && info.Hostname == other.Hostname
}

// UpdatePIDLock replaces metadata only while owner still owns the lock instance. The lock's
// ownership token is its pid plus startedAt, so a process cannot update a lock another daemon
// acquired after it exited or restarted.
func UpdatePIDLock(homeDir string, owner PIDLockInfo, updated PIDLockInfo) error {
	err := withLockedPIDFile(homeDir, false, func(f *os.File, current PIDLockInfo, valid bool) error {
		if !valid || !current.sameOwner(owner) || !current.sameOwner(updated) {
			return lockHeldError(current)
		}
		current.Listen = updated.Listen
		current.OwnerEndpoint = updated.OwnerEndpoint
		current.ServerID = updated.ServerID
		return writePIDLockFile(f, current)
	})
	if errors.Is(err, errPIDFileMissing) {
		return fmt.Errorf("%w (missing lock)", ErrPIDLockHeld)
	}
	return err
}

// ReadPIDLock parses the JSON lock file. A reader racing a lock rewrite retries briefly so it
// observes either the previous or the next complete document.
func ReadPIDLock(homeDir string) (PIDLockInfo, bool) {
	path := PIDPath(homeDir)
	for attempt := 0; attempt < 20; attempt++ {
		b, err := os.ReadFile(path)
		if err == nil {
			if info, ok := parsePIDLock(b); ok {
				return info, true
			}
		} else if os.IsNotExist(err) {
			return PIDLockInfo{}, false
		}
		if attempt < 19 {
			time.Sleep(5 * time.Millisecond)
		}
	}
	return PIDLockInfo{}, false
}

func parsePIDLock(b []byte) (PIDLockInfo, bool) {
	var info PIDLockInfo
	if json.Unmarshal(b, &info) != nil || info.PID <= 0 {
		return PIDLockInfo{}, false
	}
	return info, true
}

func (info PIDLockInfo) bytes() ([]byte, error) {
	b, err := json.Marshal(info)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func lockHostMatches(info PIDLockInfo) bool {
	recorded := strings.TrimSpace(info.Hostname)
	if recorded == "" {
		return false
	}
	current, err := os.Hostname()
	if err != nil || strings.TrimSpace(current) == "" {
		return false
	}
	return strings.EqualFold(recorded, strings.TrimSpace(current))
}

func lockOwnsLocalProcess(info PIDLockInfo) bool {
	return lockHostMatches(info) && proc.ProcessStillMatches(info.PID, info.ProcessIdentity) && processRunsDaemonExecutable(info.PID, info)
}

// IsStale reports whether a lock may be reclaimed.
//
// A lock belongs to this host only when its recorded hostname matches and its pid is alive and
// still runs the recorded daemon executable. A recycled pid is stale even inside the heartbeat
// window. An old heartbeat on an otherwise live daemon is also stale, because a reused pid may
// run the same executable from another home.
func IsStale(homeDir string, info PIDLockInfo) bool {
	return !lockOwnsLocalProcess(info) || pidLockHeartbeatExpired(homeDir)
}

// TouchPIDLock refreshes only this acquisition. A stale owner must stop serving
// instead of keeping the next owner's lock alive.
func TouchPIDLock(homeDir string, owner PIDLockInfo) error {
	return withLockedPIDFile(homeDir, false, func(_ *os.File, current PIDLockInfo, valid bool) error {
		if !valid || !current.sameOwner(owner) {
			return lockHeldError(current)
		}
		now := time.Now()
		return os.Chtimes(PIDPath(homeDir), now, now)
	})
}

// ReadPID reads the lock and checks whether the recorded process is alive and still ours.
func ReadPID(homeDir string) (int, bool) {
	info, ok := ReadPIDLock(homeDir)
	if !ok {
		return 0, false
	}
	if IsStale(homeDir, info) {
		return 0, false
	}
	return info.PID, true
}

// StopRunning sends SIGTERM to the PID recorded in $BYSPACE_HOME/byspace.pid and waits up to 5s.
func StopRunning(homeDir string) (int, bool, error) {
	return StopRunningWithTimeout(homeDir, 5*time.Second)
}

// stopSignals is the explicit signaling adapter for stopping a verified lock owner.
type stopSignals struct {
	terminate func(pid int) error
	kill      func(pid int) error
}

func defaultStopSignals() stopSignals {
	return stopSignals{terminate: proc.Terminate, kill: proc.Kill}
}

// StopRunningWithTimeout stops the daemon, waiting up to `grace` for SIGTERM to take effect.
//
// The grace period is a parameter because a daemon finishing a large write needs longer than a
// paused one, and a fixed wait reports "still running" for a process that is already dying.
func StopRunningWithTimeout(homeDir string, grace time.Duration) (int, bool, error) {
	return stopRunningWithTimeout(homeDir, grace, defaultStopSignals())
}

func stopRunningWithTimeout(homeDir string, grace time.Duration, signals stopSignals) (int, bool, error) {
	lock, ok := ReadPIDLock(homeDir)
	if !ok {
		removeStalePIDFile(homeDir)
		return 0, false, nil
	}
	pid := lock.PID
	if !proc.ProcessAlive(pid) {
		removeStalePIDFile(homeDir)
		return 0, false, nil
	}
	if !lockOwnsLocalProcess(lock) {
		// Alive but not ours: the pid was recycled after a crash, or the lock was recorded on
		// another host. Reclaim the lock instead of signalling whatever now owns that number.
		removeStalePIDFile(homeDir)
		return pid, false, nil
	}
	if err := verifyPublishedListener(lock); err != nil {
		return pid, false, fmt.Errorf("cannot verify daemon listener for pid %d: %w", pid, err)
	}
	stillRunning := func() bool { return proc.ProcessStillMatches(pid, lock.ProcessIdentity) }
	if err := signalPIDLockOwner(homeDir, lock, signals.terminate); err != nil {
		return pid, false, err
	}
	if grace <= 0 {
		grace = 5 * time.Second
	}
	deadline := time.Now().Add(grace)
	for {
		if !stillRunning() {
			RemovePID(homeDir, lock)
			return pid, true, nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !stillRunning() {
		RemovePID(homeDir, lock)
		return pid, true, nil
	}
	killErr := signalPIDLockOwner(homeDir, lock, signals.kill)
	forceDeadline := time.Now().Add(grace)
	for {
		if !stillRunning() {
			RemovePID(homeDir, lock)
			return pid, true, nil
		}
		if !time.Now().Before(forceDeadline) {
			if killErr != nil {
				return pid, false, fmt.Errorf("force stop daemon pid %d: %w", pid, killErr)
			}
			return pid, false, fmt.Errorf("daemon pid %d did not exit after forced stop", pid)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// StartBackgroundArgs spawns the executable detached with the exact flags it was given.
//
// Running the executable is the daemon, so there is no subcommand to prepend: a restart has to
// reproduce the command line it was started with, and a daemon that comes back slightly different
// is a restart the user has to notice by hand.
func StartBackgroundArgs(exePath, homeDir string, args []string) (int, error) {
	return spawnBackground(exePath, homeDir, args, nil)
}

// StartBackgroundReplacement spawns a successor that waits for the process it replaces to exit
// before it binds, so a restart never races the port it is taking over.
func StartBackgroundReplacement(exePath, homeDir string, args []string, replacedPID int) (int, error) {
	return spawnBackground(exePath, homeDir, args, []string{"BYSPACE_REPLACES=" + strconv.Itoa(replacedPID)})
}

// spawnBackground starts the process with the given arguments.
func spawnBackground(exePath, homeDir string, args, extraEnv []string) (int, error) {
	if pid, alive := ReadPID(homeDir); alive {
		return pid, nil
	}
	if exePath == "" {
		var err error
		exePath, err = os.Executable()
		if err != nil {
			return 0, err
		}
	}
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return 0, err
	}
	logFile, err := os.OpenFile(LogPath(homeDir), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer logFile.Close()

	cmd := proc.Command(exePath, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("spawn background daemon: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// WaitForShutdown blocks until the daemon's pid lock no longer names a live local owner and the
// listen target stops accepting connections.
//
// `restart` stops then starts; without waiting for both the replacement can lose the bind race
// against the process that is still unwinding, leaving a "started" message and a dead port.
func WaitForShutdown(homeDir, addr string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		_, lockAlive := ReadPID(homeDir)
		listening := listenerAccepting(addr)
		if !lockAlive && !listening {
			return
		}
		if !time.Now().Before(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A probe or a grace period may outlive the lock it started with. Serialize the
// final check and signal with handoff, never the network probe or exit wait.
func signalPIDLockOwner(homeDir string, owner PIDLockInfo, signal func(int) error) error {
	return withLockedPIDFile(homeDir, false, func(_ *os.File, current PIDLockInfo, valid bool) error {
		if !valid || !current.sameOwner(owner) {
			return fmt.Errorf("daemon lock changed before signalling pid %d", owner.PID)
		}
		if current.ProcessIdentity == "" || !processRunsDaemonExecutable(current.PID, current) ||
			proc.CaptureProcessIdentity(current.PID) != current.ProcessIdentity {
			return fmt.Errorf("cannot verify daemon pid %d before signalling", current.PID)
		}
		return signal(current.PID)
	})
}

// Before publication or when health cannot be reached, stop must still work
// against the verified lock owner. An answering, conflicting service vetoes it.
func verifyPublishedListener(lock PIDLockInfo) error {
	if lock.ServerID == "" {
		return nil
	}
	if lock.Listen == nil {
		return errors.New("the daemon published no listener")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://localhost/health", nil)
	if err != nil {
		return err
	}
	// RoundTrip checks exactly the recorded target without a proxy or redirects.
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialListener(ctx, *lock.Listen)
	}}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		var op *net.OpError
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &op) && op.Op == "dial") {
			return nil
		}
		return err
	}
	defer resp.Body.Close()
	var health struct {
		ServerID string `json:"serverId"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&health) != nil || health.ServerID != lock.ServerID {
		return errors.New("the recorded address did not answer for this server ID")
	}
	return nil
}

func dialListener(ctx context.Context, addr string) (net.Conn, error) {
	parts, err := SplitListen(addr)
	if err != nil {
		return nil, err
	}
	target, err := ParseListenTarget(parts[0])
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	if target.Kind == "tcp" {
		return netguard.Wrap(dialer.DialContext)(ctx, "tcp", DialAddress(parts[0]))
	}
	return dialer.DialContext(ctx, "unix", target.Path)
}

func listenerAccepting(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	conn, err := dialListener(ctx, addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ProcessAlive reports whether a pid is a live process we own.
//
// Used while waiting for a daemon to come up: a child that exited during startup will never
// answer the health check, so reporting "started" on a timeout would be a lie.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return proc.ProcessAlive(pid)
}
