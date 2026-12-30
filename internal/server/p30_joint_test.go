package server

import (
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestP30JointStartup(t *testing.T) {
	home := t.TempDir()
	first := newAgentCreateTestServerAt(t, home)
	seedInterrupted(t, first, 1)
	_, changed, err := first.Store().UpdateAgent("agent0", func(r *store.AgentRecord) bool {
		r.Rewind = &store.RewindAttempt{ID: "old", Owner: rewindOwner(*r), Host: first.serverID, Files: "unchanged", Conversation: "unknown"}
		return true
	})
	if err != nil || !changed {
		t.Fatal("could not stage rewind", err)
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	s := newAgentCreateTestServerAt(t, home)
	s.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		t.Error("guarded startup launched a provider")
		return &idleStubSession{}, nil
	}
	startRecoveryHost(t, s, true)
	rec, err := s.Store().GetAgent("agent0")
	if err != nil || rec == nil || rec.Rewind == nil || rec.RestartAttempt != "" || rec.LastStatus != "closed" {
		t.Fatal(rec, err)
	}
	rows, err := s.Store().RecentAgentInputs("agent0")
	if err != nil || len(rows) != 0 {
		t.Fatal(err, rows)
	}
	t.Log("startup left recovery fenced with no provider launch and no input")
}

// A temporary rewind fence on a recipient must not revoke its subscription
// or lose a completion. Only the provider dispatch is blocked.
func TestP30JointSubscription(t *testing.T) {
	s := newAgentCreateTestServer(t)
	ws := idleTestWorkspace(t, s, t.TempDir())
	caller := idleTestAgentRecord(ws, "reader", "mock", time.Now())
	peer := idleTestAgentRecord(ws, "writer", "mock", time.Now())
	recipient := &idleStubSession{}
	mp := idleTestRegister(t, s, caller, recipient)
	idleTestRegister(t, s, peer, &idleStubSession{})
	ctx, client, _ := queueClients(t, s)
	check := func(action string, want bool) {
		t.Helper()
		out := localRequest(t, ctx, client, "agent.subscription.update.request", map[string]any{"requestId": "edge", "agentId": caller.ID, "targetAgentId": peer.ID, "action": action})
		if out["error"] != nil || out["subscribed"] != want {
			t.Fatal(action, out)
		}
	}
	check("add", true)
	_, err := s.projectSessionUpdate(mp, caller, func(r *store.AgentRecord) {
		r.Rewind = &store.RewindAttempt{ID: "pending", Owner: rewindOwner(*r), Host: s.serverID, Conversation: "unknown", Files: "unchanged"}
	})
	if err != nil {
		t.Fatal(err)
	}
	check("get", true)
	if _, err := s.recordAgentReports(peer, "turn", finishReasonFinished); err != nil {
		t.Fatal(err)
	}
	if s.deliverAgentReports(ctx, caller.ID) {
		t.Fatal("attempted retry during rewind")
	}
	rows, err := s.Store().AgentSubscriptions()
	if err != nil || len(rows) != 1 || len(rows[0].Pending) != 1 || rows[0].Pending[0].Attempt != "" || len(recipient.promptedTexts()) != 0 {
		t.Fatal("report lost or claimed", rows, err, recipient.promptedTexts())
	}
	check("remove", false)
	t.Log("subscription remained visible and removable; one unclaimed report, zero prompts")
}

// A startup worker can be queued behind the bounded worker pool while a
// user rewinds and confirms a replacement with the same native session ID.
func TestP30JointStaleStartupClaim(t *testing.T) {
	s := newAgentCreateTestServer(t)
	ws := idleTestWorkspace(t, s, t.TempDir())
	rec := idleTestAgentRecord(ws, "target", "mock", time.Now())
	rec.ManualTitleSet = true
	rec.Persistence = &store.AgentPersistenceHandle{Provider: "mock", SessionID: "native", NativeHandle: "native"}
	rec.RestartAttempt = "previous-start"
	if err := s.Store().SaveDaemonConfig(map[string]any{"resumeOnStartup": true, "resumePrompt": "obsolete continuation"}); err != nil {
		t.Fatal(err)
	}
	p := &p30Session{}
	p.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "m1", Text: "prior"}}})
	idleTestRegister(t, s, rec, p)
	ctx, a, b := queueClients(t, s)
	out := localRequest(t, ctx, a, "agent.rewind.request", map[string]any{"agentId": "target", "requestId": "rewind-first", "mode": "conversation", "messageId": "m1"})
	if out["ok"] != true {
		t.Fatal(out)
	}
	if got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolution(p30Review(t, ctx, b))); got["accepted"] != true {
		t.Fatal(got)
	}
	s.resumeInterrupted(rec)
	if got := p.promptedTexts(); len(got) != 0 {
		t.Fatal("stale startup claim replayed", got)
	}
	if delivery, err := s.Store().MessageDelivery(rec.ID, rec.RestartAttempt); err != nil || delivery != "unknown" {
		t.Fatal(delivery, err)
	}
}
