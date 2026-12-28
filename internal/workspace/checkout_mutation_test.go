package workspace

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// A checkout writer switches the target before yielding to a queued landing.
// Cancellation of the writer must release the gate without replaying stale work.
func TestMutationLandingAfterCanceledWriter(t *testing.T) {
	// Never let inherited Git paths or configuration redirect a fixture command.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(key), "GIT_") {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("GIT_TEMPLATE_DIR", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	f := newMergeGateFixture(t)
	f.commit(t, f.source, "topic.txt", "topic", "topic")
	mergeGateGit(t, f.target, "branch", "replacement")
	refs := mergeGateGit(t, f.target, "show-ref")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	writer, stop := context.WithCancel(ctx)
	defer stop()
	landed := make(chan error, 1)

	err := WithCheckoutMutation(writer, f.source, func() error {
		workers.Go(func() {
			_, err := LandBranch(ctx, f.landOptions("merge"))
			landed <- err
		})
		deadline := time.After(12 * time.Second)
		for !landingWaitingAtGate() {
			select {
			case err := <-landed:
				t.Fatalf("landing returned while busy: %v", err)
			case <-deadline:
				t.Fatal("landing did not wait at the repository gate")
			case <-time.After(20 * time.Millisecond):
			}
		}
		mergeGateGit(t, f.target, "switch", "replacement")
		stop()
		return writer.Err()
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("writer: %v", err)
	}
	select {
	case err := <-landed:
		if err == nil || !strings.Contains(err.Error(), `target checkout is on "replacement", expected "main"`) {
			t.Fatalf("stale landing: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("landing still blocked after writer canceled")
	}
	if mergeGateGit(t, f.target, "show-ref") != refs || mergeGateGit(t, f.target, "symbolic-ref", "HEAD") != "refs/heads/replacement" {
		t.Fatal("stale landing changed refs or target branch")
	}
	mergeGateAssertClean(t, f)
}

// Like the archive concurrency fixture, observe the blocked operation before
// changing its input. A Git command finishing doesn't prove the waiter arrived.
func landingWaitingAtGate() bool {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, stack := range strings.Split(string(buf), "\n\n") {
		if strings.Contains(stack, "[select") && strings.Contains(stack, "workspace.lockMergeGateRepository(") && strings.Contains(stack, "workspace.LandBranch(") {
			return true
		}
	}
	return false
}
