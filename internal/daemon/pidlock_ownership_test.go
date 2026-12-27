package daemon

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testExecutableName(t *testing.T) string {
	t.Helper()
	return filepath.Base(currentExecutable(t))
}

func TestPIDLockRejectsSecondLiveOwner(t *testing.T) {
	home := t.TempDir()
	first := "127.0.0.1:6781"
	second := "127.0.0.1:6782"
	name := testExecutableName(t)
	if err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: name, Listen: &first}); err != nil {
		t.Fatal(err)
	}

	err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: name, Listen: &second})
	if !errors.Is(err, ErrPIDLockHeld) {
		t.Fatalf("second acquisition error = %v, want ErrPIDLockHeld", err)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("first lock disappeared")
	}
	if info.Listen == nil || *info.Listen != first {
		t.Fatalf("lock listen = %v, want the first owner's %q", info.Listen, first)
	}
}

func TestPIDLockReclaimsStaleLock(t *testing.T) {
	home := t.TempDir()
	first := "127.0.0.1:6781"
	second := "127.0.0.1:6782"
	if err := WritePIDLock(home, PIDLockInfo{PID: 999_999_999, Listen: &first}); err != nil {
		t.Fatal(err)
	}
	if err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: testExecutableName(t), Listen: &second}); err != nil {
		t.Fatalf("reclaiming stale lock: %v", err)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("new lock missing")
	}
	if info.PID != os.Getpid() || info.Listen == nil || *info.Listen != second {
		t.Fatalf("lock = %+v, want the new owner's metadata", info)
	}
}

// A lock from another host cannot name a local process. Treating its pid as alive would let a
// copied or shared home block this machine until the heartbeat expired.
func TestPIDLockFromAnotherHostIsStale(t *testing.T) {
	home := t.TempDir()
	listen := "127.0.0.1:6783"
	if err := WritePIDLock(home, PIDLockInfo{
		PID:      os.Getpid(),
		Hostname: "another-machine.invalid",
		ExeName:  testExecutableName(t),
		Listen:   &listen,
	}); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock missing")
	}
	if !IsStale(home, info) {
		t.Fatal("a lock recorded by another host must be stale here")
	}
	if _, alive := ReadPID(home); alive {
		t.Fatal("a lock recorded by another host was reported alive")
	}
}

// A pid that now runs a different executable has been recycled, even inside the heartbeat window.
func TestPIDLockIsStaleWhenPIDRunsAnotherExecutable(t *testing.T) {
	_, cmd := startDaemonStandIn(t, standInFileName("editor"))
	home := t.TempDir()
	listen := "127.0.0.1:6784"
	if err := WritePIDLock(home, PIDLockInfo{
		PID:     cmd.Process.Pid,
		ExeName: standInFileName("byspace"),
		Listen:  &listen,
	}); err != nil {
		t.Fatal(err)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock missing")
	}
	if !IsStale(home, info) {
		t.Fatal("a recycled pid running another executable must be stale")
	}
	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatal("the recycled process must not be signalled")
	}
}

// Stop checks the host recorded in the lock before signalling a local pid.
func TestStopRunningLeavesAProcessRecordedByAnotherHostAlone(t *testing.T) {
	_, cmd := startDaemonStandIn(t, standInFileName("byspace"))
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{
		PID:      cmd.Process.Pid,
		Hostname: "other-host.invalid",
		ExeName:  standInFileName("byspace"),
	}); err != nil {
		t.Fatal(err)
	}
	pid, stopped, err := StopRunningWithTimeout(home, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if stopped || pid != cmd.Process.Pid {
		t.Fatalf("stop = (%d, %v), want the local pid left alone", pid, stopped)
	}
	if !ProcessAlive(cmd.Process.Pid) {
		t.Fatal("stop signalled a process recorded by another host")
	}
	if _, ok := ReadPIDLock(home); ok {
		t.Fatal("the foreign-host lock was not reclaimed")
	}
}

func TestPIDLockUsesCurrentHostname(t *testing.T) {
	home := t.TempDir()
	if err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: testExecutableName(t)}); err != nil {
		t.Fatal(err)
	}
	info, _ := ReadPIDLock(home)
	host, _ := os.Hostname()
	if info.Hostname == "" || !strings.EqualFold(info.Hostname, host) {
		t.Fatalf("hostname = %q, want current host %q", info.Hostname, host)
	}
}

