//go:build windows

package proc

import (
	"strconv"
	"syscall"
	"time"
)

// OwnProcessGroup keeps console signals for the child separate from the daemon. Windows tree
// termination itself is addressed by the root PID through taskkill /T.
func OwnProcessGroup(attr *syscall.SysProcAttr) *syscall.SysProcAttr {
	if attr == nil {
		attr = &syscall.SysProcAttr{}
	}
	attr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
	return attr
}

func processTreeAlivePlatform(pid int, rootComplete bool, identity string) bool {
	rootStart, anchored := rootStartFromIdentity(identity)
	if pid <= 0 || !anchored {
		// Without an anchor nothing under this PID can be proven to be ours.
		return false
	}
	current, exists, err := queryProcessIdentity(pid)
	if err != nil {
		// The holder cannot be identified, so nothing here may be treated as ours.
		return false
	}
	rootIsOurs := exists && current == identity
	if !rootComplete && rootIsOurs && processAlive(pid) {
		return true
	}
	// The root may be gone, or its PID may already belong to somebody else. The tree is still
	// anchored on the root's start time, so its descendants are found either way.
	descendants, err := listDescendants(uint32(pid), rootStart)
	if err != nil {
		// A failed snapshot is not evidence that the tree exited; the force phase must still run.
		return true
	}
	for _, descendant := range descendants {
		if processAlive(int(descendant)) {
			return true
		}
	}
	return false
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	handle, err := syscall.OpenProcess(0x1000, false, uint32(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return false
	}
	defer func() { _ = syscall.CloseHandle(handle) }()
	var code uint32
	if err := syscall.GetExitCodeProcess(handle, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

func forceKillDescendants(pid int, rootStart int64, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		pids, err := listDescendants(uint32(pid), rootStart)
		if err == nil {
			live := make([]uint32, 0, len(pids))
			for _, descendant := range pids {
				if processAlive(int(descendant)) {
					live = append(live, descendant)
				}
			}
			if len(live) == 0 {
				return
			}
			terminateProcesses(live)
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func signalOwnedProcessTree(pid int, force bool, identity string) {
	rootStart, anchored := rootStartFromIdentity(identity)
	if !anchored {
		// Without an anchor nothing under this PID can be proven to be ours.
		return
	}
	// Only the process the caller spawned may be signalled. A recycled PID belongs to somebody
	// else and is left alone, while the descendants of the original root are still cleaned up.
	signalTree(pid, force, rootStillOurs(pid, identity), rootStart)
}

// rootStillOurs reports whether pid is still held by the process identity was captured from.
// Unlike processIdentityMatches, an absent PID is not ours: taskkill cannot reach the
// descendants of a PID that no longer exists, and a PID that is free now may belong to somebody
// else by the time the signal lands.
func rootStillOurs(pid int, identity string) bool {
	if identity == "" {
		return false
	}
	current, exists, err := queryProcessIdentity(pid)
	if err != nil {
		return false
	}
	return exists && current != "" && current == identity
}

// SignalProcessTree ends the root and everything it spawned. taskkill without /F is the
// graceful close request; /F handles console processes and children that ignored it.
func SignalProcessTree(pid int, force bool) {
	if pid <= 0 {
		return
	}
	signalTree(pid, force, true, 0)
}

// signalTree signals the root when the caller still owns it, then force-kills the descendants
// anchored on rootStart (0 when the caller has no anchor).
func signalTree(pid int, force bool, signalTheRoot bool, rootStart int64) {
	if signalTheRoot {
		signalRoot(pid, force)
	}
	if force {
		// An exited root cannot anchor taskkill /T. Keep retrying snapshots through the bounded force phase.
		forceKillDescendants(pid, rootStart, processTreeShutdownPhase)
	}
}

func signalRoot(pid int, force bool) {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	cmd := Command("taskkill", args...)
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	_ = cmd.Run()
}
