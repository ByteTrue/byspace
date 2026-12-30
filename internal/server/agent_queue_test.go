package server

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/coder/websocket"
)

func queueClients(t *testing.T, s *Server) (context.Context, *websocket.Conn, *websocket.Conn) {
	t.Helper()
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	return ctx, dialOpenSession(t, ctx, url, "desk"), dialOpenSession(t, ctx, url, "phone")
}

func queueRequest(id, text string) map[string]any {
	return map[string]any{"agentId": "target", "requestId": "admit-" + id, "messageId": id, "text": text}
}

func TestAgentQueueBusyClients(t *testing.T) {
	s, session := newInterruptSession(t)
	ctx, a, b := queueClients(t, s)
	session.abort = func(context.Context) error { t.Error("admission interrupted the active turn"); return nil }
	for i, ws := range []*websocket.Conn{a, b, a} {
		id := []string{"one", "two", "one"}[i]
		out := localRequest(t, ctx, ws, "agent.queue.admit.request", queueRequest(id, id))
		if out["seq"] != []float64{1, 2, 1}[i] || out["messageId"] != id || out["error"] != nil {
			t.Fatal(out)
		}
	}
	for _, ws := range []*websocket.Conn{a, b} {
		out := localRequest(t, ctx, ws, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		rows := out["items"].([]any)
		if len(rows) != 2 || rows[0].(map[string]any)["messageId"] != "one" || rows[1].(map[string]any)["messageId"] != "two" {
			t.Fatal(out)
		}
	}
	if got := session.promptedTexts(); len(got) > 0 {
		t.Fatal(got)
	}
}

func TestAgentQueueStop(t *testing.T) {
	s, session := newInterruptSession(t)
	session.abort = func(context.Context) error { session.end(); return nil }
	ctx, a, b := queueClients(t, s)
	if out := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest("one", "hello")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, b, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] != nil {
		t.Fatal(out)
	}
	out := localRequest(t, ctx, b, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
	if out["held"] != true || len(out["items"].([]any)) != 1 {
		t.Fatal(out)
	}
	if r := localRequest(t, ctx, b, "agent.queue.reopen.request", map[string]any{"agentId": "target", "requestId": "reopen", "revision": out["revision"]}); r["error"] != nil {
		t.Fatal(r)
	}
	waitForEmptyQueue(t, ctx, a)
	if got := session.promptedTexts(); !slices.Equal(got, []string{"hello"}) {
		t.Fatal(got)
	}
}

func TestAgentQueueLostAckRestart(t *testing.T) {
	s, first := newInterruptSession(t)
	ctx, a, b := queueClients(t, s)
	dropped := queueRequest("one", "first")
	dropped["type"] = "agent.queue.admit.request"
	sendSessionFrame(t, ctx, a, dropped)
	// Confirmation on a separate socket proves admission without consuming the ACK.
	for {
		out := localRequest(t, ctx, b, "agent.message.get_delivery.request", map[string]any{"agentId": "target", "messageId": "one", "requestId": "resolve"})
		if out["status"] == "accepted" && out["seq"] == float64(1) {
			break
		}
		if out["status"] != "unknown" {
			t.Fatal(out)
		}
	}
	_ = a.CloseNow()
	if out := localRequest(t, ctx, b, "agent.queue.admit.request", queueRequest("two", "second")); out["seq"] != float64(2) {
		t.Fatal(out)
	}
	if got := first.promptedTexts(); len(got) != 0 {
		t.Fatal(got)
	}
	_ = b.CloseNow()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	resumed := newFactoryTestServer(t, s.HomeDir())
	rec, err := resumed.Store().GetAgent("target")
	if err != nil || rec == nil {
		t.Fatal(err)
	}
	second := &idleStubSession{status: "idle"}
	idleTestRegister(t, resumed, *rec, second)
	ctx, a, b = queueClients(t, resumed)
	for _, ws := range []*websocket.Conn{a, b} {
		out := localRequest(t, ctx, ws, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		rows := out["items"].([]any)
		if len(rows) != 2 || rows[0].(map[string]any)["text"] != "first" || rows[1].(map[string]any)["text"] != "second" {
			t.Fatal(out)
		}
	}
	resumed.StartAgentQueues()
	waitForEmptyQueue(t, ctx, a)
	if out := localRequest(t, ctx, b, "agent.queue.admit.request", queueRequest("one", "first")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, b, "agent.queue.admit.request", queueRequest("one", "changed")); out["error"] == nil {
		t.Fatal("queued ID reused", out)
	}
	if got := second.promptedTexts(); !slices.Equal(got, []string{"first", "second"}) {
		t.Fatal(got)
	}
	for _, id := range []string{"missing", "one"} {
		agent := "target"
		if id == "one" {
			agent = "sibling"
		}
		out := localRequest(t, ctx, b, "agent.message.get_delivery.request", map[string]any{"agentId": agent, "messageId": id, "requestId": "absent"})
		if out["status"] != "unknown" || out["seq"] != nil {
			t.Fatal(out)
		}
	}
}

func waitForEmptyQueue(t *testing.T, ctx context.Context, ws *websocket.Conn) {
	t.Helper()
	for {
		out := localRequest(t, ctx, ws, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		if out["error"] != nil || out["held"] == true {
			t.Fatal(out)
		}
		if len(out["items"].([]any)) == 0 {
			return
		}
		select {
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal(out)
		}
	}
}

func TestAgentQueueRefusedStorage(t *testing.T) {
	s, session := newInterruptSession(t)
	ctx, a, _ := queueClients(t, s)
	refuse := func(string, []byte, os.FileMode) error { return errors.New("private path") }
	s.Store().SetAtomicWriter(refuse)
	if out := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest("one", "hello")); out["error"] == nil || out["seq"] != nil {
		t.Fatal(out)
	}
	s.Store().SetAtomicWriter(nil)
	if out := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest("one", "hello")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	s.Store().SetAtomicWriter(refuse)
	if out := localRequest(t, ctx, a, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] == nil {
		t.Fatal(out)
	}
	s.Store().SetAtomicWriter(nil)
	if turn, _ := session.ActiveTurn(); turn != "A" || len(session.promptedTexts()) != 0 {
		t.Fatal("failed hold affected provider")
	}
}

func TestAgentQueueHeldRestartAndDirectRelease(t *testing.T) {
	s, first := newInterruptSession(t)
	first.abort = func(context.Context) error { first.end(); return nil }
	ctx, a, b := queueClients(t, s)
	if out := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest("held", "held")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, b, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] != nil {
		t.Fatal(out)
	}
	_ = a.CloseNow()
	_ = b.CloseNow()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	resumed := newFactoryTestServer(t, s.HomeDir())
	rec, err := resumed.Store().GetAgent("target")
	if err != nil || rec == nil {
		t.Fatal(err)
	}
	second := &idleStubSession{status: "idle"}
	idleTestRegister(t, resumed, *rec, second)
	resumed.StartAgentQueues()
	ctx, a, b = queueClients(t, resumed)
	if out := localRequest(t, ctx, a, "agent.message.send.request", queueRequest("command", "/status")); out["accepted"] != true {
		t.Fatal(out)
	}
	list := localRequest(t, ctx, b, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
	if list["held"] != true || len(list["items"].([]any)) != 1 {
		t.Fatal(list)
	}
	if out := localRequest(t, ctx, a, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop-again"}); out["error"] != nil {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, b, "agent.queue.reopen.request", map[string]any{"agentId": "target", "requestId": "stale", "revision": list["revision"]}); out["error"] == nil {
		t.Fatal("reopened stale hold")
	}
	if out := localRequest(t, ctx, a, "agent.message.send.request", queueRequest("direct", "new prompt")); out["accepted"] != true {
		t.Fatal(out)
	}
	waitForEmptyQueue(t, ctx, b)
	if got := second.promptedTexts(); !slices.Equal(got, []string{"/status", "new prompt", "held"}) {
		t.Fatal(got)
	}
}

func TestAgentQueueRevokedScope(t *testing.T) {
	s, session := newInterruptSession(t)
	session.abort = func(context.Context) error { session.end(); return nil }
	ctx, owner, scoped := queueClients(t, s)
	f := &sessionScopeFixture{ctx: ctx, ownerWS: owner, scopedWS: scoped}
	sid := f.sessionIDForOtherConnection(t)
	if out := localRequest(t, ctx, scoped, "agent.queue.admit.request", queueRequest("one", "revoked")); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, owner, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] != nil {
		t.Fatal(out)
	}
	if out := localRequest(t, ctx, owner, "access.session.set_scope.request", map[string]any{"sessionId": sid, "requestId": "narrow", "scope": map[string]any{"workspaceIds": []string{"different"}}}); out["updated"] != true {
		t.Fatal(out)
	}
	expectScopedAccessDenied(t, f, map[string]any{"type": "agent.queue.list.request", "agentId": "target", "requestId": "denied"})
	expectScopedAccessDenied(t, f, map[string]any{"type": "agent.message.get_delivery.request", "agentId": "target", "requestId": "denied-receipt", "messageId": "one"})
	if out := localRequest(t, ctx, owner, "agent.message.send.request", queueRequest("safe", "safe")); out["accepted"] != true {
		t.Fatal(out)
	}
	for {
		q := localRequest(t, ctx, owner, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		if len(q["items"].([]any)) != 1 {
			t.Fatal(q)
		}
		if q["held"] == true {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := session.promptedTexts(); !slices.Equal(got, []string{"safe"}) {
		t.Fatal(got)
	}
}

type timedOutQueueSession struct{ idleStubSession }

func (s *timedOutQueueSession) Prompt(ctx context.Context, text string, images []sdk.ImageContent) error {
	_ = s.idleStubSession.Prompt(ctx, text, images)
	return context.DeadlineExceeded
}

func TestAgentQueueUnknownProviderResult(t *testing.T) {
	s := newAgentCreateTestServer(t)
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	rec.ManualTitleSet = true
	session := &timedOutQueueSession{idleStubSession: idleStubSession{status: "idle"}}
	idleTestRegister(t, s, rec, session)
	ctx, a, b := queueClients(t, s)
	if r := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest("one", "unknown")); r["seq"] != float64(1) {
		t.Fatal(r)
	}
	for {
		q := localRequest(t, ctx, b, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		rows := q["items"].([]any)
		if len(rows) != 1 {
			t.Fatal(q)
		}
		if q["held"] == true {
			if rows[0].(map[string]any)["state"] != "unknown" {
				t.Fatal(q)
			}
			if r := localRequest(t, ctx, b, "agent.queue.reopen.request", map[string]any{"agentId": "target", "requestId": "review", "revision": q["revision"]}); r["error"] == nil {
				t.Fatal(r)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if r := localRequest(t, ctx, b, "agent.queue.admit.request", queueRequest("one", "unknown")); r["seq"] != float64(1) {
		t.Fatal(r)
	}
	if r := localRequest(t, ctx, b, "agent.message.send.request", queueRequest("one", "unknown")); r["accepted"] != false {
		t.Fatal(r)
	}
	if got := session.promptedTexts(); !slices.Equal(got, []string{"unknown"}) {
		t.Fatal(got)
	}
}

func TestAgentQueueWaitsForTurnEnd(t *testing.T) {
	s := newAgentCreateTestServer(t)
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	rec.ManualTitleSet = true
	rec.Persistence = idleTestPersistence("synthetic")
	rec.Persistence.Provider = "mock"
	if err := s.Store().UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session := &interruptSession{idleStubSession: idleStubSession{status: "running", turnID: "first"}}
	if _, err := s.registerAgentSession(rec, session); err != nil {
		t.Fatal(err)
	}
	session.emit(map[string]any{"type": "byspace_turn_started", "turnId": "first"})
	ctx, a, b := queueClients(t, s)
	if r := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest("one", "next")); r["seq"] != float64(1) {
		t.Fatal(r)
	}
	if got := session.promptedTexts(); len(got) > 0 {
		t.Fatal(got)
	}
	session.end()
	session.emit(map[string]any{"type": "byspace_turn_completed", "turnId": "first"})
	waitForEmptyQueue(t, ctx, b)
	if got := session.promptedTexts(); !slices.Equal(got, []string{"next"}) {
		t.Fatal(got)
	}
}

func TestAgentQueueWithdrawSelected(t *testing.T) {
	s, session := newInterruptSession(t)
	session.abort = func(context.Context) error { session.end(); return nil }
	ctx, desk, phone := queueClients(t, s)
	for _, id := range []string{"one", "two", "three"} {
		if r := localRequest(t, ctx, desk, "agent.queue.admit.request", queueRequest(id, id)); r["error"] != nil {
			t.Fatal(r)
		}
	}
	selected := map[string]any{"agentId": "target", "messageId": "two", "requestId": "edit"}
	if r := localRequest(t, ctx, phone, "agent.queue.withdraw.request", selected); r["error"] != nil || r["text"] != "two" {
		t.Fatal(r)
	}
	if r := localRequest(t, ctx, desk, "agent.queue.withdraw.request", selected); r["error"] == nil {
		t.Fatal("stale edit succeeded", r)
	}
	if r := localRequest(t, ctx, desk, "agent.queue.admit.request", queueRequest("two", "two")); r["seq"] != float64(2) {
		t.Fatal(r)
	}
	if r := localRequest(t, ctx, phone, "agent.queue.admit.request", queueRequest("replacement", "edited")); r["seq"] != float64(4) {
		t.Fatal(r)
	}
	session.end()
	s.wakeAgentQueue("target")
	waitForEmptyQueue(t, ctx, desk)
	if got := session.promptedTexts(); !slices.Equal(got, []string{"one", "three", "edited"}) {
		t.Fatal(got)
	}
}

func TestAgentQueuePromoteRacesEditAndStop(t *testing.T) {
	s, session := newInterruptSession(t)
	entered, release := make(chan struct{}), make(chan struct{})
	session.abort = func(ctx context.Context) error {
		close(entered)
		select {
		case <-release:
			session.end()
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ctx, desk, phone := queueClients(t, s)
	for _, id := range []string{"one", "two", "three"} {
		if r := localRequest(t, ctx, desk, "agent.queue.admit.request", queueRequest(id, id)); r["error"] != nil {
			t.Fatal(r)
		}
	}
	selected := map[string]any{"agentId": "target", "requestId": "promote", "messageId": "two", "activeTurnBehavior": "interrupt"}
	if r := localRequest(t, ctx, phone, "agent.queue.promote.request", selected); r["error"] != nil {
		t.Fatal(r)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("promotion never interrupted")
	}
	if r := localRequest(t, ctx, desk, "agent.queue.withdraw.request", map[string]any{"agentId": "target", "messageId": "two", "requestId": "edit"}); r["error"] == nil {
		t.Fatal(r)
	}
	if r := localRequest(t, ctx, desk, "agent.queue.promote.request", selected); r["error"] == nil {
		t.Fatal(r)
	}
	localRequest(t, ctx, desk, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"})
	close(release)
	for {
		r := localRequest(t, ctx, phone, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		rows := r["items"].([]any)
		if len(rows) == 3 {
			continue
		}
		if r["held"] != true || len(rows) != 2 || rows[0].(map[string]any)["text"] != "one" || rows[1].(map[string]any)["text"] != "three" {
			t.Fatal(r)
		}
		break
	}
	if got := session.promptedTexts(); !slices.Equal(got, []string{"two"}) {
		t.Fatal(got)
	}
	selected["messageId"] = "three"
	if r := localRequest(t, ctx, desk, "agent.queue.promote.request", selected); r["error"] == nil {
		t.Fatal("promotion defeated Stop", r)
	}
}
