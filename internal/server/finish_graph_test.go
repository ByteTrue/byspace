package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestFinishGraphCycle(t *testing.T) {
	f, _ := watchFixture(t)
	s := f.srv
	ctx, desk, phone := queueClients(t, s)
	for _, id := range []string{"target", "peer"} {
		snap, _ := s.snapshotAgentRuntime(id)
		sess := snap.runtime.session.(*idleStubSession)
		sess.mu.Lock()
		sess.status, sess.turnID = "idle", ""
		sess.mu.Unlock()
	}
	for _, edge := range [][2]string{{"target", "peer"}, {"peer", "target"}} {
		out := localRequest(t, ctx, desk, "agent.subscription.update.request", map[string]any{"requestId": "edge", "agentId": edge[0], "targetAgentId": edge[1], "action": "add"})
		if out["subscribed"] != true {
			t.Fatal(out)
		}
	}
	parent := "peer"
	leaf := idleTestAgentRecord(f.ws, "leaf", "mock", f.clock.Now())
	leaf.ParentAgentID = &parent
	child := &idleStubSession{turnID: "busy"}
	idleTestRegister(t, s, leaf, child)
	createTestHeartbeat(t, s.schedules, "peer")
	wait := func(status, reason string) {
		t.Helper()
		out := localRequest(t, ctx, phone, "agent.wait_for_finish.request", map[string]any{"requestId": "wait", "agentId": "target", "timeoutMs": 120})
		text, _ := out["error"].(string)
		if out["status"] != status || !strings.Contains(text, reason) {
			t.Fatalf("want %s %q, got %v %v", status, reason, out["status"], text)
		}
	}
	watch := func(enabled bool) {
		t.Helper()
		out := localRequest(t, ctx, desk, "agent.change_watch.set.request", map[string]any{"requestId": "watch", "agentId": "peer", "number": 7, "enabled": enabled})
		if out["error"] != nil {
			t.Fatal(out)
		}
	}
	wait("timeout", "child")
	watch(true)
	child.setTurn("")
	wait("timeout", "watch")
	watch(false)
	wait("idle", "")
}

func TestFinishGraphHandoff(t *testing.T) {
	s := newFactoryTestServer(t, t.TempDir())
	cwd := t.TempDir()
	add := func(name, parent string, session *idleStubSession) store.AgentRecord {
		rec := store.AgentRecord{ID: name, Cwd: cwd, Provider: "mock", LastStatus: "idle"}
		if parent != "" {
			rec.ParentAgentID = &parent
		}
		idleTestRegister(t, s, rec, session)
		return rec
	}
	recipient := &idleStubSession{}
	add("recipient", "", recipient)
	first := add("first", "recipient", &idleStubSession{})
	leaf := &idleStubSession{turnID: "open"}
	add("leaf", "first", leaf)
	second := add("second", "recipient", &idleStubSession{})
	for _, rec := range []store.AgentRecord{first, second} {
		if _, err := s.recordAgentReports(rec, "one", finishReasonFinished); err != nil {
			t.Fatal(err)
		}
	}
	s.deliverAgentReports(t.Context(), "recipient")
	got := recipient.promptedTexts()
	if len(got) != 1 || !strings.Contains(got[0], "second") || strings.Contains(got[0], "first") {
		t.Fatalf("independent delivery %q", got)
	}
	leaf.setTurn("")
	deadline := time.Now().Add(5 * time.Second)
	for len(recipient.promptedTexts()) < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	s.deliverAgentReports(t.Context(), "recipient")
	if got := recipient.promptedTexts(); len(got) != 2 || !strings.Contains(got[1], "first") {
		t.Fatal(got)
	}
}

func TestFinishGraphLateChild(t *testing.T) {
	s := newFactoryTestServer(t, t.TempDir())
	parent := store.AgentRecord{ID: "parent", Cwd: t.TempDir(), Provider: "mock", LastStatus: "idle"}
	sess := &interruptSession{}
	idleTestRegister(t, s, parent, sess)
	child := store.AgentRecord{ID: "worker", Cwd: parent.Cwd, ParentAgentID: &parent.ID, Provider: "mock", LastStatus: "idle"}
	idleTestRegister(t, s, child, &idleStubSession{})
	leaf := &idleStubSession{turnID: "another"}
	sess.beforePrompt = func() {
		sess.beforePrompt = nil
		idleTestRegister(t, s, store.AgentRecord{ID: "leaf", Cwd: parent.Cwd, ParentAgentID: &child.ID, Provider: "mock", LastStatus: "running"}, leaf)
	}
	s.notifyParentChildFinished(t.Context(), child.ID, "one", finishReasonFinished)
	if got := sess.promptedTexts(); len(got) > 0 {
		t.Fatalf("premature handoff %v", got)
	}
	leaf.setTurn("")
	s.deliverAgentReports(t.Context(), parent.ID)
	if got := sess.promptedTexts(); len(got) != 1 {
		t.Fatalf("lost handoff %v", got)
	}
}