func TestUpdatePIDLockRequiresTheSameOwnerInstance(t *testing.T) {
	home := t.TempDir()
	listen := "127.0.0.1:6785"
	name := testExecutableName(t)
	if err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: name, Listen: &listen}); err != nil {
		t.Fatal(err)
	}
	owner, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock missing")
	}
	updatedListen := "127.0.0.1:6786"
	updated := owner
	updated.Listen = &updatedListen
	updated.OwnerEndpoint = "owner-endpoint"
	updated.ServerID = "srv_test"

	wrongStart := owner
	wrongStart.StartedAt = owner.StartedAt + "-old"
	if err := UpdatePIDLock(home, wrongStart, updated); !errors.Is(err, ErrPIDLockHeld) {
		t.Fatalf("update by a previous instance = %v, want ErrPIDLockHeld", err)
	}
	wrongPID := owner
	wrongPID.PID++
	if err := UpdatePIDLock(home, wrongPID, updated); !errors.Is(err, ErrPIDLockHeld) {
		t.Fatalf("update by another pid = %v, want ErrPIDLockHeld", err)
	}
	for _, change := range []func(*PIDLockInfo){
		func(next *PIDLockInfo) { next.PID++ },
		func(next *PIDLockInfo) { next.StartedAt += "-other" },
		func(next *PIDLockInfo) { next.Hostname += "-other" },
	} {
		next := updated
		change(&next)
		if err := UpdatePIDLock(home, owner, next); !errors.Is(err, ErrPIDLockHeld) {
			t.Fatalf("metadata update reassigned the owner to %+v: %v", next, err)
		}
	}
	if err := UpdatePIDLock(home, owner, updated); err != nil {
		t.Fatalf("owner update: %v", err)
	}
	got, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("lock disappeared after update")
	}
	if got.Listen == nil || *got.Listen != updatedListen || got.OwnerEndpoint != "owner-endpoint" ||
		got.ServerID != "srv_test" || got.StartedAt != owner.StartedAt {
		t.Fatalf("updated lock = %+v, want the owner's update", got)
	}
}

func TestTouchPIDLockOnlyTouchesOwnLock(t *testing.T) {
	home := t.TempDir()
	owner, err := AcquirePIDLock(home, PIDLockInfo{PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	other := owner
	other.PID++
	if err := TouchPIDLock(home, other); !errors.Is(err, ErrPIDLockHeld) {
		t.Fatalf("a different pid touched the lock: %v", err)
	}
	if err := TouchPIDLock(home, owner); err != nil {
		t.Fatalf("the lock owner could not refresh its heartbeat: %v", err)
	}
}

func TestPIDLockPreviousInstanceCannotRefreshOrRemoveSuccessor(t *testing.T) {
	home := t.TempDir()
	owner, err := AcquirePIDLock(home, PIDLockInfo{PID: os.Getpid()})
	if err != nil {
		t.Fatal(err)
	}
	contender, err := AcquirePIDLock(home, PIDLockInfo{PID: os.Getpid(), StartedAt: "contender"})
	if !errors.Is(err, ErrPIDLockHeld) || contender.StartedAt != owner.StartedAt || contender.PID != owner.PID {
		t.Fatalf("contender saw %+v, %v, want the elected owner", contender, err)
	}
	old := time.Now().Add(-2 * PidLockStaleAfter)
	if err := os.Chtimes(PIDPath(home), old, old); err != nil {
		t.Fatal(err)
	}
	next, err := AcquirePIDLock(home, PIDLockInfo{PID: owner.PID, StartedAt: "successor"})
	if err != nil {
		t.Fatal(err)
	}
	if err := TouchPIDLock(home, owner); !errors.Is(err, ErrPIDLockHeld) {
		t.Error("the old instance refreshed the successor's heartbeat")
	}
	RemovePID(home, owner)
	if got, ok := ReadPIDLock(home); !ok || got.StartedAt != next.StartedAt {
		t.Fatalf("the successor lost its lock: %+v", got)
	}
}

func TestWritePIDLockConcurrentGoroutinesElectOneOwner(t *testing.T) {
	home := t.TempDir()
	const racers = 8
	name := testExecutableName(t)
	type result struct {
		err    error
		listen string
	}
	start := make(chan struct{})
	results := make(chan result, racers)
	for i := 0; i < racers; i++ {
		listen := "127.0.0.1:" + strconv.Itoa(6800+i)
		go func() {
			<-start
			err := WritePIDLock(home, PIDLockInfo{PID: os.Getpid(), ExeName: name, Listen: &listen})
			results <- result{err: err, listen: listen}
		}()
	}
	close(start)
	winners := 0
	winnerListen := ""
	for i := 0; i < racers; i++ {
		res := <-results
		if res.err == nil {
			winners++
			winnerListen = res.listen
			continue
		}
		if !errors.Is(res.err, ErrPIDLockHeld) {
			t.Fatalf("unexpected acquisition error: %v", res.err)
		}
	}
	if winners != 1 {
		t.Fatalf("winners = %d, want exactly one", winners)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("winning lock missing")
	}
	if info.Listen == nil || *info.Listen != winnerListen {
		t.Fatalf("lock listen = %v, want winner's %q", info.Listen, winnerListen)
	}
}

func TestUpdatePIDLockRejectsMissingLock(t *testing.T) {
	home := t.TempDir()
	owner := PIDLockInfo{PID: os.Getpid(), StartedAt: "now", Hostname: "host"}
	if err := UpdatePIDLock(home, owner, owner); !errors.Is(err, ErrPIDLockHeld) {
		t.Fatalf("update on missing lock = %v, want ErrPIDLockHeld", err)
	}
}
