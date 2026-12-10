package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"strconv"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/gui/autostart"
	"github.com/ByteTrue/byspace/internal/proc"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

const defaultDesktopDaemonAddr = "127.0.0.1:6777"

// NormalizeDeepLink turns a byspace:// URL or #offer=... fragment into the initial SPA path/hash.
func NormalizeDeepLink(link string) string {
	trimmed := strings.TrimSpace(link)
	if trimmed == "" {
		return "/"
	}
	if strings.HasPrefix(trimmed, "byspace://") {
		rest := strings.TrimPrefix(trimmed, "byspace://")
		rest = strings.TrimPrefix(rest, "/")
		if strings.HasPrefix(rest, "#") {
			return "/" + rest
		}
		if strings.HasPrefix(rest, "offer=") {
			return "/#" + rest
		}
		return "/" + rest
	}
	if strings.HasPrefix(trimmed, "#") {
		return "/" + trimmed
	}
	return "/"
}

// ResolveDesktopListenAddr returns where the desktop app should bind the daemon.
//
// Respects BYSPACE_LISTEN and BYSPACE_PORT, then the home's saved `daemon.listen` (the settings
// page writes it when LAN access is toggled), then the dev port for a repository checkout so dev
// desktop runs never collide with the production daemon on 6777.
func ResolveDesktopListenAddr(homeDir string) string {
	if v := strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")); v != "" {
		return v
	}
	if p := strings.TrimSpace(os.Getenv("BYSPACE_PORT")); p != "" {
		if strings.Contains(p, ":") {
			return p
		}
		return "127.0.0.1:" + p
	}
	if homeDir != "" {
		if saved := store.New(homeDir).PersistedListenAddr(); saved != "" {
			return saved
		}
	}
	if h := strings.TrimSpace(os.Getenv("BYSPACE_HOME")); strings.Contains(filepath.ToSlash(h), ".dev/byspace-home") {
		return "127.0.0.1:6778"
	}
	return defaultDesktopDaemonAddr
}