func TestFinishGraphQueueAndInterrupt(t *testing.T) {
	s, session := newInterruptSession(t)
	owner := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "owner", "mock", time.Now())
	parent := &idleStubSession{}
	idleTestRegister(t, s, owner, parent)
	ctx, desk, phone := queueClients(t, s)
	if out := localRequest(t, ctx, desk, "agent.subscription.update.request", map[string]any{"requestId": "edge", "agentId": "owner", "targetAgentId": "target", "action": "add"}); out["subscribed"] != true {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, desk, "agent.queue.admit.request", queueRequest("queued", "next")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	session.abort = func(context.Context) error { session.end(); return nil }
	if out := localRequest(t, ctx, desk, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] != nil {
		t.Fatal(out)
	}
	wait := func() map[string]any {
		return localRequest(t, ctx, phone, "agent.wait_for_finish.request", map[string]any{"requestId": "wait", "agentId": "owner", "timeoutMs": 150})
	}
	if out := wait(); out["status"] != "timeout" || !strings.Contains(out["error"].(string), "queue") {
		t.Fatal(out)
	}
	q := localRequest(t, ctx, desk, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
	if out := localRequest(t, ctx, desk, "agent.queue.reopen.request", map[string]any{"agentId": "target", "requestId": "resume", "revision": q["revision"]}); out["error"] != nil {
		t.Fatal(out)
	}
	waitForEmptyQueue(t, ctx, desk)
	if out := localRequest(t, ctx, phone, "agent.wait_for_finish.request", map[string]any{"agentId": "owner", "requestId": "released", "timeoutMs": 2600}); out["status"] != "idle" {
		snap, _ := s.snapshotAgentRuntime("target")
		turn, _ := snap.runtime.turns.lookup("")
		t.Fatal(out, snap.admittedPrompts, snap.status(), turn.state)
	}
	snap, _ := s.snapshotAgentRuntime("target")
	mp := snap.runtime
	if _, ok := s.commitTurnStart(mp, "target", 0, "interrupted", owner.UpdatedAt, false); !ok {
		t.Fatal("start")
	}
	if _, ok, err := s.settleTurn(mp, "target", turnEnd{seq: 1, id: "interrupted", outcome: turnCanceled, at: owner.UpdatedAt}); err != nil || !ok {
		t.Fatal(err)
	}
	s.deliverAgentReports(ctx, owner.ID)
	if got := parent.promptedTexts(); len(got) != 1 || !strings.Contains(got[0], "interrupted") {
		t.Fatal(got)
	}
	if out := wait(); out["status"] != "error" || !strings.Contains(out["error"].(string), "incomplete") {
		t.Fatal(out)
	}
}

func TestFinishGraphDeadPeer(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	s := newFactoryTestServer(t, t.TempDir())
	cwd := t.TempDir()
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, cwd), "worker", "mock", time.Now())
	rec.ManualTitleSet = true
	runtime := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd, Model: "e2e-fast-stream"})
	if _, err := s.commitNewAgent(rec, runtime); err != nil {
		t.Fatal(err)
	}
	observer := &idleStubSession{}
	idleTestRegister(t, s, store.AgentRecord{ID: "reader", Cwd: cwd, Provider: "mock", LastStatus: "idle"}, observer)
	ctx, desk, phone := queueClients(t, s)
	if out := localRequest(t, ctx, desk, "agent.subscription.update.request", map[string]any{"requestId": "edge", "agentId": "reader", "targetAgentId": "worker", "action": "add"}); out["subscribed"] != true {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, desk, "agent.message.send.request", map[string]any{"agentId": "worker", "requestId": "start", "text": "start work"}); out["accepted"] != true {
		t.Fatal(out)
	}
	runtime.SimulateProcessExit("peer disconnected")
	s.deliverAgentReports(ctx, "reader")
	if got := observer.promptedTexts(); len(got) != 1 || !strings.Contains(got[0], "peer disconnected") {
		t.Fatal(got)
	}
	if out := localRequest(t, ctx, phone, "agent.wait_for_finish.request", map[string]any{"agentId": "reader", "requestId": "result", "timeoutMs": 300}); out["status"] != "error" || !strings.Contains(out["error"].(string), "incomplete") {
		t.Fatal(out)
	}
}

