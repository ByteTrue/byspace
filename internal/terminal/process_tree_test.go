//go:build !windows

package terminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCloseKillsTerminalDescendants(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	sess, err := StartSession(StartOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "trap '' TERM; sleep 300 & echo $! > \"" + pidFile + "\"; wait"},
	})
	if err != nil {
		t.Skip("cannot spawn /bin/sh:", err)
	}
	pid := waitForPIDFile(t, pidFile)
	closed := make(chan struct{})
	go func() {
		_ = sess.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(8 * time.Second):
		t.Fatal("Close did not return after terminating the terminal tree")
	}
	if err := exec.Command("kill", "-0", pid).Run(); err == nil {
		t.Fatalf("terminal descendant %s survived Close", pid)
	}
}

func TestCloseAllowsTerminalGracefulExit(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "flushed")
	sess, err := StartSession(StartOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "trap 'echo flushed > \"" + marker + "\"; exit 0' TERM; while true; do sleep 0.05; done"},
	})
	if err != nil {
		t.Skip("cannot spawn /bin/sh:", err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("terminal did not run its SIGTERM handler: %v", err)
	}
}

func TestCloseEscalatesTerminalThatIgnoresTerminate(t *testing.T) {
	sess, err := StartSession(StartOptions{
		Command: "/bin/sh",
		Args:    []string{"-c", "trap '' TERM; while true; do sleep 0.05; done"},
	})
	if err != nil {
		t.Skip("cannot spawn /bin/sh:", err)
	}
	time.Sleep(200 * time.Millisecond)
	closed := make(chan struct{})
	go func() {
		_ = sess.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(8 * time.Second):
		t.Fatal("Close did not escalate a terminal that ignored SIGTERM")
	}
}

func waitForPIDFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(path); err == nil {
			if pid := strings.TrimSpace(string(raw)); pid != "" {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("terminal child PID was not written")
	return ""
}

func TestCloseDrainsOutputBehindBusySubscriber(t *testing.T) {
	sess, err := StartSession(StartOptions{Command: "/bin/sh", Args: []string{"-c", `read start; echo started; read finish; echo final-output`}})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	started := make(chan struct{})
	resume := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(resume) })
	unsubscribe, _ := sess.Subscribe(func(ev OutputEvent) {
		if strings.Contains(string(ev.Data), "started") {
			close(started)
			<-resume
		}
	})
	defer unsubscribe()
	if err := sess.WriteInput([]byte("go\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no first output")
	}
	if err := sess.WriteInput([]byte("end\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sess.Exited():
	case <-time.After(5 * time.Second):
		t.Fatal("child did not exit")
	}
	done := make(chan error, 1)
	go func() { done <- sess.Close() }()
	deadline := time.Now().Add(5 * time.Second)
	for sess.WriteInput(nil) == nil {
		if time.Now().After(deadline) {
			t.Fatal("close did not stop input")
		}
		runtime.Gosched()
	}
	once.Do(func() { close(resume) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if output := sess.ResumeSince(0); output == nil || !strings.Contains(output.Data, "final-output") {
		t.Fatalf("lost tail: %+v", output)
	}
}
