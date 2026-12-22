package server

import (
	"errors"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/mode"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestCreateAgentRejectsCrossProviderModeInheritance(t *testing.T) {
	srv := newAgentCreateTestServer(t)
	mode := "acceptEdits"
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID: "agt_claude_parent", Provider: "claude", Cwd: t.TempDir(), LastStatus: "idle", Config: &store.AgentConfig{ModeID: &mode},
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
