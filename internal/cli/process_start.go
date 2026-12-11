package cli

import (
	"log"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/selfupdate"
	"github.com/ByteTrue/byspace/internal/tray"
)

// processStart runs what has to happen before this process does anything else, and reports
// whether the work moved to another executable and this one must exit.
//
// Three things live here because they are about the executable rather than about any command:
//
//   - A successor waits for the process it replaces, so a restart never races the port it takes
//     over (BYSPACE_REPLACES).
//   - A Windows download settles into its permanent folder and forwards to it, whatever it was
//     asked to do. It used to run only in the tray host, so a downloaded executable launched as a
//     daemon or as a command never settled.
//   - The leftovers beside the download it was forwarded from are cleared, and the forwarding
//     parent is told this process started.
//
// A forwarded process exits here: the settled copy is already doing the work.
func processStart() bool {
	selfupdate.AwaitPredecessor()
	if isBySpaceExecutable() {
		if from, to := selfupdate.Settle(tray.AskInstallFolder()); to != "" {
			if err := selfupdate.Forward(from, to); err == nil {
				return true
			} else {
				log.Printf("byspace: forward to %s failed: %v", to, err)
			}
		}
	}
	selfupdate.Settled()
	selfupdate.ReportStarted()
	return false
}

// isBySpaceExecutable reports whether the executable this process runs from is a BySpace one.
//
// Only a BySpace executable settles. The entry point is also driven in-process by the suite,
// whose binary sits in a temporary folder the settle logic reads as a download folder; settling
// that binary would install it into the user's home and forward to it, running the installed
// BySpace with the suite's arguments.
func isBySpaceExecutable() bool {
	exe, err := selfupdate.Executable()
	if err != nil || strings.TrimSpace(exe) == "" {
		return false
	}
	base := strings.ToLower(filepath.Base(exe))
	if strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe") {
		return false
	}
	return strings.HasPrefix(base, "byspace")
}
