package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A checkout writer switches the target before yielding to a queued landing.
// Cancellation of the writer must release the gate without replaying stale work.
func TestMutationLandingAfterCanceledWriter(t *testing.T) {
	f := newMergeGateFixture(t)
	f.commit(t, f.source, "topic.txt", "topic", "topic")
	mergeGateGit(t, f.target, "branch", "replacement")
	refs := mergeGateGit(t, f.target, "show-ref")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	writer, stop := context.WithCancel(ctx)
	defer stop()
	landed := make(chan error, 1)
	trace := filepath.Join(f.root, "git-events")

	err := WithCheckoutMutation(writer, f.source, func() error {
		t.Setenv("GIT_TRACE2_EVENT", filepath.ToSlash(trace))
		// Wait for both directory lookups from LandBranch before switching.
		go func() {
			_, err := LandBranch(ctx, f.landOptions("merge"))
			landed <- err
		}()
		deadline := time.Now().Add(12 * time.Second)
		for {
			data, _ := os.ReadFile(trace)
			if strings.Count(string(data), `"event":"exit"`) >= 2 {
				break
			}
			select {
			case err := <-landed:
				t.Fatalf("landing returned while busy: %v", err)
			case <-time.After(20 * time.Millisecond):
				if time.Now().After(deadline) {
					t.Fatal("landing did not resolve both worktrees")
				}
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
