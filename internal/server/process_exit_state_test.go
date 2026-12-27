package server

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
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
	mp, err := srv.startOrGetAgent(rec)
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
	replacementToken, err := srv.issueAgentMCPToken(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	old.SimulateProcessExit("process exited (exit status 0x40010004)")

	if id, ok := srv.resolveAgentMCPToken(replacementToken); !ok || id != rec.ID {
		t.Error("the old session's exit revoked the replacement's capability")
	}
	live, err := srv.ensureAgentLoaded(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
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

// A deliberate close must hold on its own, while the session is still registered.
//
// Unregistering first is the usual shape but not the only one: an agent discarded after a refused
// create and the daemon's own shutdown both close a session that is still in the runtime map, and
// the provider reports the exit before the record leaves it. If the deliberate-close flag only
// worked on an unregistered session, those exits would still fail the agent.
func TestDeliberateCloseOfARegisteredSessionDoesNotFailTheAgent(t *testing.T) {
	// The mock provider exists only in a development build.
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())

	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{
		ID: "agt_registered_close", Provider: "mock", Cwd: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	session, ok := mp.session.(*providers.MockSession)
	if !ok {
		t.Fatalf("session type = %T, want *providers.MockSession", mp.session)
	}

	if err := mp.closeSession(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
	// The close is deliberate, but the session is still the registered runtime for this agent.
	srv.mu.Lock()
	registered := srv.agents[rec.ID] == mp
	srv.mu.Unlock()
	if !registered {
		t.Fatal("the session left the runtime map before its exit was reported; this test no longer covers a registered deliberate close")
	}
	session.SimulateProcessExit("process exited (exit status 0x40010004)")

	srv.mu.Lock()
	live := srv.agents[rec.ID]
	srv.mu.Unlock()
	if live != nil {
		t.Errorf("a dead runtime stayed registered after its deliberate close")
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
	for _, entry := range session.Timeline() {
		if strings.HasPrefix(entry.Item.Text, systemErrorPrefix) {
			t.Errorf("a deliberate close appended a failure row to the timeline: %q", entry.Item.Text)
		}
	}
}

func TestScopedWaitEndsWhenProviderExits(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())
	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{ID: "waiting", Provider: "mock", Cwd: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastStatus: "idle"}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	session := mp.session.(*providers.MockSession)
	if err := session.Prompt(t.Context(), "withhold synthetic user message until interrupted", nil); err != nil {
		t.Fatal(err)
	}
	var turnID string
	const request = `{"type":"agent.wait_for_finish.request","requestId":"wait","agentId":"waiting","turn":{},"timeoutMs":1500}`
	const reason = "unexpected process exit"
	sink := &recordingSink{}
	synctest.Test(t, func(t *testing.T) {
		inspect := &recordingSink{}
		srv.handleSessionMessage(t.Context(), inspect, []byte(`{"type":"agent.get.request","requestId":"inspect","agentId":"waiting"}`))
		turnID, _ = decodeLastSessionPayload(t, inspect, "agent.get.response")["turnId"].(string)
		done := make(chan struct{})
		go func() {
			defer close(done)
			srv.handleSessionMessage(t.Context(), sink, []byte(request))
		}()
		synctest.Wait()
		if turnID == "" || sink.count() != 0 {
			t.Fatal("wait did not bind to a running turn")
		}
		session.SimulateProcessExit(reason)
		// Keep the test context alive until the response has reached the sink.
		<-done
	})
	got := decodeLastSessionPayload(t, sink, "agent.wait_for_finish.response")
	if got["state"] != "failed" || got["turnId"] != turnID || got["error"] != reason || got["lastMessage"] != nil {
		t.Fatalf("wait on provider exit: %v", got)
	}
	later := &recordingSink{}
	srv.handleSessionMessage(t.Context(), later, []byte(request))
	if result := decodeLastSessionPayload(t, later, "agent.wait_for_finish.response"); result["state"] != "unknown" || result["lastMessage"] != nil {
		t.Fatalf("wait after the runtime was released: %v", result)
	}
}

// An existing waiter owns a turn of the exiting runtime. If the status
// cannot commit, it must learn that the outcome is unknown rather than
// waiting for a timeout or seeing a failure that never reached the record.
func TestScopedWaitReleasesUncommittedProviderExit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		interrupt func(*testing.T, *Server, store.AgentRecord) func()
	}{
		{"replaced handoff", func(t *testing.T, srv *Server, rec store.AgentRecord) func() {
			replaceHandoffAttempt(t, srv, rec.ID)
			return func() {}
		}},
		{"write failure", func(t *testing.T, srv *Server, rec store.AgentRecord) func() {
			return relocateAgentRecordForFailedWrite(t, srv.homeDir, rec.ID, rec.Cwd)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				srv := newIsolatedTestServer(t, t.TempDir())
				rec := seedArchiveAgent(t, srv, store.AgentRecord{
					ID: "waiting", Cwd: t.TempDir(),
					ProviderHistory: &store.ProviderHistory{Context: "source", ContextPending: true, ContextAttemptID: "first"},
				})
				session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd, SessionID: rec.Persistence.SessionID})
				if _, err := srv.registerAgentSession(rec, session); err != nil {
					t.Fatal(err)
				}
				token, err := srv.issueAgentMCPToken(rec.ID)
				if err != nil {
					t.Fatal(err)
				}
				if err := session.Prompt(t.Context(), "withhold synthetic user message until interrupted", nil); err != nil {
					t.Fatal(err)
				}
				inspect := &recordingSink{}
				srv.handleSessionMessage(t.Context(), inspect, []byte(`{"type":"agent.get.request","requestId":"inspect","agentId":"waiting"}`))
				turnID, _ := decodeLastSessionPayload(t, inspect, "agent.get.response")["turnId"].(string)
				const request = `{"type":"agent.wait_for_finish.request","requestId":"wait","agentId":"waiting","turn":{},"timeoutMs":1500}`
				waiting := &recordingSink{}
				done := make(chan struct{})
				go func() {
					defer close(done)
					srv.handleSessionMessage(t.Context(), waiting, []byte(request))
				}()
				synctest.Wait()
				if turnID == "" || waiting.count() != 0 {
					t.Fatal("wait did not bind to a running turn")
				}
				restore := tc.interrupt(t, srv, rec)
				before, err := srv.store.GetAgent(rec.ID)
				if err != nil || before == nil || before.LastStatus != "running" {
					t.Fatalf("read running agent: %+v, %v", before, err)
				}
				observer := attachRecordingSink(srv)
				session.SimulateProcessExit("unexpected process exit")
				<-done
				restore()
				got := decodeLastSessionPayload(t, waiting, "agent.wait_for_finish.response")
				if got["state"] != "unknown" || got["turnId"] != turnID || got["lastMessage"] != nil || got["error"] != nil {
					t.Errorf("uncommitted exit left a waiter with state=%v turn=%v error=%v", got["state"], got["turnId"], got["error"])
				}
				if _, ok := srv.resolveAgentMCPToken(token); ok {
					t.Error("exited provider retained its capability")
				}
				after, err := srv.store.GetAgent(rec.ID)
				if err != nil || !reflect.DeepEqual(before, after) || observer.count() != 0 {
					t.Errorf("published uncommitted exit: %+v err=%v frames=%v", after, err, sessionTypes(observer))
				}
				later := &recordingSink{}
				srv.handleSessionMessage(t.Context(), later, []byte(request))
				if result := decodeLastSessionPayload(t, later, "agent.wait_for_finish.response"); result["state"] != "unknown" || result["turnId"] != "" {
					t.Errorf("later wait reused the dead runtime: %v", result)
				}
			})
		})
	}
}