// ProbeDaemonInfo queries /health on addr and returns whether a daemon is answering along with its version.
func ProbeDaemonInfo(addr string) (ok bool, version string) {
	target, err := daemon.ParseListenTarget(daemon.DialAddress(addr))
	if err != nil || target.Kind != "tcp" {
		return false, ""
	}
	client := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := client.Get("http://" + target.Address() + "/health")
	if err != nil {
		return false, ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, ""
	}
	var payload struct {
		OK      bool   `json:"ok"`
		Status  string `json:"status"`
		Version string `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return false, ""
	}
	healthy := payload.OK || strings.EqualFold(payload.Status, "ok")
	return healthy, payload.Version
}

// ProbeDaemonHealth reports whether a BySpace daemon is already answering /health on addr.
func ProbeDaemonHealth(addr string) bool {
	ok, _ := ProbeDaemonInfo(addr)
	return ok
}

// DaemonHostStatus describes who is currently serving the local daemon port (ported from
// magpie's gatewayFixJSON / ServedBy).
type DaemonHostStatus struct {
	InProcess      bool   `json:"inProcess"`
	Healthy        bool   `json:"healthy"`
	Addr           string `json:"addr"`
	RunningVersion string `json:"runningVersion,omitempty"`
	ExternalPID    int    `json:"externalPid,omitempty"`
	ExternalPath   string `json:"externalPath,omitempty"`
	Reason         string `json:"reason,omitempty"` // "" | "external-byspace" | "container" | "not-byspace" | "offline"
}

// DaemonSupervisor manages the Magpie-style primary/replica daemon lifecycle for the desktop app:
// if an external daemon is already listening on Addr, the desktop app attaches to it and polls
// every WatchInterval; if it exits (or was never running), the desktop app seamlessly starts an
// in-process server.Server on Addr.
type DaemonSupervisor struct {
	// Addr is the address clients dial. A wildcard listen is reached through loopback, so this is
	// not always the bind target.
	Addr string
	// ListenAddr is the target the in-process daemon binds: it may be a wildcard host or a socket.
	ListenAddr    string
	HomeDir       string
	Version       string
	WatchInterval time.Duration

	// onControlRequest handles a client's restart/stop ask; the app supplies it (see SetControlHandler).
	onControlRequest func(server.ControlRequest)

	mu        sync.Mutex
	srv       *server.Server
	httpSrv   *http.Server
	ln        net.Listener
	ownsPID   int
	lastBusy  time.Time
	stopWatch chan struct{}
	closed    bool
}

// Start either attaches to an existing daemon on Addr (and watches for its exit) or starts an
// in-process daemon immediately.
func (d *DaemonSupervisor) Start() error {
	d.mu.Lock()
	if d.ListenAddr == "" {
		if d.Addr != "" {
			// The caller named an address to serve on (the tests do this); it doubles as the bind
			// target unless a separate one was given.
			d.ListenAddr = d.Addr
		} else {
			d.ListenAddr = ResolveDesktopListenAddr(d.HomeDir)
		}
	}
	if d.Addr == "" {
		d.Addr = daemon.DialAddress(d.ListenAddr)
	}
	if d.WatchInterval <= 0 {
		d.WatchInterval = 15 * time.Second
	}
	if d.stopWatch == nil {
		d.stopWatch = make(chan struct{})
	}
	addr := d.Addr
	d.mu.Unlock()

	if !ProbeDaemonHealth(addr) {
		if err := d.startInProcess(); err != nil && !ProbeDaemonHealth(addr) {
			return err
		}
	}

	go d.watchLoop()
	return nil
}

// SetControlHandler installs the app's handler for a client's restart/stop ask. Called after Start,
// which is when the app has the window and updater the restart needs.
func (d *DaemonSupervisor) SetControlHandler(handler func(server.ControlRequest)) {
	d.mu.Lock()
	d.onControlRequest = handler
	d.mu.Unlock()
}

// OwnsInProcessDaemon reports whether this desktop process is currently serving the daemon in-process.
func (d *DaemonSupervisor) OwnsInProcessDaemon() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.srv != nil
}

// Status inspects the current daemon ownership and any external process holding Addr.
func (d *DaemonSupervisor) Status() DaemonHostStatus {
	if d == nil {
		return DaemonHostStatus{}
	}
	d.mu.Lock()
	owned := d.srv != nil
	addr := d.Addr
	ver := d.Version
	d.mu.Unlock()

	if owned {
		return DaemonHostStatus{
			InProcess:      true,
			Healthy:        true,
			Addr:           addr,
			RunningVersion: ver,
		}
	}

	healthy, extVer := ProbeDaemonInfo(addr)
	st := DaemonHostStatus{
		InProcess:      false,
		Healthy:        healthy,
		Addr:           addr,
		RunningVersion: extVer,
		Reason:         "offline",
	}

	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return st
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return st
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	pids, _ := proc.ListeningOn(ctx, port)
	for _, pid := range pids {
		if pid == os.Getpid() {
			continue
		}
		st.ExternalPID = pid
		st.ExternalPath, _ = proc.Executable(pid)
		switch {
		case proc.IsContainerForwarder(st.ExternalPath):
			st.Reason = "container"
		case proc.IsBySpace(st.ExternalPath) || healthy:
			st.Reason = "external-byspace"
		default:
			st.Reason = "not-byspace"
		}
		break
	}
	if st.ExternalPID == 0 && healthy {
		st.Reason = "external-byspace"
	}
	return st
}

// StopExternalDaemon terminates an external BySpace daemon listening on Addr so a relaunched
// or taking-over process can bind the port with the new binary.
func (d *DaemonSupervisor) StopExternalDaemon() {
	if d == nil || d.OwnsInProcessDaemon() {
		return
	}
	st := d.Status()
	if st.Reason == "not-byspace" || st.Reason == "container" {
		return
	}
	if st.ExternalPID > 0 && (proc.IsBySpace(st.ExternalPath) || st.Healthy) {
		_ = proc.Terminate(st.ExternalPID)
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if !ProbeDaemonHealth(st.Addr) {
				break
			}
			time.Sleep(80 * time.Millisecond)
		}
		if ProbeDaemonHealth(st.Addr) {
			_ = proc.Kill(st.ExternalPID)
			time.Sleep(150 * time.Millisecond)
		}
	}
}

// TakeOver terminates an external BySpace daemon listening on Addr and starts the daemon
// in-process inside this desktop client (ported from magpie's takeOverGateway).
func (d *DaemonSupervisor) TakeOver() DaemonHostStatus {
	if d == nil {
		return DaemonHostStatus{}
	}
	if d.OwnsInProcessDaemon() {
		return d.Status()
	}
	st := d.Status()
	if st.Reason == "not-byspace" || st.Reason == "container" {
		return st
	}
	d.StopExternalDaemon()
	_ = d.startInProcess()
	return d.Status()
}

// daemonCloseDeadline bounds the in-process daemon shutdown. Both callers run on paths that must
// not stall: OnShutdown runs on the main UI thread, and the relaunch path exits the process right
// after. A daemon that has not closed by then is abandoned; the OS reclaims the listener.
const daemonCloseDeadline = 800 * time.Millisecond

// closeDaemonBounded shuts sup down on a helper goroutine so a stalled WebSocket or agent teardown
// never blocks the caller.
func closeDaemonBounded(sup *DaemonSupervisor) {
	if sup == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		_ = sup.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(daemonCloseDeadline):
	}
}

// BusyState reports whether the in-process daemon currently has any running agent turn or
// pending permission request, and the last timestamp at which it was observed busy.
func (d *DaemonSupervisor) BusyState() (busy bool, lastBusy time.Time) {
	if d == nil {
		return false, time.Time{}
	}
	d.mu.Lock()
	srv := d.srv
	last := d.lastBusy
	d.mu.Unlock()
	if srv != nil && srv.HasActiveAgentWork() {
		now := time.Now()
		d.mu.Lock()
		d.lastBusy = now
		d.mu.Unlock()
		return true, now
	}
	return false, last
}

func (d *DaemonSupervisor) watchLoop() {
	ticker := time.NewTicker(d.WatchInterval)
	defer ticker.Stop()
	for {
		select {
		case <-d.stopWatch:
			return
		case <-ticker.C:
			d.mu.Lock()
			closed := d.closed
			owned := d.srv != nil
			addr := d.Addr
			d.mu.Unlock()
			if closed {
				return
			}
			if !owned && !ProbeDaemonHealth(addr) {
				_ = d.startInProcess()
			}
		}
	}
}

func (d *DaemonSupervisor) startInProcess() error {
	d.mu.Lock()
	if d.closed || d.srv != nil {
		d.mu.Unlock()
		return nil
	}
	addr := d.Addr
	listenAddr := d.ListenAddr
	homeDir := d.HomeDir
	version := d.Version
	d.mu.Unlock()
	if listenAddr == "" {
		listenAddr = addr
	}

	target, err := daemon.ParseListenTarget(listenAddr)
	if err != nil {
		return err
	}
	ln, err := target.Listen()
	if err != nil {
		return err
	}
	boundAddr := target.Address()

	srv, err := server.New(server.Options{
		HomeDir:    homeDir,
		Version:    version,
		ListenAddr: boundAddr,
	})
	if err != nil {
		_ = ln.Close()
		return err
	}
	// The daemon owns the start-at-login preference; the registration itself stays in the
	// autostart executor, which the process serving the daemon installs.
	srv.SetStartAtLoginApplier(autostart.Set)
	// Daemon startup maintenance belongs here, not in server.New: tests and the offline pairing
	// command construct a server too, and this writes to the real user skill homes.
	srv.AutoUpdateInstalledSkills()
	srv.SyncTerminalAgentHooks()
	// The daemon's own update cadence: the periodic check and the idle watcher that relaunches it
	// into an installed update. It reaches the release feed, so it starts here too.
	srv.StartUpdateWatcher()

	myPID := os.Getpid()
	exeName := ""
	if exe, exeErr := os.Executable(); exeErr == nil {
		exeName = filepath.Base(exe)
	}
	_ = daemon.WritePIDLock(srv.HomeDir(), daemon.PIDLockInfo{
		PID:     myPID,
		Listen:  &boundAddr,
		ExeName: exeName,
	})

	httpSrv := &http.Server{Handler: srv}

	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		_ = ln.Close()
		_ = srv.Close()
		daemon.RemovePID(srv.HomeDir(), myPID)
		return fmt.Errorf("supervisor closed")
	}
	d.Addr = daemon.DialAddress(boundAddr)
	d.ListenAddr = boundAddr
	d.HomeDir = srv.HomeDir()
	d.srv = srv
	d.httpSrv = httpSrv
	d.ln = ln
	d.ownsPID = myPID
	d.mu.Unlock()

	stopWatch := d.stopWatch
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopWatch:
				return
			case <-ticker.C:
				d.mu.Lock()
				stillOwned := !d.closed && d.srv == srv
				d.mu.Unlock()
				if !stillOwned {
					return
				}
				daemon.TouchPIDLock(srv.HomeDir())
			}
		}
	}()

	go func() {
		_ = httpSrv.Serve(ln)
	}()

	// The way out for a client's restart/stop ask. Without this reader the ask lands in a channel
	// nobody drains and the app's restart button does nothing.
	go func() {
		for {
			select {
			case <-stopWatch:
				return
			case req := <-srv.ControlRequests():
				d.mu.Lock()
				handler := d.onControlRequest
				d.mu.Unlock()
				if handler == nil {
					log.Printf("byspace gui: daemon control requested with no handler: %s", req.Reason)
					continue
				}
				handler(req)
			}
		}
	}()
	return nil
}

// Close stops the watcher and shuts down the in-process daemon if this supervisor started one.
// An external daemon that was already running before the desktop app opened is left untouched.
func (d *DaemonSupervisor) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	if d.stopWatch != nil {
		close(d.stopWatch)
	}
	httpSrv := d.httpSrv
	srv := d.srv
	homeDir := d.HomeDir
	ownsPID := d.ownsPID
	d.httpSrv = nil
	d.srv = nil
	d.ln = nil
	d.mu.Unlock()

	if httpSrv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
	}
	if srv != nil {
		_ = srv.Close()
	}
	if ownsPID > 0 && homeDir != "" {
		daemon.RemovePID(homeDir, ownsPID)
	}
	return nil
}
