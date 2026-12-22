//go:build windows

package proc

import (
	"context"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// OwnProcessGroup keeps console signals for the child separate from the daemon.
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
		// An unreadable root is not evidence of exit; retain the bounded verification failure.
		return true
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
	ours, err := rootStillOurs(pid, identity)
	if err != nil {
		return
	}
	signalTree(pid, force, ours, rootStart)
}

// rootStillOurs reports whether pid is still held by the process identity was captured from.
// Unlike processIdentityMatches, an absent PID is not ours: taskkill cannot reach the
// descendants of a PID that no longer exists, and a PID that is free now may belong to somebody
// else by the time the signal lands.
func rootStillOurs(pid int, identity string) (bool, error) {
	if identity == "" {
		return false, nil
	}
	current, exists, err := queryProcessIdentity(pid)
	if err != nil {
		return false, err
	}
	return exists && current != "" && current == identity, nil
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
		if force && rootStart > 0 {
			terminateOwnedRoot(uint32(pid), rootStart)
		} else {
			signalRoot(pid, force)
		}
	}
	if force {
		// An exited root cannot anchor taskkill /T. Keep retrying snapshots through the bounded force phase.
		forceKillDescendants(pid, rootStart, processTreeShutdownPhase)
	}
}

// taskkill may time out or be unavailable. In the force phase, verify the
// creation time on the very handle we terminate so a reused PID is safe.
func terminateOwnedRoot(pid uint32, rootStart int64) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	if started, ok := handleStartTime(h); ok && started == rootStart {
		_ = windows.TerminateProcess(h, 1)
	}
}

func signalRoot(pid int, force bool) {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	ctx, cancel := context.WithTimeout(context.Background(), processTreeShutdownPhase)
	defer cancel()
	cmd := CommandContext(ctx, "taskkill", args...)
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	_ = cmd.Run()
}
