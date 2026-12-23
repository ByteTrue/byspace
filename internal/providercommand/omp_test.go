package providercommand

import (
	"slices"
	"testing"
)

func TestOMPCLIArgsPreserveWrapperArgumentsAndInput(t *testing.T) {
	input := []string{"--mode", "rpc-ui", "wrapper.mjs", "--profile", " work ", "--mode", "rpc-ui"}
	before := slices.Clone(input)
	prefix := OMPCLIArgs(input)
	want := []string{"--mode", "rpc-ui", "wrapper.mjs", "--profile", " work "}
	if !slices.Equal(prefix, want) {
		t.Fatalf("CLI prefix = %q, want %q", prefix, want)
	}
	prefix[0] = "changed"
	prefix = append(prefix, "usage", "--json")
	if !slices.Equal(input, before) {
		t.Fatalf("extending the CLI prefix mutated configured arguments: %q", input)
	}
}
