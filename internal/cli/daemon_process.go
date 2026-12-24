package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/tray"
)

// errRestartUnderSupervisor ends a supervised daemon so the service manager starts the replacement.
//
// Not a failure: both systemd's Restart=on-failure and launchd's KeepAlive/SuccessfulExit=false
// restart on a non-zero exit and leave a clean exit alone, which is what makes daemon stop stick.
var errRestartUnderSupervisor = errors.New("restarting under the service manager")

// runDaemonProcess serves the daemon in this process. Running the executable is the daemon: there
// is no headless server command, no foreground mode and no tray command that starts a different
// kind of process. The only difference between a laptop and a server is whether this process can
// show a tray.
//
// It never opens the interface. Opening is a tray action and a command, never a side effect of
// starting.
func runDaemonProcess(version string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("byspace", flag.ContinueOnError)
	addr := fs.String("addr", "", "listen address (default "+defaultListenAddr()+")")
	homeDir := fs.String("home", "", "byspace home directory")
	relayURL := fs.String("relay", os.Getenv("BYSPACE_RELAY_ENDPOINT"), "replace the relay endpoints for this launch with one host:port or ws(s):// endpoint")
	relayUseTLS := fs.Bool("relay-use-tls", false, "use wss:// for the launch relay override and its pairing offer")
	if err := fs.Parse(args); err != nil {
		return err
	}
	addrExplicit := flagWasSet(fs, "addr")
	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}
	myPID := os.Getpid()

	// A second instance for the same home reports the daemon that owns it and exits. It neither
	// attaches to it nor takes it over: two processes must never fight over one daemon. The lock
	// is this home's own, so a daemon on another home or another port is a different daemon.
	if existing, ok := daemon.ReadPIDLock(resolvedHome); ok && existing.PID != myPID &&
		!daemon.IsStale(resolvedHome, existing) {
		listen := ""
		if existing.Listen != nil {
			listen = *existing.Listen
		}
		fmt.Fprintf(stdout, "already running  pid=%d  addr=%s\n", existing.PID, listen)
		return nil
	}
	if existing, ok := daemon.ReadPIDLock(resolvedHome); ok && existing.PID == myPID {
		// A leftover lock carrying a recycled pid equal to ours cannot be acquired by
		// WritePIDLock; this process is the only owner that pid names now.
		daemon.RemovePID(resolvedHome, myPID)
	}

	// The settings page saves daemon.listen; honouring it here is what makes the LAN toggle take
	// effect after a restart. An explicit --addr or BYSPACE_LISTEN still outranks it.
	listenAddr := resolveServeListenAddr(*addr, resolvedHome)
	listenParts, err := daemon.SplitListen(listenAddr)
	if err != nil {
		return err
	}
	listenOverridden := flagWasSet(fs, "addr") || strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")) != ""
	mainListenAddr := listenParts[0]

	startupExe, _ := selfupdate.Executable()
	exeName := ""
	if startupExe != "" {
		exeName = filepath.Base(startupExe)
	} else if exe, exeErr := os.Executable(); exeErr == nil {
		exeName = filepath.Base(exe)
	}
	// Acquire the home's lock before binding or applying any startup side effects. Two launches
	// racing for one home elect exactly one owner here; the loser reports the owner and exits.
	if err := daemon.WritePIDLock(resolvedHome, daemon.PIDLockInfo{
		PID:     myPID,
		Listen:  &listenAddr,
		ExeName: exeName,
	}); err != nil {
		if errors.Is(err, daemon.ErrPIDLockHeld) {
			existing, _ := daemon.ReadPIDLock(resolvedHome)
			listen := ""
			if existing.Listen != nil {
				listen = *existing.Listen
			}
			fmt.Fprintf(stdout, "already running  pid=%d  addr=%s\n", existing.PID, listen)
			return nil
		}
		return fmt.Errorf("record daemon pid lock: %w", err)
	}
	lock, ok := daemon.ReadPIDLock(resolvedHome)
	if !ok || lock.PID != myPID {
		daemon.RemovePID(resolvedHome, myPID)
		return errors.New("daemon pid lock changed during startup")
	}
	var removeOnce sync.Once
	removePID := func() { removeOnce.Do(func() { daemon.RemovePID(resolvedHome, myPID) }) }
	defer removePID()

	srv, err := server.New(server.Options{
		HomeDir: resolvedHome,
		Version: version,
		// Agents learn the address the daemon actually binds as BYSPACE_HOST, which for a unix
		// socket or a wildcard bind is not what was passed on the command line.
		ListenAddr:    mainListenAddr,
		RelayUseTLS:   *relayUseTLS,
		RelayOverride: strings.TrimSpace(*relayURL),
	})
	if err != nil {
		return err
	}
	var closeOnce sync.Once
	closeServer := func() { closeOnce.Do(func() { _ = srv.Close() }) }
	defer closeServer()

	// The daemon owns the start-at-login preference and applies it as it starts: the machine
	// follows the resolved preference from the moment the daemon runs, so a home that never wrote
	// the setting gets the registration it reports. The registration itself is the executor's job.
	srv.SetStartAtLoginApplier(func(enabled bool) error { return daemon.SetLoginRegistration(resolvedHome, enabled) })
	if err := srv.ApplyStartAtLogin(); err != nil {
		fmt.Fprintf(os.Stderr, "byspace daemon: could not apply start at login: %v\n", err)
	}
	stopJobs := server.StartLocalHostJobs(resolvedHome, srv.HasActiveAgentWork)
	defer stopJobs()
	// The daemon ships the skills, so an installed copy can be stale after an update. This runs on
	// the real entry point, not in server.New: constructing a server must not write to the user's
	// skill homes (tests and the offline pairing command also construct one).
	srv.AutoUpdateInstalledSkills()
	// Hook installation has the same constraint: it writes to the real agent config homes.
	srv.SyncTerminalAgentHooks()
	// The daemon's own update cadence: the periodic check and the idle watcher that relaunches it
	// into an installed update. It reaches the release feed, so it starts here too.
	srv.StartUpdateWatcher()

	// BYSPACE_LISTEN accepts tcp, unix socket and windows named pipe forms; see
	// daemon.ParseListenTarget for why sockets matter in restricted environments.
	listenTarget, err := daemon.ParseListenTarget(mainListenAddr)
	if err != nil {
		return err
	}
	ln, err := listenTarget.Listen()
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()
	listeners := daemon.NewDaemonListeners(srv, listenAddr, listenOverridden, func() daemon.ListenTarget {
		return listenTarget
	}, nil, 0)
	srv.SetListeners(listeners)
	if _, _, err := listeners.Apply(srv.Store().PersistedListenAddr()); err != nil {
		return err
	}
	defer listeners.Stop()
	ownerLn, err := server.StartOwnerListener(resolvedHome)
	if err != nil {
		return fmt.Errorf("start owner IPC listener: %w", err)
	}
	defer func() { _ = ownerLn.Close() }()
	boundAddr := listenTarget.Address()
	lock.Listen = &boundAddr
	lock.OwnerEndpoint = ownerLn.Endpoint()
	lock.ServerID = srv.ServerID()
	if err := daemon.UpdatePIDLock(srv.HomeDir(), lock, lock); err != nil {
		return fmt.Errorf("record daemon pid lock: %w", err)
	}

	heartbeatStop := make(chan struct{})
	defer close(heartbeatStop)
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-heartbeatStop:
				return
			case <-ticker.C:
				daemon.TouchPIDLockOwned(srv.HomeDir(), myPID)
			}
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The relay's lifecycle is owned by the server so a settings change takes effect without a
	// restart (see internal/server/relay_runtime.go). A --relay flag is an explicit override passed
	// through Options so the boot reconciliation never dials the persisted endpoints first.

	httpSrv := &http.Server{Handler: srv, ConnContext: server.OwnerConnContext}
	shutdownHTTP := func() {
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(sctx)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()
	go func() {
		if err := httpSrv.Serve(ownerLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, "owner IPC listener: %v\n", err)
		}
	}()

	fmt.Fprintf(stdout, "\u25cf byspace daemon (%s) listening on %s [serverId=%s]\n", version, listenTarget.Address(), srv.ServerID())

	// Headed and headless differ only by the tray. The tray has to own the main thread on the
	// platforms that have one, so the decision to stop or restart is taken on a goroutine and the
	// main thread waits for the tray - or, with no tray, for that decision.
	trayHost := &tray.TrayHost{
		Version: version,
		Addr:    daemon.DialAddress(boundAddr),
		HomeDir: srv.HomeDir(),
	}
	trayGone := make(chan struct{})
	done := make(chan struct{})
	var handoffErr error
	go func() {
		defer close(done)
		var control server.ControlRequest
		select {
		case err := <-serveErr:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				handoffErr = err
			}
			return
		case <-ctx.Done():
		case <-trayGone:
		case control = <-srv.ControlRequests():
		}
		shutdownHTTP()
		if !control.Restart {
			return
		}
		// The pid lock and owner socket have to go before the replacement starts, or it fails the
		// second-instance check or finds the owner socket still in use.
		removePID()
		_ = ownerLn.Close()
		closeServer()
		if daemon.Supervised() {
			handoffErr = errRestartUnderSupervisor
			return
		}
		// A restart asked for from the app has to pick up a saved daemon.listen. The address
		// resolved at this process's own startup is baked into the command line (or was never
		// there); unless the user or the environment owns it, drop it so the replacement resolves
		// the saved setting.
		restartArgs := args
		if !addrExplicit && strings.TrimSpace(os.Getenv("BYSPACE_LISTEN")) == "" {
			restartArgs = withoutFlag(args, "addr")
		}
		if _, spawnErr := daemon.StartBackgroundReplacement(startupExe, srv.HomeDir(), restartArgs, myPID); spawnErr != nil {
			fmt.Fprintf(os.Stderr, "daemon restart: %v\n", spawnErr)
		}
	}()

	if trayHost.Available() {
		if logFile := server.SetupDaemonLogFile(srv.HomeDir()); logFile != nil {
			defer logFile.Close()
		}
		go func() {
			<-done
			trayHost.Stop()
		}()
		_ = trayHost.Run()
		close(trayGone)
	}
	<-done
	return handoffErr
}

// runOpenInterface opens the interface of the daemon that is already running.
//
// Opening is its own small action: it starts nothing, and a machine with no browser to open is
// told the address instead.
func runOpenInterface(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	addr := fs.String("addr", "", "daemon address (default "+defaultListenAddr()+")")
	homeDir := fs.String("home", "", "byspace home directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	link := strings.TrimSpace(strings.Join(fs.Args(), " "))
	resolvedHome, err := home.Resolve(*homeDir)
	if err != nil {
		return err
	}
	daemonAddr, _ := runningDaemonAddr(*addr, resolvedHome)
	if daemonAddr == "" {
		return fmt.Errorf("no byspace daemon is running for %s; start it with byspace", resolvedHome)
	}
	url := tray.BuildLocalWebURL(daemonAddr, link)
	fmt.Fprintln(stdout, url)
	if os.Getenv("BYSPACE_E2E") == "1" {
		return nil
	}
	if !tray.CanLaunchDesktopBrowser(runtime.GOOS, os.Getenv("DISPLAY"), os.Getenv("WAYLAND_DISPLAY")) {
		return nil
	}
	return tray.OpenLocalWebApp(url)
}
