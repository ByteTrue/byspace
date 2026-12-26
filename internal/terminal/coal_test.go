package terminal

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestOutputCoalescingHelperProcess is the controlled program the coalescing test runs inside
// its PTY. Go test binaries double as helper executables: when the marker is absent this is a
// no-op, and when it is present it behaves like a minimal line-oriented terminal program.
//
// The test used to launch the default shell and type into it. On Windows that shell is PowerShell,
// whose cold start (plus PSReadLine initialisation) can take longer than the test's wait budget on
// a loaded CI runner, leaving zero echoed bytes before the deadline. Starting this helper removes
// the shell, user profile, and startup timing from the thing under test.
func TestOutputCoalescingHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_TERMINAL_COALESCING_HELPER") != "1" {
		return
	}
	// Announce readiness so the test starts its byte deadline only once the child is running.
	fmt.Print("READY")
	// Wait for the test's trigger line. Input is queued by the PTY even if this helper is not
	// reading yet, so there is no startup race with the test's subscription.
	var b [1]byte
	for {
		n, err := os.Stdin.Read(b[:])
		if err != nil {
			os.Exit(2)
		}
		if n == 1 && (b[0] == '\r' || b[0] == '\n') {
			break
		}
	}
	// Emit in many small writes to provoke the coalescing path, same as the terminal echo the
	// test previously relied on.
	for i := 0; i < 200; i++ {
		if _, err := os.Stdout.Write([]byte("X")); err != nil {
			os.Exit(3)
		}
		if i%20 == 0 {
			time.Sleep(2 * time.Millisecond)
		}
	}
	_, _ = os.Stdout.Write([]byte("\r\nDONE\r\n"))
	os.Exit(0)
}

// Coalescing must not drop or reorder bytes: the client replays them into a terminal.
func TestOutputCoalescingPreservesAllBytes(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	sess, err := StartSession(StartOptions{
		Cwd:     t.TempDir(),
		Command: exe,
		Args:    []string{"-test.run=^TestOutputCoalescingHelperProcess$"},
		Env:     append(os.Environ(), "BYSPACE_TERMINAL_COALESCING_HELPER=1"),
		Rows:    24,
		Cols:    80,
	})
	if err != nil {
		t.Skip("pty unavailable:", err)
	}
	defer sess.Close()

	var mu sync.Mutex
	var frames int
	var got strings.Builder
	unsub, _ := sess.Subscribe(func(ev OutputEvent) {
		mu.Lock()
		frames++
		got.Write(ev.Data)
		mu.Unlock()
	})
	defer unsub()

	readOutput := func() string {
		mu.Lock()
		defer mu.Unlock()
		return got.String()
	}

	// READY may already be in the backlog when Subscribe returns. Use that history
	// only for readiness; count all 200 payload bytes through live callbacks.
	readyBy := time.Now().Add(30 * time.Second)
	for {
		if replay := sess.ResumeSince(0); replay != nil && strings.Contains(replay.Data, "READY") {
			break
		}
		if time.Now().After(readyBy) {
			t.Fatalf("helper did not start; got %q", readOutput())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Trigger the test-owned helper. The helper emits 200 X bytes in small writes to exercise the
	// coalescing path; driving it with a deterministic program rather than the user's default
	// shell keeps shell startup and profile state out of the result.
	if err := sess.WriteInput([]byte("\r")); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Count(readOutput(), "X") >= 200 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	mu.Lock()
	defer mu.Unlock()
	if strings.Count(got.String(), "X") < 200 {
		t.Fatalf("bytes lost: only %d X in output", strings.Count(got.String(), "X"))
	}
	if frames == 0 {
		t.Fatal("no frames delivered")
	}
	t.Logf("delivered %d bytes in %d frames", got.Len(), frames)
}
