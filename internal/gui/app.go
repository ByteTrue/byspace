package gui

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
	"github.com/ByteTrue/byspace/internal/gui/autostart"
	"github.com/ByteTrue/byspace/internal/gui/awake"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/home/backup"
	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

//go:embed tray.png
var trayIconPNG []byte

//go:embed tray-template.png
var trayTemplatePNG []byte

type trayCallbacks struct {
	onOpen    func()
	onOpenURL func(url string)
	onRestart func()
	onCheck   func()
	onQuit    func()
}

type trayViewState struct {
	version     string
	daemonLabel string
	// updateLabel is the daemon's update state, rendered; it is never an action.
	updateLabel string
}

// StartLocalHostJobs runs the background jobs a local host owns and returns the function that
// stops them: holding sleep off while agents work, at the level the daemon's configuration names,
// and the periodic configuration backup.
//
// The keep-awake executor stays where it is; what changed is where its level comes from. The host
// keeps no setting of its own: it reads the daemon's configuration, the one channel the web
// settings and the CLI write.
func StartLocalHostJobs(homeDir string, hasActiveWork func() bool) func() {
	bgCtx, cancelBg := context.WithCancel(context.Background())

	var busyMu sync.Mutex
	var lastBusy time.Time
	go awake.Keep(bgCtx, func() awake.Level {
		return awake.NormalizeLevel(server.ResolveKeepAwake(store.New(homeDir).LoadDaemonConfig()["keepAwake"]))
	}, func() awake.State {
		if hasActiveWork != nil && hasActiveWork() {
			now := time.Now()
			busyMu.Lock()
			lastBusy = now
			busyMu.Unlock()
			return awake.State{Busy: true, Last: now}
		}
		busyMu.Lock()
		last := lastBusy
		busyMu.Unlock()
		return awake.State{Last: last}
	})

	if os.Getenv("BYSPACE_E2E") != "1" {
		go backup.StartPeriodic(bgCtx, homeDir)
	}
	return cancelBg
}

func setupDesktopLogFile(homeDir string) *os.File {
	if homeDir == "" {
		return nil
	}
	_ = os.MkdirAll(homeDir, 0o700)
	logPath := filepath.Join(homeDir, "daemon.log")
	if fi, err := os.Stat(logPath); err == nil && fi.Size() > 10<<20 {
		_ = os.Rename(logPath, logPath+".old")
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		log.SetOutput(f)
	} else {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
	}
	return f
}

func formatDaemonTrayLabel(st DaemonHostStatus) string {
	switch {
	case st.InProcess:
		return fmt.Sprintf("Daemon: %s", st.Addr)
	case st.Healthy:
		return fmt.Sprintf("Daemon: %s (external)", st.Addr)
	default:
		return fmt.Sprintf("Daemon: %s (starting…)", st.Addr)
	}
}

// Run starts the BySpace desktop supervisor and system tray, and opens the Local Web UI (or
// installed desktop PWA) when showMain is true or initialLink is non-empty.
func Run(version string, showMain bool, initialLink string) error {
	selfupdate.AwaitPredecessor()
	if from, to := selfupdate.Settle(askInstallFolder()); to != "" {
		if err := selfupdate.Forward(from, to); err == nil {
			return nil
		} else {
			log.Printf("byspace gui: forward to %s failed: %v", to, err)
		}
	}
	selfupdate.Settled()
	selfupdate.ReportStarted()
	homeDir, err := home.Resolve("")
	if err != nil {
		return fmt.Errorf("resolve byspace home: %w", err)
	}
	if acquireOrHandOverGUILock(homeDir, showMain, initialLink) {
		return nil
	}

	if logFile := setupDesktopLogFile(homeDir); logFile != nil {
		defer logFile.Close()
	}
	_ = autostart.Refresh()

	listenAddr := ResolveDesktopListenAddr(homeDir)
	sup := &DaemonSupervisor{
		Addr:       daemon.DialAddress(listenAddr),
		ListenAddr: listenAddr,
		HomeDir:    homeDir,
		Version:    version,
	}

	stopJobs := StartLocalHostJobs(homeDir, func() bool {
		busy, _ := sup.BusyState()
		return busy
	})
	defer stopJobs()

	var relaunchOnce sync.Once
	exitForRelaunch := func() {
		stopJobs()
		closeDaemonBounded(sup)
		os.Exit(0)
	}

	// The tray's side of the daemon API: every menu action asks the daemon through it.
	client := &daemonClient{
		addr: func() string {
			sup.mu.Lock()
			defer sup.mu.Unlock()
			return sup.Addr
		},
		homeDir: homeDir,
	}

	sup.SetControlHandler(func(req server.ControlRequest) {
		action := "stop"
		if req.Restart {
			action = "restart"
		}
		log.Printf("byspace gui: daemon %s requested by a client: %s", action, req.Reason)
		if !req.Restart {
			stopPlatformTray()
			return
		}
		relaunchOnce.Do(func() {
			if !relaunchApp(false) {
				return
			}
			exitForRelaunch()
		})
	})

	var trayMu sync.Mutex
	curTray := trayViewState{
		version:     version,
		daemonLabel: "Daemon: " + sup.Addr,
	}
	syncTray := func() {
		st := sup.Status()
		trayMu.Lock()
		label := curTray.updateLabel
		trayMu.Unlock()
		// Reading the state the daemon holds is not a check: the periodic check belongs to the
		// daemon, and a daemon that cannot be reached leaves the last line on screen.
		if state, err := client.UpdateState(context.Background()); err == nil {
			label = trayUpdateLabel(state)
		}
		trayMu.Lock()
		curTray.daemonLabel = formatDaemonTrayLabel(st)
		curTray.updateLabel = label
		snap := curTray
		trayMu.Unlock()
		updatePlatformTray(snap)
	}
	renderUpdateLabel := func(label string) {
		trayMu.Lock()
		curTray.updateLabel = label
		snap := curTray
		trayMu.Unlock()
		updatePlatformTray(snap)
	}

	if err := sup.Start(); err != nil {
		log.Printf("byspace gui: daemon supervisor warning: %v", err)
	}
	syncTray()

	if (showMain || strings.TrimSpace(initialLink) != "") &&
		canLaunchDesktopBrowser(runtime.GOOS, os.Getenv("DISPLAY"), os.Getenv("WAYLAND_DISPLAY")) {
		_ = OpenLocalWebApp(BuildLocalWebURL(sup.Addr, initialLink))
	}

	stopPoll := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopPoll:
				return
			case <-ticker.C:
				syncTray()
			}
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		select {
		case <-stopPoll:
		case <-sigCh:
			stopPlatformTray()
		}
	}()

	trayMu.Lock()
	initialSnap := curTray
	trayMu.Unlock()

	runErr := runPlatformTray(initialSnap, trayMenuActions(client, OpenLocalWebApp, stopPlatformTray, renderUpdateLabel))

	close(stopPoll)
	signal.Stop(sigCh)
	stopJobs()
	closeDaemonBounded(sup)
	return runErr
}
