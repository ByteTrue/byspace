package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// A session the daemon closed on purpose must not be recorded as a failed turn.
//
// The real provider process reports `process_exit` from cmd.Wait even when the daemon is the one
// that killed it, so every deliberate close (restart, unload, archive, harness switch) lands in the
// failure path today: the record turns red, an error attention badge goes out and a "[System Error]"
// row is appended to a conversation that never ran a turn. The user sees an empty chat with a red
// dot on it.
func TestDeliberateSessionCloseDoesNotFailTheAgent(t *testing.T) {
	// The mock provider exists only in a development build.
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())

	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{
		ID: "agt_close", Provider: "mock", Cwd: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}

	restarted, err := srv.restartAgentSession(context.Background(), mp)
	if err != nil {
		t.Fatalf("restart failed: %v", err)
	}

	// The old process dies after the relaunch, exactly as the jsonl process reports it.
	old, ok := mp.session.(*providers.MockSession)
	if !ok {
		t.Fatalf("session type = %T, want *providers.MockSession", mp.session)
	}
	old.SimulateProcessExit("process exited (exit status 0x40010004)")

	srv.mu.Lock()
	live := srv.agents[rec.ID]
	srv.mu.Unlock()
	if live != restarted {
		t.Errorf("the relaunched session was dropped from the runtime map by the old session's exit")
	}

	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus == "error" {
		t.Errorf("a deliberate close marked the agent failed: lastStatus=%q lastError=%v", stored.LastStatus, stored.LastError)
	}
	if stored.RequiresAttention {
		reason := ""
		if stored.AttentionReason != nil {
			reason = *stored.AttentionReason
		}
		t.Errorf("a deliberate close raised an attention badge: reason=%q", reason)
	}
	for _, entry := range restarted.session.Timeline() {
		if strings.HasPrefix(entry.Item.Text, systemErrorPrefix) {
			t.Errorf("a deliberate close appended a failure row to the timeline: %q", entry.Item.Text)
		}
	}
}
