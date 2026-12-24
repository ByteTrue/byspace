package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// standInEnv marks the child that stands in for a daemon process; standInReadyEnv names the file
// the child writes once it is running so the parent can synchronize on a real process.
const (
	standInEnv      = "BYSPACE_DAEMON_STAND_IN"
	standInReadyEnv = "BYSPACE_DAEMON_STAND_IN_READY"
)

// TestDaemonProcessStandIn is not a test of anything: run as a child with standInEnv set, it is a
// process that does nothing until it is signalled. It binds no port and serves nothing. What it
// stands in for is the one thing a stop has to recognise about a daemon process — the executable
// it runs and the command line it was given.
func TestDaemonProcessStandIn(t *testing.T) {
	if os.Getenv(standInEnv) != "1" {
		t.Skip("runs only as the stand-in child")
	}
	if readyPath := os.Getenv(standInReadyEnv); readyPath != "" {
		if err := os.WriteFile(readyPath, []byte("ready"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Minute)
}

// startDaemonStandIn runs a copy of this test binary named fileName with args, the way a daemon
// process is launched, and reaps it in the background so a signalled process disappears at once
// instead of lingering as a zombie. It returns the path the executable was written to.
func startDaemonStandIn(t *testing.T, fileName string, args ...string) (string, *exec.Cmd) {
	t.Helper()
	body, err := os.ReadFile(currentExecutable(t))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "byspace-stand-in-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	executable := filepath.Join(dir, fileName)
	if err := os.WriteFile(executable, body, 0o755); err != nil {
		t.Fatal(err)
	}
	readyPath := executable + ".ready"
	cmd := exec.Command(executable, append([]string{"-test.run=^TestDaemonProcessStandIn$"}, args...)...)
	cmd.Env = append(os.Environ(), standInEnv+"=1", standInReadyEnv+"="+readyPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-exited
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(readyPath); err == nil {
			break
		}
		select {
		case <-exited:
			t.Fatalf("the stand-in process %d exited before it became ready", cmd.Process.Pid)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the stand-in process %d did not become ready", cmd.Process.Pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatalf("the stand-in process %d is not running", cmd.Process.Pid)
	}
	return executable, cmd
}

func currentExecutable(t *testing.T) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return executable
}

// requireStopped asserts that stop ended the process the lock recorded.
func requireStopped(t *testing.T, home string, cmd *exec.Cmd) {
	t.Helper()
	pid, stopped, err := StopRunningWithTimeout(home, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !stopped || pid != cmd.Process.Pid {
		t.Fatalf("stop reported pid=%d stopped=%v, want process %d stopped", pid, stopped, cmd.Process.Pid)
	}
	if ProcessAlive(cmd.Process.Pid) {
		t.Fatalf("process %d is still running", cmd.Process.Pid)
	}
	if _, ok := ReadPIDLock(home); ok {
		t.Fatal("the lock still describes a daemon")
	}
}

// Stop works against any daemon process: the executable the lock recorded is the identity, not
// the command line the process was started with.
//
// Requiring `serve` on the command line left a daemon hosted by the tray out of reach: stop
// reclaimed the lock, reported "not running", and the daemon kept serving.
func TestStopRunningSignalsADaemonProcessThatIsNotServe(t *testing.T) {
	name := standInFileName("byspace")
	_, cmd := startDaemonStandIn(t, name, "tray")
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: name}); err != nil {
		t.Fatal(err)
	}

	requireStopped(t, home, cmd)
}

// A lock that names no executable — an older home, or a caller that wrote only a pid — leaves the
// BySpace executable itself as the identity, whatever the process was asked to do.
func TestStopRunningSignalsADaemonTheLockDoesNotName(t *testing.T) {
	_, cmd := startDaemonStandIn(t, standInFileName("byspace"), "app")
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid}); err != nil {
		t.Fatal(err)
	}

	requireStopped(t, home, cmd)
}

// A daemon with an update installed runs an executable the lock did not name: installing on
// Windows moves the running file aside as `.old`. It is still the daemon to stop.
func TestStopRunningSignalsADaemonWhoseExecutableWasMovedAside(t *testing.T) {
	name := standInFileName("byspace")
	executable, cmd := startDaemonStandIn(t, name)
	if err := os.Rename(executable, executable+".old"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: name}); err != nil {
		t.Fatal(err)
	}

	requireStopped(t, home, cmd)
}

