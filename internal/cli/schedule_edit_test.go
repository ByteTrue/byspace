package cli

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestScheduleCLIUpdateAppliesOnlyExplicitFields(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	id := placementCLI(t, "schedule", "create", "--addr", c.addr, "--name", "before",
		"--cwd", t.TempDir(), "--provider", "mock", "--cron", "0 9 1 1 *", "--timezone", "Asia/Shanghai",
		"--max-runs", "3", "--expires-in", "7d", "original prompt")
	inspect := func() map[string]any {
		t.Helper()
		raw := placementCLI(t, "schedule", "inspect", "--addr", c.addr, id)
		var result struct{ Schedule map[string]any }
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		return result.Schedule
	}
	before := inspect()
	placementCLI(t, "schedule", "update", "--addr", c.addr, "--name", "after", "--no-max-runs", id)
	after := inspect()
	if after["name"] != "after" || after["maxRuns"] != nil || after["revision"] == before["revision"] {
		t.Fatalf("updated: %v", after)
	}
	for _, key := range []string{"id", "prompt", "target", "expiresAt", "cadence", "nextRunAt", "runs"} {
		if !reflect.DeepEqual(before[key], after[key]) {
			t.Fatalf("%s changed: %v to %v", key, before[key], after[key])
		}
	}
}
