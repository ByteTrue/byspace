package tray

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// The tray is the only difference between a headed and a headless BySpace. The daemon serves in
// both; a machine with a desktop shows this on top of it, and a machine without one runs exactly
// the same daemon with nothing to click.
//
// Every menu action asks the daemon in this process over the same RPCs the CLI and the web
// settings use, and renders the state snapshot it answers with. Nothing here looks a release up,
// downloads, stages, installs or relaunches anything.

// trayPollInterval is how often the menu re-reads the state the daemon holds.
const trayPollInterval = 10 * time.Second

// TrayHost is the tray half of the one process.
type TrayHost struct {
	// Version is what the menu's version line shows.
	Version string
	// Addr is where the daemon in this process answers.
	Addr string
	// HomeDir is the home whose CLI credential the tray presents, the way the CLI does.
	HomeDir string

	mu         sync.Mutex
	connection *daemonConnection
	state      trayViewState
}

// Available reports whether this process can show a tray.
//
// A machine with no desktop — a server, a container, a session without a window station — has
// none, and the daemon runs exactly the same without it. BYSPACE_HEADLESS_TRAY=1 is the switch
// for a machine that has a desktop and must not be given an icon.
func (t *TrayHost) Available() bool { return trayAvailable() }

// Run shows the tray and blocks until Stop is called or the platform closes it.
//
// It has to be called on the main goroutine: macOS and Windows both require their UI loop to own
// the process's main thread.
func (t *TrayHost) Run() error {
	t.mu.Lock()
	t.connection = &daemonConnection{addr: func() string { return t.Addr }, homeDir: t.HomeDir}
	t.state = trayViewState{version: t.Version, daemonLabel: t.daemonLabel()}
	connection := t.connection
	t.mu.Unlock()

	stop := make(chan struct{})
	defer close(stop)

	t.sync(connection)
	go t.poll(stop, connection)

	return runPlatformTray(t.snapshot(), trayMenuActions(connection, OpenLocalWebApp, t.Stop, t.renderUpdateLabel))
}

// Stop asks the tray to go away. The daemon keeps serving until the process is told to stop.
func (t *TrayHost) Stop() { stopPlatformTray() }

func (t *TrayHost) daemonLabel() string { return fmt.Sprintf("Daemon: %s", t.Addr) }

// poll re-reads the state the daemon holds. Reading it is not a check: the periodic check belongs
// to the daemon, and a daemon that cannot be reached leaves the last line on screen.
func (t *TrayHost) poll(stop <-chan struct{}, connection *daemonConnection) {
	ticker := time.NewTicker(trayPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			t.sync(connection)
		}
	}
}

func (t *TrayHost) sync(connection *daemonConnection) {
	label := ""
	if state, err := connection.UpdateState(context.Background()); err == nil {
		label = trayUpdateLabel(state)
	}
	t.mu.Lock()
	t.state.daemonLabel = t.daemonLabel()
	t.state.updateLabel = label
	snap := t.state
	t.mu.Unlock()
	updatePlatformTray(snap)
}

func (t *TrayHost) renderUpdateLabel(label string) {
	t.mu.Lock()
	t.state.updateLabel = label
	snap := t.state
	t.mu.Unlock()
	updatePlatformTray(snap)
}

func (t *TrayHost) snapshot() trayViewState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}
