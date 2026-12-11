package tray

import (
	"context"
	"fmt"
	"log"

	"github.com/ByteTrue/byspace/internal/server"
)

// trayMenuActions builds the four menu actions — Check for updates, Restart now, Open interface
// and Quit. Each one asks the daemon: nothing here decides what an update, a restart or a stop
// does. open is what "Open interface" opens the local daemon's web address with, quit stops the
// tray, and render shows one line of the daemon's update state in the menu.
func trayMenuActions(connection *daemonConnection, open func(url string) error, quit func(), render func(label string)) trayCallbacks {
	return trayCallbacks{
		onOpen: func() {
			_ = open(BuildLocalWebURL(connection.addr(), ""))
		},
		onOpenURL: func(rawURL string) {
			_ = open(BuildLocalWebURL(connection.addr(), rawURL))
		},
		onCheck: func() {
			state, refusal, err := connection.CheckForUpdates(context.Background(), func(progress server.UpdateProgress) {
				if label := trayProgressLabel(progress); label != "" {
					render(label)
				}
			})
			switch {
			case err != nil:
				log.Printf("byspace tray: check for updates failed: %v", err)
				render("Update failed: " + err.Error())
			case refusal != "" && refusal != server.UpdateRefusalNotNewer:
				render(trayRefusalLabel(refusal))
			default:
				render(trayUpdateLabel(state))
			}
		},
		onRestart: func() {
			if err := connection.RestartNow(context.Background()); err != nil {
				log.Printf("byspace tray: restart ask failed: %v", err)
			}
		},
		onQuit: func() {
			if err := connection.Stop(context.Background()); err != nil {
				log.Printf("byspace tray: stop ask failed: %v", err)
			}
			// The tray stops whether or not the daemon answered: quitting must not hang on a
			// daemon that is already gone.
			quit()
		},
	}
}

// trayUpdateLabel renders the daemon's snapshot as the menu's one update line. An empty label
// hides the line: nothing is installed, nothing is available and nothing is in flight.
func trayUpdateLabel(state server.UpdateState) string {
	switch {
	case state.Phase == server.UpdatePhaseChecking:
		return "Checking for updates…"
	case state.Phase == server.UpdatePhaseDownloading:
		return "Downloading update" + trayDownloadPercent(state.DownloadedBytes, state.TotalBytes)
	case state.Phase == server.UpdatePhaseInstalling:
		return "Installing update…"
	case state.PendingRestart && state.InstalledVersion != nil:
		return fmt.Sprintf("Update %s installed · waiting for an idle moment", *state.InstalledVersion)
	case state.Error != nil:
		return "Update failed: " + *state.Error
	case state.UpdateAvailable && state.LatestVersion != nil:
		return fmt.Sprintf("Update %s available", *state.LatestVersion)
	default:
		return ""
	}
}

// trayProgressLabel renders one phase the daemon reported while a run is in flight.
func trayProgressLabel(progress server.UpdateProgress) string {
	switch progress.Phase {
	case server.UpdatePhaseChecking:
		return "Checking for updates…"
	case server.UpdatePhaseDownloading:
		return "Downloading update" + trayDownloadPercent(progress.DownloadedBytes, progress.TotalBytes)
	case server.UpdatePhaseInstalling:
		return "Installing update…"
	default:
		return ""
	}
}

// trayRefusalLabel says why the daemon refused an install. A refusal that means "already current"
// says nothing: the snapshot says that already.
func trayRefusalLabel(refusal string) string {
	switch refusal {
	case server.UpdateRefusalNotReleaseBuild:
		return "Update refused: this build is not a release build"
	case server.UpdateRefusalChecksumMissing:
		return "Update refused: the release publishes no checksum"
	case server.UpdateRefusalAlreadyUpdating:
		return "An update is already running"
	default:
		return ""
	}
}

// trayDownloadPercent renders how much of a download has arrived, or nothing while the total is
// unknown.
func trayDownloadPercent(downloaded, total int64) string {
	if total <= 0 {
		return "…"
	}
	percent := downloaded * 100 / total
	if percent > 100 {
		percent = 100
	}
	return fmt.Sprintf(" %d%%…", percent)
}