// An exit the daemon did not ask for is still a failed turn.
//
// The deliberate-close guard sits in front of the failure path, so the guard is only correct if the
// path behind it still reports what it always did: an error status, an attention badge and a row the
// reader can see in the transcript. Without this the guard could swallow every exit and an agent
// whose provider crashed would look like one that was closed on purpose.
func TestUnexpectedSessionExitFailsTheAgent(t *testing.T) {
	// The mock provider exists only in a development build.
	t.Setenv("BYSPACE_NODE_ENV", "development")
	srv := newIsolatedTestServer(t, t.TempDir())

	now := time.Now().UTC().Format(time.RFC3339Nano)
	rec := store.AgentRecord{
		ID: "agt_crash", Provider: "mock", Cwd: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	session, ok := mp.session.(*providers.MockSession)
	if !ok {
		t.Fatalf("session type = %T, want *providers.MockSession", mp.session)
	}

	reason := "process exited (exit status 1)"
	session.SimulateProcessExit(reason)

	srv.mu.Lock()
	live := srv.agents[rec.ID]
	srv.mu.Unlock()
	if live != nil {
		t.Errorf("a crashed runtime stayed registered")
	}

	stored, err := srv.store.GetAgent(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LastStatus != "error" {
		t.Errorf("an unexpected exit left the agent at lastStatus=%q, want error", stored.LastStatus)
	}
	if stored.LastError == nil || *stored.LastError != reason {
		t.Errorf("an unexpected exit recorded lastError=%v, want %q", stored.LastError, reason)
	}
	if !stored.RequiresAttention {
		t.Errorf("an unexpected exit raised no attention badge")
	} else if stored.AttentionReason == nil || *stored.AttentionReason != AttentionReasonError {
		t.Errorf("an unexpected exit raised attention reason %v, want %q", stored.AttentionReason, AttentionReasonError)
	}
	found := false
	for _, entry := range session.Timeline() {
		if strings.HasPrefix(entry.Item.Text, systemErrorPrefix) {
			found = true
		}
	}
	if !found {
		t.Errorf("an unexpected exit left no %s row in the timeline", systemErrorPrefix)
	}
}
