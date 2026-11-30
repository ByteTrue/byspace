package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestSystemPromptForTrimsAndJoinsPromptSources(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	agentPrompt := "  agent prompt\n"
	srv.store.SaveDaemonConfig(map[string]any{
		"appendSystemPrompt": "\n daemon prompt\t",
	})

	got := srv.systemPromptFor(store.AgentRecord{
		Config: &store.AgentConfig{SystemPrompt: &agentPrompt},
	})
	if want := "agent prompt\n\ndaemon prompt"; got != want {
		t.Fatalf("system prompt = %q, want %q", got, want)
	}
}

func TestSystemPromptForIgnoresBlankSources(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	blank := "  \n"
	srv.store.SaveDaemonConfig(map[string]any{
		"appendSystemPrompt": "\t",
	})

	if got := srv.systemPromptFor(store.AgentRecord{
		Config: &store.AgentConfig{SystemPrompt: &blank},
	}); got != "" {
		t.Fatalf("system prompt = %q, want empty", got)
	}
}
