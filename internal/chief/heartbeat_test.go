package chief

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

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
