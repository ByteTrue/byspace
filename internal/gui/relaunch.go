package gui

import (
	"log"

	"github.com/ByteTrue/byspace/internal/selfupdate"
)

// relaunchApp starts a replacement of this app process and reports whether one was spawned.
//
// The daemon runs inside this process, so its restart is a handoff: the successor waits for this
// pid (BYSPACE_REPLACES) before taking the single-instance lock and the daemon port. The daemon
// asks for it through the control channel when a restart is due — an explicit one, or the idle
// watcher handing off an installed update — and the executable it starts is whatever the daemon's
// update installed.
func relaunchApp(showMain bool) bool {
	var err error
	if bundle := selfupdate.Bundle(); bundle != "" {
		err = selfupdate.RelaunchApp(bundle, showMain)
	} else if exe, exeErr := selfupdate.Executable(); exeErr != nil {
		err = exeErr
	} else {
		err = selfupdate.RelaunchBinary(exe, showMain)
	}
	if err != nil {
		log.Printf("byspace relaunch failed: %v", err)
		return false
	}
	return true
}
