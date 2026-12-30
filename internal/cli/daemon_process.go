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
	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/tray"
)

// errRestartUnderSupervisor ends a supervised daemon so the service manager starts the replacement.
//
// Not a failure: both systemd's Restart=on-failure and launchd's KeepAlive/SuccessfulExit=false
// restart on a non-zero exit and leave a clean exit alone, which is what makes daemon stop stick.
var errRestartUnderSupervisor = errors.New("restarting under the service manager")

const daemonHeartbeatInterval = 30 * time.Second

// runDaemonProcess serves the daemon in this process. Running the executable is the daemon: there
// is no headless server command, no foreground mode and no tray command that starts a different
// kind of process. The only difference between a laptop and a server is whether this process can
// show a tray.
//
// It never opens the interface. Opening is a tray action and a command, never a side effect of
// starting.
func runDaemonProcess(version string, args []string, stdout, stderr io.Writer, heartbeat <-chan time.Time) (result error) {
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
	lock, err := daemon.AcquirePIDLock(resolvedHome, daemon.PIDLockInfo{
		PID:     myPID,
		Listen:  &listenAddr,
		ExeName: exeName,
	})
	if errors.Is(err, daemon.ErrPIDLockHeld) {
		listen := ""
		if lock.Listen != nil {
			listen = *lock.Listen
		}
		fmt.Fprintf(stdout, "already running  pid=%d  addr=%s\n", lock.PID, listen)
		return nil
	}
	if err != nil {
		return fmt.Errorf("record daemon pid lock: %w", err)
	}
	var removeOnce sync.Once
	removePID := func() { removeOnce.Do(func() { daemon.RemovePID(resolvedHome, lock) }) }
	defer removePID()

	lock.ServerID, err = home.GetOrCreateServerID(resolvedHome)
	if err != nil {
		return err
	}
	if err = daemon.UpdatePIDLock(resolvedHome, lock, lock); err != nil {
		return err
	}
	workers, err := terminal.NewWorkers(resolvedHome, startupExe, version, lock)
	if err != nil {
		return err
	}
	srv, err := server.New(server.Options{
		TerminalWorkers: workers,
		HomeDir:         resolvedHome,
		Version:         version,
		// Agents learn the address the daemon actually binds as BYSPACE_HOST, which for a unix
		// socket or a wildcard bind is not what was passed on the command line.
		ListenAddr:    mainListenAddr,
		RelayUseTLS:   *relayUseTLS,
		RelayOverride: strings.TrimSpace(*relayURL),
	})
	if err != nil {
		return err
	}
	// Capture before any new install. Only a ready daemon may retire a
	// predecessor, and only after its original workers have stopped.
	retire := selfupdate.OldImages(startupExe)
	cleanup := func() {
		if retire != nil && !workers.PreviousImageInUse() && retire() {
			retire = nil
		}
	}
	ready := false
	defer func() {
		if ready && result == nil {
			cleanup()
		}
	}()

	// Restart must close before spawning; startup failures and stops close on return.
	// Keep the first outcome so the common exit path reports it exactly once.
	closeServer := sync.OnceValue(srv.Close)
	defer func() {
		if err := closeServer(); err != nil {
			closeErr := fmt.Errorf("close daemon server: %w", err)
			if result == nil && daemon.Supervised() {
				// A service manager treats a non-zero exit as a restart. Report
				// the cleanup failure without undoing an intentional stop or
				// asking the manager to start a failed restart's replacement.
				fmt.Fprintln(stderr, "byspace:", closeErr)
				return
			}
			result = errors.Join(result, closeErr)
		}
	}()

	// The daemon owns the start-at-login preference and applies it as it starts: the machine
	// follows the resolved preference from the moment the daemon runs, so a home that never wrote
	// the setting gets the registration it reports. The registration itself is the executor's job.
	srv.SetStartAtLoginApplier(func(enabled bool, persist func() error) error {
		return daemon.SetLoginRegistration(resolvedHome, enabled, persist)
	})
	if err := srv.ApplyStartAtLogin(); err != nil {
		fmt.Fprintf(os.Stderr, "byspace daemon: could not apply start at login: %v\n", err)
	}
	stopJobs := srv.StartLocalHostJobs()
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

	ready = true
	cleanup()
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
		for {
			select {
			case err := <-serveErr:
				if err != nil && !errors.Is(err, http.ErrServerClosed) {
					handoffErr = err
				}
			case <-heartbeat:
				if err := daemon.TouchPIDLock(resolvedHome, lock); err != nil {
					handoffErr = fmt.Errorf("refresh daemon pid lock: %w", err)
				} else {
					cleanup()
					continue
				}
			case <-ctx.Done():
			case <-trayGone:
			case control = <-srv.ControlRequests():
			}
			break
		}
		shutdownHTTP()
		if !control.Restart {
			return
		}
		if !daemon.Supervised() {
			srv.PrepareTerminalHandoff()
		}
		// A failed close leaves resources a successor would collide with, so do not hand off.
		// Leave the pid lock and owner socket to the deferred cleanup and let the common exit
		// path report the failure (under a service manager it keeps the exit clean so the
		// manager does not start a replacement either).
		if err := closeServer(); err != nil || srv.StopRequested() {
			return
		}
		// The pid lock and owner socket have to go before the replacement starts, or it fails the
		// second-instance check or finds the owner socket still in use.
		removePID()
		_ = ownerLn.Close()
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
			handoffErr = errors.Join(fmt.Errorf("daemon restart: %w", spawnErr), terminal.StopPending(resolvedHome))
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
