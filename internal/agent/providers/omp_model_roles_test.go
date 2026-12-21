package providers

import "testing"

func TestOMPModelRoleArgsPreserveConfiguredOrder(t *testing.T) {
	got := ompModelRoleArgs(map[string]any{"planModel": "plan", "smolModel": "small", "slowModel": "slow"})
	want := []string{"--smol", "small", "--slow", "slow", "--plan", "plan"}
	if len(got) != len(want) {
		t.Fatalf("got=%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got=%v want=%v", got, want)
		}
	}
}
