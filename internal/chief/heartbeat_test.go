package chief

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestHeartbeatSkipsOverlapAndResumes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "HEARTBEAT.md"), []byte("## Active Tasks\n- Check deployment"), 0600); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var runs atomic.Int32
	scheduler := NewHeartbeatScheduler(dir, DefaultConfig().Heartbeat, func(string) error {
		if runs.Add(1) == 1 {
			close(started)
			<-release
		}
		return nil
	})
	done := make(chan error, 1)
	go func() { done <- scheduler.Trigger() }()
	<-started
	if err := scheduler.Trigger(); err != nil {
		t.Error(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := scheduler.Trigger(); err != nil {
		t.Fatal(err)
	}
	if runs.Load() != 2 || scheduler.Status().SkipCount != 1 {
		t.Fatalf("overlap was not skipped: %+v", scheduler.Status())
	}
}

func TestHeartbeatSkipsEmptyChecks(t *testing.T) {
	dir := t.TempDir()
	scheduler := NewHeartbeatScheduler(dir, DefaultConfig().Heartbeat, func(string) error {
		return errors.New("ran a check with no active tasks")
	})
	for _, content := range []string{"## Active Tasks\n<!-- Check deployment -->", "## Active Tasks\n### Deployments\n## Notes\n- Check deployment", "## Inactive Tasks\n- Check deployment"} {
		if err := os.WriteFile(filepath.Join(dir, "HEARTBEAT.md"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := scheduler.Trigger(); err != nil {
			t.Errorf("content=%q: %v", content, err)
		}
	}
}
