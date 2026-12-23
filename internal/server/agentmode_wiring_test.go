package server

import (
	"errors"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/mode"
	"github.com/ByteTrue/byspace/internal/store"
)

// A mode id is provider-specific. A child created from a parent in another provider must not inherit
// it: the child would run with a mode its provider does not recognise.
func TestCreateAgentRejectsCrossProviderModeInheritance(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	mode := "acceptEdits"
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_claude_parent", Provider: "claude", Cwd: t.TempDir(), LastStatus: "idle",
		Config: &store.AgentConfig{ModeID: &mode},
	}); err != nil {
		t.Fatal(err)
	}
	parent := "agt_claude_parent"
	_, err := srv.resolveAgentMode(t.Context(), "codex", "", nil, &parent, false)
	if !errors.Is(err, agentmode.ErrModeNotInheritable) {
		t.Fatalf("err = %v", err)
	}

	got, err := srv.resolveAgentMode(t.Context(), "claude", "", nil, &parent, false)
	if err != nil || got == nil || *got != "acceptEdits" {
		t.Fatalf("same-provider inherit: %v %v", got, err)
	}
}

// The target provider's modes come from the same snapshot the UI uses, so a mode the picker offered
// is a mode this accepts.
func TestProviderModeIDsMatchTheSnapshot(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	modes, err := srv.providerModes("claude", "", nil)
	if err != nil {
		t.Fatalf("claude modes: %v", err)
	}
	ids := make([]string, 0, len(modes))
	for _, mode := range modes {
		ids = append(ids, mode.ID)
	}
	if len(ids) == 0 {
		t.Fatalf("claude declares modes: %v", ids)
	}
	bypass := "bypassPermissions"
	if !modeIsUnattended(modes, &bypass) {
		t.Fatal("bypassPermissions runs without asking")
	}
	plan := "plan"
	if modeIsUnattended(modes, &plan) {
		t.Fatal("plan asks")
	}
	// An unconfigured unknown provider is rejected rather than inheriting a generic fallback mode set.
	if _, err := srv.providerModes("no-such-provider-with-no-modes", "", nil); err == nil {
		t.Fatal("unknown provider should have no inferred modes")
	}
}
