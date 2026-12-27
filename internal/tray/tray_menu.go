package tray

import (
	"context"
	"fmt"
	"log"

	"github.com/ByteTrue/byspace/internal/daemonapi"
)

// trayMenuActions builds the four menu actions — Check for updates, Restart now, Open interface
// and Quit. Each one asks the daemon: nothing here decides what an update, a restart or a stop
// does. open is what "Open interface" opens the local daemon's web address with, quit stops the
// tray, and render shows one line of the daemon's update state in the menu.
func trayMenuActions(words trayWords, connection *daemonConnection, open func(url string) error, quit func(), render func(label string)) trayCallbacks {
	return trayCallbacks{
		onOpen: func() {
			_ = open(BuildLocalWebURL(connection.addr(), ""))
		},
		onOpenURL: func(rawURL string) {
			_ = open(BuildLocalWebURL(connection.addr(), rawURL))
		},
		onCheck: func() {
			state, refusal, err := connection.CheckForUpdates(context.Background(), func(progress daemonapi.UpdateProgress) {
				if label := words.progressLabel(progress); label != "" {
					render(label)
				}
			})
			switch {
			case err != nil:
				log.Printf("byspace tray: check for updates failed: %v", err)
				render(words.failed + err.Error())
			case refusal != "" && refusal != daemonapi.UpdateRefusalNotNewer:
				render(words.refusalLabel(refusal))
			default:
				render(words.updateLabel(state))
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

// updateLabel renders the daemon's snapshot as the menu's one update line. An empty label
// hides the line: nothing is installed, nothing is available and nothing is in flight.
func (words trayWords) updateLabel(state daemonapi.UpdateState) string {
	if label := words.progressLabel(daemonapi.UpdateProgress{Phase: state.Phase, DownloadedBytes: state.DownloadedBytes, TotalBytes: state.TotalBytes}); label != "" {
		return label
	}
	switch {
	case state.PendingRestart && state.InstalledVersion != nil:
		return fmt.Sprintf(words.installed, *state.InstalledVersion)
	case state.Error != nil:
		return words.failed + *state.Error
	case state.UpdateAvailable && state.LatestVersion != nil:
		return fmt.Sprintf(words.available, *state.LatestVersion)
	default:
		return ""
	}
}

// progressLabel renders one phase the daemon reported while a run is in flight.
func (words trayWords) progressLabel(progress daemonapi.UpdateProgress) string {
	switch progress.Phase {
	case daemonapi.UpdatePhaseChecking:
		return words.checking
	case daemonapi.UpdatePhaseDownloading:
		return words.downloading + trayDownloadPercent(progress.DownloadedBytes, progress.TotalBytes)
	case daemonapi.UpdatePhaseInstalling:
		return words.installing
	default:
		return ""
	}
}

// refusalLabel says why the daemon refused an install. A refusal that means "already current"
// says nothing: the snapshot says that already.
func (words trayWords) refusalLabel(refusal string) string {
	switch refusal {
	case daemonapi.UpdateRefusalNotReleaseBuild:
		return words.notRelease
	case daemonapi.UpdateRefusalChecksumMissing:
		return words.noChecksum
	case daemonapi.UpdateRefusalAlreadyUpdating:
		return words.alreadyUpdating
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
