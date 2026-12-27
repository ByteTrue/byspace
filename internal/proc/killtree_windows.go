//go:build windows

package proc

import (
	"errors"
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// cancelTree ensures that when a CommandContext ends on Windows, all descendant processes
// (e.g., node.exe spawned under a .cmd wrapper) are terminated as well (ported from magpie's
// internal/proc/killtree_windows.go / #2341).
func cancelTree(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			killDescendants(cmd.Process.Pid)
			return cmd.Process.Kill()
		}
		return nil
	}
}

// windowsProcOps is the explicit platform adapter for Windows process-tree inspection and
// termination. Each shutdown operation builds its own copy rather than overriding package globals.
type windowsProcOps struct {
	phase                 time.Duration
	createProcessSnapshot func(flags, pid uint32) (windows.Handle, error)
	processStartTime      func(pid uint32) (int64, bool)
	terminateProcesses    func(pids []uint32)
	queryIdentity         processIdentityQuery
	listDescendants       func(pid uint32, rootStart int64) ([]uint32, error)
}

func defaultWindowsProcOps() windowsProcOps {
	return windowsProcOps{
		phase:                 defaultProcessTreeShutdownPhase,
		createProcessSnapshot: windows.CreateToolhelp32Snapshot,
		processStartTime:      procStartTime,
		terminateProcesses:    killAll,
		queryIdentity:         queryProcessIdentityPlatform,
	}
}

func (ops windowsProcOps) phaseDuration() time.Duration {
	if ops.phase <= 0 {
		return defaultProcessTreeShutdownPhase
	}
	return ops.phase
}

func killDescendants(pid int) {
	defaultWindowsProcOps().killDescendants(pid)
}

func (ops windowsProcOps) killDescendants(pid int) {
	pids, err := ops.listTree(uint32(pid), 0)
	if err != nil {
		return
	}
	ops.terminateProcesses(pids)
}

func killAll(pids []uint32) {
	for _, d := range pids {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, d)
		if err != nil {
			continue
		}
		_ = windows.TerminateProcess(h, 1)
		_ = windows.CloseHandle(h)
	}
}

func (ops windowsProcOps) listTree(pid uint32, rootStart int64) ([]uint32, error) {
	if ops.listDescendants != nil {
		return ops.listDescendants(pid, rootStart)
	}
	return ops.descendants(pid, rootStart)
}

func descendants(pid uint32, rootStart int64) ([]uint32, error) {
	return defaultWindowsProcOps().descendants(pid, rootStart)
}

// descendants lists the tree hanging off pid. rootStart is the start time of the process the
// tree was anchored on, or 0 when the caller has no anchor.
//
// The anchor is what keeps a recycled PID from hiding the tree. A PID belongs to the newest
// process that claimed it, so a child older than the current holder cannot be that holder's; it
// belongs to an earlier owner, and the only earlier owner this tree cares about is the root the
// caller spawned. Such a child is kept when it was created after that root started, and every
// child of a foreign holder is dropped.
func (ops windowsProcOps) descendants(pid uint32, rootStart int64) ([]uint32, error) {
	var snap windows.Handle
	var err error
	// Windows documents ERROR_BAD_LENGTH as transient while processes are being created or exited.
	for attempt := 0; attempt < 3; attempt++ {
		snap, err = ops.createProcessSnapshot(windows.TH32CS_SNAPPROCESS, 0)
		if !errors.Is(err, windows.ERROR_BAD_LENGTH) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	kids := map[uint32][]uint32{}
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ProcessID != e.ParentProcessID {
			kids[e.ParentProcessID] = append(kids[e.ParentProcessID], e.ProcessID)
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	var out []uint32
	seen := map[uint32]bool{pid: true}
	queue := []uint32{pid}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		parentStart, parentResolves := ops.processStartTime(parent)
		for _, child := range kids[parent] {
			if seen[child] {
				continue
			}
			if parent == pid && rootStart > 0 {
				if !ops.rootChildIsOurs(child, rootStart, parentStart, parentResolves) {
					continue
				}
			} else if parentResolves {
				// Deeper in the tree, or unanchored: a child must be newer than the parent it hangs
				// off, which is what keeps a recycled PID out of the walk.
				if childStart, readable := ops.processStartTime(child); !readable || childStart < parentStart {
					continue
				}
			}
			seen[child] = true
			out = append(out, child)
			queue = append(queue, child)
		}
	}
	return out, nil
}

// rootChildIsOurs reports whether a child of the root PID belongs to the tree anchored on
// rootStart. holderStart is the start time of whatever holds the root PID now, when it resolves.
func (ops windowsProcOps) rootChildIsOurs(child uint32, rootStart, holderStart int64, holderResolves bool) bool {
	childStart, readable := ops.processStartTime(child)
	switch {
	case holderResolves && holderStart != rootStart:
		// Somebody else owns the root PID now: only a child created while our root was alive can
		// be ours, and none of them can belong to the new holder.
		return readable && childStart >= rootStart && childStart < holderStart
	case holderResolves:
		// Our root still holds the PID, so a child is ours once its start time proves it was
		// created after the root.
		return readable && childStart >= rootStart
	case readable:
		return childStart >= rootStart
	default:
		// Nothing holds the root PID and the child's start time cannot be read: the PID was ours
		// until the root exited, so its children are ours.
		return true
	}
}

func forceKillDescendants(pid int, rootStart int64, timeout time.Duration) {
	defaultWindowsProcOps().forceKillDescendants(pid, rootStart, timeout)
}

func (ops windowsProcOps) forceKillDescendants(pid int, rootStart int64, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		pids, err := ops.listTree(uint32(pid), rootStart)
		if err == nil {
			live := make([]uint32, 0, len(pids))
			for _, descendant := range pids {
				if ProcessAlive(int(descendant)) {
					live = append(live, descendant)
				}
			}
			if len(live) == 0 {
				return
			}
			ops.terminateProcesses(live)
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func procStartTime(pid uint32) (int64, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(h)
	return handleStartTime(h)
}

func handleStartTime(h windows.Handle) (int64, bool) {
	var c, x, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &c, &x, &k, &u); err != nil {
		return 0, false
	}
	return int64(c.HighDateTime)<<32 | int64(c.LowDateTime), true
}