func TestFinishGraphProviders(t *testing.T) {
	t.Setenv("BYSPACE_NODE_ENV", "development")
	s := newFactoryTestServer(t, t.TempDir())
	cwd := t.TempDir()
	ws := idleTestWorkspace(t, s, cwd)
	owner := idleTestAgentRecord(ws, "owner", "mock", time.Now())
	reader := &idleStubSession{}
	idleTestRegister(t, s, owner, reader)
	ctx, desk, phone := queueClients(t, s)
	for _, pair := range [][2]string{{"middle", "owner"}, {"leaf", "middle"}} {
		rec := idleTestAgentRecord(ws, pair[0], "mock", time.Now())
		rec.ManualTitleSet = true
		rec.ParentAgentID = &pair[1]
		if _, err := s.commitNewAgent(rec, providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd, Model: "e2e-fast-stream"})); err != nil {
			t.Fatal(err)
		}
	}
	if out := localRequest(t, ctx, desk, "agent.subscription.update.request", map[string]any{"agentId": "middle", "targetAgentId": "owner", "action": "add", "requestId": "edge"}); out["subscribed"] != true {
		t.Fatal(out)
	}
	for _, id := range []string{"middle", "leaf"} {
		if out := localRequest(t, ctx, desk, "agent.message.send.request", map[string]any{"agentId": id, "text": "isolated " + id, "requestId": "send-" + id}); out["accepted"] != true {
			t.Fatal(out)
		}
	}
	wait := func(ms int) map[string]any {
		return localRequest(t, ctx, phone, "agent.wait_for_finish.request", map[string]any{"agentId": "owner", "requestId": "wait", "timeoutMs": ms})
	}
	if out := wait(100); out["status"] != "timeout" {
		t.Fatal(out)
	}
	if out := wait(15000); out["status"] != "idle" {
		t.Fatal(out)
	}
	s.deliverAgentReports(ctx, "owner")
	if got := reader.promptedTexts(); len(got) != 1 || !strings.Contains(got[0], "middle") {
		t.Fatalf("expected one final report: %q", got)
	}
	snap, _ := s.snapshotAgentRuntime("middle")
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap.runtime.turnSeq != 2 {
		t.Fatalf("middle finished before child handoff, turns = %d", snap.runtime.turnSeq)
	}
}

type lostReportAck struct {
	reportRecipient
}

func (r *lostReportAck) Prompt(ctx context.Context, text string, images []sdk.ImageContent) error {
	if err := r.idleStubSession.Prompt(ctx, text, images); err != nil {
		return err
	}
	return context.DeadlineExceeded
}

// Lose the provider acknowledgement after it receives the handoff.
// Restart with the same journals, then reconcile a late positive ACK.
func TestFinishGraphLostAck(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	s := newFactoryTestServer(t, home)
	owner := store.AgentRecord{ID: "reader", Provider: "mock", Cwd: cwd, LastStatus: "idle"}
	first := &lostReportAck{reportRecipient{ids: make(chan string, 4)}}
	idleTestRegister(t, s, owner, first)
	submit := func(id string) {
		t.Helper()
		rec := store.AgentRecord{ID: id, Provider: "mock", Cwd: cwd, LastStatus: "idle", ParentAgentID: &owner.ID}
		idleTestRegister(t, s, rec, &idleStubSession{})
		if _, err := s.recordAgentReports(rec, "one", finishReasonFinished); err != nil {
			t.Fatal(err)
		}
		s.deliverAgentReports(t.Context(), owner.ID)
	}
	submit("worker")
	if got := first.promptedTexts(); len(got) != 1 {
		t.Fatal(got)
	}
	id := <-first.ids
	if status, err := s.store.MessageDelivery(owner.ID, id); status != "pending" || err != nil {
		t.Fatal(status, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = newFactoryTestServer(t, home)
	second := &idleStubSession{}
	idleTestRegister(t, s, owner, second)
	s.recoverAgentReports()
	submit("independent")
	if got := second.promptedTexts(); len(got) != 1 || !strings.Contains(got[0], "independent") || strings.Contains(got[0], "worker") {
		t.Fatal(got)
	}
	graph, err := s.currentFinishGraph()
	if err != nil || graph.inspect(owner.ID, "").blocker != "child report" {
		t.Fatal("uncertain receipt released", err)
	}
	if err := s.store.FinishDelivery(owner.ID, id, true); err != nil {
		t.Fatal(err)
	}
	s.recoverAgentReports()
	s.deliverAgentReports(t.Context(), owner.ID)
	rows, err := s.store.AgentSubscriptions()
	if err != nil || len(rows) != 2 || len(rows[0].Pending)+len(rows[1].Pending) != 0 || len(second.promptedTexts()) != 1 {
		t.Fatal("ACK not retired exactly once", err)
	}
}
