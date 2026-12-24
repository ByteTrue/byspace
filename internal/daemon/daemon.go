// Package daemon owns what the BySpace executable registers on a machine, and how a running
// daemon is found: the login registration that starts it at login, the service definitions an
// operator can render for their own service manager, the pid lock, and the listen targets it binds.
package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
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

// PIDLockInfo is the lock file's payload, matching pidLockInfoSchema in pid-lock.ts.
//
// The metadata is what makes a stale lock recoverable: a bare pid cannot distinguish "the
// daemon is running" from "the daemon crashed and this pid was recycled by an unrelated
// process". startedAt plus hostname plus a heartbeat mtime are enough to decide.
type PIDLockInfo struct {
	PID           int     `json:"pid"`
	StartedAt     string  `json:"startedAt"`
	Hostname      string  `json:"hostname"`
	UID           int     `json:"uid"`
	Listen        *string `json:"listen"`
	OwnerEndpoint string  `json:"ownerEndpoint,omitempty"`
	ServerID      string  `json:"serverId,omitempty"`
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

// WritePID acquires the home's pid lock for pid.
func WritePID(homeDir string, pid int) error {
	return WritePIDLock(homeDir, PIDLockInfo{PID: pid})
}

// WritePIDLock atomically records a lock with metadata. Acquisition is exclusive: a live lock
// belonging to another owner is refused with ErrPIDLockHeld, while a stale lock is reclaimed
// in place under the lock file's OS lock.
func WritePIDLock(homeDir string, info PIDLockInfo) error {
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
	info.Heartbeat = true
	return withLockedPIDFile(homeDir, true, func(f *os.File, existing PIDLockInfo, valid bool) error {
		if valid && !IsStale(homeDir, existing) {
			return lockHeldError(existing)
		}
		return writePIDLockFile(f, info)
	})
}

// UpdatePIDLock replaces metadata only while owner still owns the lock instance. The lock's
// ownership token is its pid plus startedAt, so a process cannot update a lock another daemon
// acquired after it exited or restarted.
func UpdatePIDLock(homeDir string, owner PIDLockInfo, updated PIDLockInfo) error {
	err := withLockedPIDFile(homeDir, false, func(f *os.File, current PIDLockInfo, valid bool) error {
		if !valid || current.PID != owner.PID ||
			(owner.StartedAt != "" && current.StartedAt != owner.StartedAt) {
			return fmt.Errorf("%w (pid %d)", ErrPIDLockHeld, current.PID)
		}
		if updated.StartedAt == "" {
			updated.StartedAt = current.StartedAt
		}
		if updated.Hostname == "" {
			updated.Hostname = current.Hostname
		}
		if updated.UID == 0 {
			updated.UID = current.UID
		}
		if updated.ExeName == "" {
			updated.ExeName = current.ExeName
		}
		updated.Heartbeat = true
		return writePIDLockFile(f, updated)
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
	return lockHostMatches(info) && proc.ProcessAlive(info.PID) && processRunsDaemonExecutable(info.PID, info)
}

// IsStale reports whether a lock may be reclaimed.
//
// A lock belongs to this host only when its recorded hostname matches and its pid is alive and
// still runs the recorded daemon executable. A recycled pid is stale even inside the heartbeat
// window. An old heartbeat on an otherwise live daemon is also stale, because a reused pid may
// run the same executable from another home.
func IsStale(homeDir string, info PIDLockInfo) bool {
	if !lockHostMatches(info) {
		return true
	}
	if !proc.ProcessAlive(info.PID) {
		return true
	}
	if !processRunsDaemonExecutable(info.PID, info) {
		return true
	}
	return pidLockHeartbeatExpired(homeDir)
}

// TouchPIDLock refreshes the lock's heartbeat mtime so a running daemon is never reclaimed.
func TouchPIDLock(homeDir string) {
	now := time.Now()
	_ = os.Chtimes(PIDPath(homeDir), now, now)
}

// TouchPIDLockOwned refreshes the heartbeat only while pid still owns the lock. It reports
// whether the lock belonged to pid and was touched.
func TouchPIDLockOwned(homeDir string, pid int) bool {
	info, ok := ReadPIDLock(homeDir)
	if !ok || info.PID != pid || !lockHostMatches(info) {
		return false
	}
	TouchPIDLock(homeDir)
	return true
}

// RemovePID deletes $BYSPACE_HOME/byspace.pid if it matches the given pid (or if pid <= 0).
func RemovePID(homeDir string, expectedPID int) {
	_ = withLockedPIDFile(homeDir, false, func(f *os.File, info PIDLockInfo, valid bool) error {
		if expectedPID > 0 && valid && lockHostMatches(info) && info.PID != expectedPID && lockOwnsLocalProcess(info) {
			return nil
		}
		return os.Remove(PIDPath(homeDir))
	})
}

// ReadPID reads the lock and checks whether the recorded process is alive and still ours.
func ReadPID(homeDir string) (int, bool) {
	info, ok := ReadPIDLock(homeDir)
	if !ok {
		return 0, false
	}
	if !lockOwnsLocalProcess(info) {
		return info.PID, false
	}
	return info.PID, true
}

// StopRunning sends SIGTERM to the PID recorded in $BYSPACE_HOME/byspace.pid and waits up to 5s.
func StopRunning(homeDir string) (int, bool, error) {
	return StopRunningWithTimeout(homeDir, 5*time.Second)
}

// StopRunningWithTimeout stops the daemon, waiting up to `grace` for SIGTERM to take effect.
//
// The grace period is a parameter because a daemon finishing a large write needs longer than a
// paused one, and a fixed wait reports "still running" for a process that is already dying.
func StopRunningWithTimeout(homeDir string, grace time.Duration) (int, bool, error) {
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
	if !processRunsDaemonExecutable(pid, lock) {
		// Alive but not ours: the pid was recycled after a crash, or the lock was recorded on
		// another host. Reclaim the lock instead of signalling whatever now owns that number.
		removeStalePIDFile(homeDir)
		return pid, false, nil
	}
	identity := proc.CaptureProcessIdentity(pid)
	stillRunning := func() bool {
		if identity == "" {
			return proc.ProcessAlive(pid) && processRunsDaemonExecutable(pid, lock)
		}
		return proc.ProcessStillMatches(pid, identity)
	}
	if err := proc.Terminate(pid); err != nil {
		return pid, false, err
	}
	if grace <= 0 {
		grace = 5 * time.Second
	}
	deadline := time.Now().Add(grace)
	for {
		if !stillRunning() {
			removePIDFileOwned(homeDir, lock)
			return pid, true, nil
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !stillRunning() {
		removePIDFileOwned(homeDir, lock)
		return pid, true, nil
	}
	killErr := proc.Kill(pid)
	forceDeadline := time.Now().Add(grace)
	for {
		if !stillRunning() {
			removePIDFileOwned(homeDir, lock)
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

func listenerAccepting(addr string) bool {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return false
	}
	if parts, err := SplitListen(trimmed); err == nil && len(parts) > 0 {
		trimmed = strings.TrimSpace(parts[0])
	}
	target, err := ParseListenTarget(trimmed)
	if err != nil {
		return false
	}
	network, dialAddr := "tcp", DialAddress(trimmed)
	if target.Kind != "tcp" {
		network, dialAddr = "unix", target.Path
	}
	conn, err := net.DialTimeout(network, dialAddr, 100*time.Millisecond)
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