func TestStopRunningCanRecoverAnUnresponsiveOwner(t *testing.T) {
	for _, phase := range []string{"starting", "listener closed", "health stalled"} {
		t.Run(phase, func(t *testing.T) {
			name := standInFileName("byspace")
			_, cmd := startDaemonStandIn(t, name)
			home := t.TempDir()
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				<-r.Context().Done()
			}))
			t.Cleanup(server.Close)
			addr := server.Listener.Addr().String()
			lock := PIDLockInfo{PID: cmd.Process.Pid, ExeName: name, Listen: &addr}
			if phase != "starting" {
				lock.ServerID = "srv_owner"
			}
			if phase != "health stalled" {
				server.Close()
			}
			if err := WritePIDLock(home, lock); err != nil {
				t.Fatal(err)
			}
			requireStopped(t, home, cmd)
		})
	}
}

func TestStopRunningRechecksOwnershipAfterHealthProbe(t *testing.T) {
	name := standInFileName("byspace")
	_, cmd := startDaemonStandIn(t, name)
	home := t.TempDir()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		owner, ok := ReadPIDLock(home)
		if !ok {
			t.Error("missing initial lock")
			return
		}
		RemovePID(home, owner)
		if err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid()}); err != nil {
			t.Error(err)
			return
		}
		_, _ = w.Write([]byte(`{"serverId":"srv_owner"}`))
	}))
	t.Cleanup(server.Close)
	addr := server.Listener.Addr().String()
	if err := WritePIDLock(home, PIDLockInfo{PID: cmd.Process.Pid, ExeName: name, Listen: &addr, ServerID: "srv_owner"}); err != nil {
		t.Fatal(err)
	}
	if _, stopped, err := StopRunningWithTimeout(home, time.Second); stopped || err == nil {
		t.Errorf("ownership changed during probe: stopped=%v err=%v", stopped, err)
	}
	if successor, ok := ReadPIDLock(home); !ok || successor.PID != os.Getpid() || !ProcessAlive(cmd.Process.Pid) {
		t.Fatal("stop did not leave the former process and new owner alone")
	}
}

// A different installation can have the very same binary name and recycle a crashed
// daemon's pid. The start identity recorded at acquisition must still match at stop.
func TestStopRunningLeavesSameNameRecycledPIDAlone(t *testing.T) {
	name := standInFileName("byspace")
	_, child := startDaemonStandIn(t, name)
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: child.Process.Pid, ExeName: name}); err != nil {
		t.Fatal(err)
	}
	record, ok := ReadPIDLock(home)
	if !ok || record.ProcessIdentity == "" {
		t.Fatal("the lock did not record the process start identity")
	}
	record.ProcessIdentity = "previous-process"
	data, err := record.bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(PIDPath(home), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stopped, err := StopRunningWithTimeout(home, time.Second); err != nil || stopped {
		t.Fatalf("stale lock: stopped=%v err=%v", stopped, err)
	}
	if !ProcessAlive(child.Process.Pid) {
		t.Fatal("stop signalled a different instance of the same executable")
	}
	if _, ok := ReadPIDLock(home); ok {
		t.Fatal("the stale lock was not reclaimed")
	}
}

// A pid that is alive but runs something else has been recycled, and must not be signalled: stop
// reclaims the lock and leaves the process alone.
func TestStopRunningLeavesARecycledPidAlone(t *testing.T) {
	for name, lock := range map[string]PIDLockInfo{
		"a lock that names an executable": {ExeName: standInFileName("byspace")},
		"a lock that names none":          {},
	} {
		t.Run(name, func(t *testing.T) {
			_, cmd := startDaemonStandIn(t, standInFileName("editor"))
			lock.PID = cmd.Process.Pid
			home := t.TempDir()
			if err := WritePIDLock(home, lock); err != nil {
				t.Fatal(err)
			}

			pid, stopped, err := StopRunningWithTimeout(home, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if stopped {
				t.Fatalf("stop reported pid %d as stopped", pid)
			}
			if !ProcessAlive(cmd.Process.Pid) {
				t.Fatalf("stop signalled process %d, which is not the daemon", cmd.Process.Pid)
			}
			if _, ok := ReadPIDLock(home); ok {
				t.Fatal("the lock was not reclaimed")
			}
		})
	}
}
