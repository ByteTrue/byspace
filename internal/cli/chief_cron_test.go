package cli

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefCronAddReadsOneShotTimeInTheChiefTimezone(t *testing.T) {
	homeDir := t.TempDir()
	store.New(homeDir).SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"timezone": "America/New_York", "timezoneMode": "manual"},
	})

	var stdout bytes.Buffer
	if err := runChiefCronCmd([]string{"add", "--home", homeDir, "--at", "2026-05-01 15:00", "--prompt", "stand up"}, &stdout); err != nil {
		t.Fatal(err)
	}

	cronStore, err := chief.NewCronStore(filepath.Join(homeDir, store.HomeWorkspaceDirName))
	if err != nil {
		t.Fatal(err)
	}
	jobs := cronStore.List()
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}
	// 15:00 in America/New_York on May 1 is EDT.
	if jobs[0].RunAt != "2026-05-01T15:00:00-04:00" {
		t.Fatalf("runAt = %q, want 2026-05-01T15:00:00-04:00", jobs[0].RunAt)
	}
}
