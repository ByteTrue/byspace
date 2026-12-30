package proc

import (
	"fmt"
	"time"
)

const defaultProcessTreeShutdownPhase = 2 * time.Second

// processTreeOps carries the bounded shutdown policy for one tree. Each call owns its copy, so
// normal exit and timeout paths running in parallel never share mutable phase or signal state.
type processTreeOps struct {
	phase  time.Duration
	alive  func(pid int, rootComplete bool, identity string) bool
	signal func(pid int, force bool, identity string)
}

func defaultProcessTreeOps() processTreeOps {
	return processTreeOps{
		phase:  defaultProcessTreeShutdownPhase,
		alive:  processTreeAlivePlatform,
		signal: signalOwnedProcessTree,
	}
}

// WaitForProcessTreeExit only observes the original tree. On Windows the
// ConPTY host can outlive both the last job member and the worker.
func WaitForProcessTreeExit(pid int, identity string, timeout time.Duration) bool {
	return pid > 0 && identity != "" && waitForProcessTreeExit(processTreeAlivePlatform, pid, nil, false, identity, timeout)
}

// ShutdownProcessTree gives the whole tree a bounded graceful phase, then force-kills whatever
// remains. The caller retains ownership of exec.Cmd.Wait; done reports process/PTY completion.
func ShutdownProcessTree(pid int, done <-chan struct{}, identity string) error {
	return shutdownProcessTree(defaultProcessTreeOps(), pid, done, identity)
}

func shutdownProcessTree(ops processTreeOps, pid int, done <-chan struct{}, identity string) error {
	if pid <= 0 {
		return nil
	}
	if identity == "" {
		return fmt.Errorf("cannot verify process tree ownership (pid %d)", pid)
	}
	phase := ops.phase
	if phase <= 0 {
		phase = defaultProcessTreeShutdownPhase
	}
	rootComplete := channelClosed(done)
	if !ops.alive(pid, rootComplete, identity) {
		return nil
	}
	ops.signal(pid, false, identity)
	if waitForProcessTreeExit(ops.alive, pid, done, rootComplete, identity, phase) {
		return nil
	}
	ops.signal(pid, true, identity)
	if !waitForProcessTreeExit(ops.alive, pid, done, rootComplete, identity, phase) {
		return fmt.Errorf("process tree still alive after forced shutdown (pid %d)", pid)
	}
	return nil
}

func channelClosed(done <-chan struct{}) bool {
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

func waitForProcessTreeExit(alive func(pid int, rootComplete bool, identity string) bool, pid int, done <-chan struct{}, rootComplete bool, identity string, timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !alive(pid, rootComplete, identity) {
			return true
		}
		select {
		case <-done:
			rootComplete = true
			done = nil
		case <-ticker.C:
		case <-timer.C:
			return false
		}
	}
}
