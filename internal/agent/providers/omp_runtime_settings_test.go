package providers

import "testing"

func TestOMPConfiguredExtraArgsAreAppendedAfterApprovalMode(t *testing.T) {
	args, err := ompApprovalArgs("write")
	if err != nil {
		t.Fatal(err)
	}
	args = append(args, ompConfiguredExtraArgs(map[string]any{"extraArgs": []any{"--profile", "work"}})...)
	if len(args) != 4 || args[2] != "--profile" || args[3] != "work" {
		t.Fatalf("args=%v", args)
	}
}
