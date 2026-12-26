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
	return defaultWindowsProcOps().processTreeAlive(pid, rootComplete, identity)
}

func (ops windowsProcOps) processTreeAlive(pid int, rootComplete bool, identity string) bool {
	rootStart, anchored := rootStartFromIdentity(identity)
	if pid <= 0 || !anchored {
		// Without an anchor nothing under this PID can be proven to be ours.
		return false
	}
	current, exists, err := ops.queryIdentity(pid)
	if err != nil {
		// An unreadable root is not evidence of exit; retain the bounded verification failure.
		return true
	}
	rootIsOurs := exists && current == identity
	if !rootComplete && rootIsOurs && ProcessAlive(pid) {
		return true
	}
	// The root may be gone, or its PID may already belong to somebody else. The tree is still
	// anchored on the root's start time, so its descendants are found either way.
	descendants, err := ops.listTree(uint32(pid), rootStart)
	if err != nil {
		// A failed snapshot is not evidence that the tree exited; the force phase must still run.
		return true
	}
	for _, descendant := range descendants {
		if ProcessAlive(int(descendant)) {
			return true
		}
	}
	return false
}

func signalOwnedProcessTree(pid int, force bool, identity string) {
	defaultWindowsProcOps().signalOwnedProcessTree(pid, force, identity)
}

func (ops windowsProcOps) signalOwnedProcessTree(pid int, force bool, identity string) {
	rootStart, anchored := rootStartFromIdentity(identity)
	if !anchored {
		// Without an anchor nothing under this PID can be proven to be ours.
		return
	}
	// Only the process the caller spawned may be signalled. A recycled PID belongs to somebody
	// else and is left alone, while the descendants of the original root are still cleaned up.
	ours, err := ops.rootStillOurs(pid, identity)
	if err != nil {
		return
	}
	ops.signalTree(pid, force, ours, rootStart)
}

func (ops windowsProcOps) shutdownOps() processTreeOps {
	return processTreeOps{
		phase:  ops.phaseDuration(),
		alive:  ops.processTreeAlive,
		signal: ops.signalOwnedProcessTree,
	}
}

// rootStillOurs reports whether pid is still held by the process identity was captured from.
// Unlike processIdentityMatches, an absent PID is not ours: taskkill cannot reach the
// descendants of a PID that no longer exists, and a PID that is free now may belong to somebody
// else by the time the signal lands.
func rootStillOurs(pid int, identity string) (bool, error) {
	return rootStillOursWith(queryProcessIdentityPlatform, pid, identity)
}

func (ops windowsProcOps) rootStillOurs(pid int, identity string) (bool, error) {
	return rootStillOursWith(ops.queryIdentity, pid, identity)
}

func rootStillOursWith(query processIdentityQuery, pid int, identity string) (bool, error) {
	if identity == "" {
		return false, nil
	}
	current, exists, err := query(pid)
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
	defaultWindowsProcOps().signalTree(pid, force, true, 0)
}

// signalTree signals the root when the caller still owns it, then force-kills the descendants
// anchored on rootStart (0 when the caller has no anchor).
func (ops windowsProcOps) signalTree(pid int, force bool, signalTheRoot bool, rootStart int64) {
	if signalTheRoot {
		if force && rootStart > 0 {
			terminateOwnedRoot(uint32(pid), rootStart)
		} else {
			signalRoot(pid, force, ops.phaseDuration())
		}
	}
	if force {
		// An exited root cannot anchor taskkill /T. Keep retrying snapshots through the bounded force phase.
		ops.forceKillDescendants(pid, rootStart, ops.phaseDuration())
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

func signalRoot(pid int, force bool, timeout time.Duration) {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := CommandContext(ctx, "taskkill", args...)
	cmd.SysProcAttr = OwnProcessGroup(cmd.SysProcAttr)
	_ = cmd.Run()
}
