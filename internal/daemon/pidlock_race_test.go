package daemon

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	pidLockRaceHomeEnv    = "BYSPACE_PIDLOCK_RACE_HOME"
	pidLockRaceStartEnv   = "BYSPACE_PIDLOCK_RACE_START"
	pidLockRaceResultEnv  = "BYSPACE_PIDLOCK_RACE_RESULT"
	pidLockRaceReleaseEnv = "BYSPACE_PIDLOCK_RACE_RELEASE"
	pidLockRaceListenEnv  = "BYSPACE_PIDLOCK_RACE_LISTEN"
)

// TestPIDLockRaceStandIn is not a test: it races peers to acquire one home's pid lock, records
// whether it won or lost, and holds the lock until released.
func TestPIDLockRaceStandIn(t *testing.T) {
	home := os.Getenv(pidLockRaceHomeEnv)
	if home == "" {
		t.Skip("runs only as a pid lock race child")
	}
	start := os.Getenv(pidLockRaceStartEnv)
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(start); err == nil {
			break
		}
		if time.Now().After(deadline) {
			os.Exit(3)
		}
		time.Sleep(5 * time.Millisecond)
	}
	exe, err := os.Executable()
	if err != nil {
		os.Exit(4)
	}
	listen := os.Getenv(pidLockRaceListenEnv)
	err = WritePIDLock(home, PIDLockInfo{
		PID:     os.Getpid(),
		ExeName: filepath.Base(exe),
		Listen:  &listen,
	})
	result := os.Getenv(pidLockRaceResultEnv)
	if err != nil {
		if errors.Is(err, ErrPIDLockHeld) {
			_ = os.WriteFile(result, []byte("held\n"), 0o600)
			return
		}
		_ = os.WriteFile(result, []byte("error:"+err.Error()+"\n"), 0o600)
		os.Exit(5)
	}
	_ = os.WriteFile(result, []byte("acquired "+strconv.Itoa(os.Getpid())+"\n"), 0o600)
	release := os.Getenv(pidLockRaceReleaseEnv)
	deadline = time.Now().Add(15 * time.Second)
	for {
		if _, statErr := os.Stat(release); statErr == nil {
			return
		}
		if time.Now().After(deadline) {
			os.Exit(6)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPIDLockConcurrentProcessesElectOneOwner(t *testing.T) {
	home := t.TempDir()
	staleListen := "127.0.0.1:6788"
	if err := WritePIDLock(home, PIDLockInfo{PID: 999_999_999, Listen: &staleListen}); err != nil {
		t.Fatal(err)
	}
	startPath := filepath.Join(t.TempDir(), "start")
	releasePath := filepath.Join(t.TempDir(), "release")
	const racers = 4
	results := make([]string, racers)
	cmds := make([]*exec.Cmd, racers)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < racers; i++ {
		results[i] = filepath.Join(t.TempDir(), "result-"+strconv.Itoa(i))
		listen := "127.0.0.1:" + strconv.Itoa(6790+i)
		cmd := exec.Command(exe, "-test.run=^TestPIDLockRaceStandIn$")
		cmd.Env = append(os.Environ(),
			pidLockRaceHomeEnv+"="+home,
			pidLockRaceStartEnv+"="+startPath,
			pidLockRaceResultEnv+"="+results[i],
			pidLockRaceReleaseEnv+"="+releasePath,
			pidLockRaceListenEnv+"="+listen,
		)
		if err := cmd.Start(); err != nil {
			for _, started := range cmds[:i] {
				_ = started.Process.Kill()
				_ = started.Wait()
			}
			t.Fatal(err)
		}
		cmds[i] = cmd
	}
	t.Cleanup(func() {
		_ = os.WriteFile(releasePath, []byte("release"), 0o600)
		for _, cmd := range cmds {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	if err := os.WriteFile(startPath, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for {
		allReady := true
		for _, result := range results {
			if _, err := os.Stat(result); err != nil {
				allReady = false
				break
			}
		}
		if allReady {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pid lock racers did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
	winners := 0
	var winnerPID int
	held := 0
	for _, result := range results {
		body, err := os.ReadFile(result)
		if err != nil {
			t.Fatal(err)
		}
		line := strings.TrimSpace(string(body))
		switch {
		case strings.HasPrefix(line, "acquired "):
			winners++
			winnerPID, err = strconv.Atoi(strings.TrimPrefix(line, "acquired "))
			if err != nil {
				t.Fatal(err)
			}
		case line == "held":
			held++
		default:
			t.Fatalf("unexpected racer result %q", line)
		}
	}
	if winners != 1 || held != racers-1 {
		t.Fatalf("winners=%d held=%d, want exactly one winner", winners, held)
	}
	info, ok := ReadPIDLock(home)
	if !ok {
		t.Fatal("winning lock missing")
	}
	if info.PID != winnerPID {
		t.Fatalf("lock pid=%d, want winner %d", info.PID, winnerPID)
	}
	if IsStale(home, info) {
		t.Fatal("the live winner's lock was considered stale")
	}
	if err := os.WriteFile(releasePath, []byte("release"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range cmds {
		if err := cmd.Wait(); err != nil {
			t.Fatalf("racer exit: %v", err)
		}
	}
}
