package server

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/protocol/protocoldto"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/coder/websocket"
)

type p30Session struct {
	idleStubSession
	calls    atomic.Int32
	refuse   bool
	timedOut bool
	failSave bool
	changed  chan struct{}
	release  chan struct{}
}

func (s *p30Session) Abort(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = "idle"
	return nil
}

func (s *p30Session) GetState(context.Context) (*sdk.SessionState, error) {
	if s.failSave {
		return nil, errors.New("fixture lost replacement")
	}
	return &sdk.SessionState{SessionID: "native"}, nil
}

func (s *p30Session) TreeEntryForMessage(id string) (string, bool) { return id, true }

func (s *p30Session) RewindCapabilities() providers.RewindCapabilities {
	return providers.RewindCapabilities{Conversation: true, Files: true}
}

func (s *p30Session) RewindConversation(context.Context, string) error {
	s.calls.Add(1)
	if s.refuse {
		return sdk.RewindRefused{Err: errors.New("unknown checkpoint")}
	}
	if s.timedOut {
		return context.DeadlineExceeded
	}
	s.mu.Lock()
	s.timeline = nil
	s.mu.Unlock()
	if s.changed != nil {
		close(s.changed)
		<-s.release
	}
	return nil
}

func (s *p30Session) RewindFiles(context.Context, string) error {
	return errors.New("fixture checkpoint unavailable")
}

func TestP30Partial(t *testing.T) {
	s := newAgentCreateTestServer(t)
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	rec.ManualTitleSet = true
	p := &p30Session{}
	p.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "m1", Text: "prior"}}})
	idleTestRegister(t, s, rec, p)
	ctx, a, b := queueClients(t, s)
	out := localRequest(t, ctx, a, "agent.rewind.request", map[string]any{"agentId": "target", "messageId": "m1", "mode": "both", "requestId": "rw"})
	t.Log(out)
	if !strings.Contains(out["error"].(string), "conversation rewind succeeded but file rewind failed") {
		t.Fatal("did not reach partial failure")
	}
	sent := localRequest(t, ctx, b, "agent.message.send.request", queueRequest("fresh", "after partial rewind"))
	t.Log(sent, p.promptedTexts())
	if sent["accepted"] == true || len(p.promptedTexts()) != 0 {
		t.Fatal("second client prompted without reconciliation")
	}
	if resp := localRequest(t, ctx, b, "agent.queue.admit.request", queueRequest("queued", "must not queue")); resp["error"] == nil {
		t.Fatal(resp)
	}
	if resp := localRequest(t, ctx, b, "agent.message.get_delivery.request", map[string]any{"agentId": "target", "messageId": "fresh", "requestId": "delivery"}); resp["status"] != "unknown" {
		t.Fatal(resp)
	}
	info := localRequest(t, ctx, b, "agent.get.request", map[string]any{"agentId": "target", "requestId": "lookup"})
	recovery := info["agent"].(map[string]any)["rewindRecovery"].(map[string]any)
	if recovery["conversation"] != "applied" || recovery["files"] != "failed" {
		t.Fatal(recovery)
	}
	sink := &recordingSink{}
	registerPermissionOwner(s, sink)
	captured := withRequestSessionContext(ctx, s.sessionContextForSink(sink))
	s.connectionRegistry.update(sink, newAdmittedSessionContext(newPrincipal("device", "", "", "", "device", []string{"workspace.read"}, nil)))
	if err := s.resolveRewind(captured, sink, protocoldto.AgentRewindResolveRequestMessage{AgentId: "target", ServerId: recovery["serverId"].(string), Session: recovery["session"].(string), AttemptId: recovery["attemptId"].(string)}); err == nil {
		t.Fatal("revoked client released rewind")
	}
	resolve := resolution(recovery)
	resolve["attemptId"] = "stale"
	if got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolve); got["accepted"] != false {
		t.Fatal(got)
	}
	if got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolution(recovery)); got["accepted"] != true {
		t.Fatal(got)
	}
	for _, client := range []*websocket.Conn{a, b} {
		if got := localRequest(t, ctx, client, "agent.message.send.request", queueRequest("fresh", "after partial rewind")); got["accepted"] != true {
			t.Fatal(got)
		}
	}
	stale := localRequest(t, ctx, a, "agent.rewind.request", map[string]any{"agentId": "target", "messageId": "m1", "mode": "both", "requestId": "rw"})
	if stale["ok"] != false || p.calls.Load() != 1 || len(p.promptedTexts()) != 1 {
		t.Fatal(stale, p.calls.Load(), p.promptedTexts())
	}
}

func resolution(r map[string]any) map[string]any {
	return map[string]any{"agentId": "target", "requestId": "resolve", "attemptId": r["attemptId"], "serverId": r["serverId"], "session": r["session"]}
}

func p30Review(t *testing.T, ctx context.Context, b *websocket.Conn) map[string]any {
	t.Helper()
	info := localRequest(t, ctx, b, "agent.get.request", map[string]any{"agentId": "target", "requestId": "review"})
	recovery, ok := info["agent"].(map[string]any)["rewindRecovery"].(map[string]any)
	if !ok {
		t.Fatal(info)
	}
	return recovery
}

func TestP30RaceRestart(t *testing.T) {
	for _, failure := range []bool{true, false} {
		t.Run(map[bool]string{true: "save-failed", false: "ack-lost"}[failure], func(t *testing.T) {
			s := newAgentCreateTestServer(t)
			ws := idleTestWorkspace(t, s, t.TempDir())
			rec := idleTestAgentRecord(ws, "target", "mock", time.Now())
			rec.ManualTitleSet = true
			rec.Persistence = &store.AgentPersistenceHandle{Provider: "mock", SessionID: "native", NativeHandle: "native"}
			retained := sdk.TimelineEntry{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "keep", Text: "original"}}
			p := &p30Session{failSave: failure, changed: make(chan struct{}), release: make(chan struct{})}
			p.SeedTimeline([]sdk.TimelineEntry{retained, {Seq: 2, Item: sdk.TimelineItem{Type: "user_message", MessageID: "drop", Text: "revert"}}})
			idleTestRegister(t, s, rec, p).runtimeID = "original-runtime"
			sibling := &idleStubSession{}
			other := idleTestAgentRecord(ws, "sibling", "mock", time.Now())
			other.ManualTitleSet = true
			idleTestRegister(t, s, other, sibling)
			ctx, a, b := queueClients(t, s)
			sendSessionFrame(t, ctx, a, map[string]any{"type": "agent.rewind.request", "agentId": "target", "mode": "conversation", "messageId": "drop", "requestId": "lost"})
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-p.changed:
			}
			raced := localRequest(t, ctx, b, "agent.message.send.request", queueRequest("race", "blocked"))
			close(p.release)
			if raced["accepted"] != false {
				t.Fatal(raced)
			}
			independent := queueRequest("independent", "sibling edit")
			independent["agentId"] = "sibling"
			if out := localRequest(t, ctx, b, "agent.message.send.request", independent); out["accepted"] != true || len(sibling.promptedTexts()) != 1 {
				t.Fatal(out)
			}
			// Let B inspect the completed operation without reading A's response.
			r := p30Review(t, ctx, b)
			for r["conversation"] == "unknown" {
				r = p30Review(t, ctx, b)
			}
			if r["saved"] == failure || p.calls.Load() != 1 || len(p.promptedTexts()) != 0 {
				t.Fatal(r)
			}
			t.Log("racing send", raced, "B read", r)
			_ = a.CloseNow()
			_ = b.CloseNow()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			restarted := newFactoryTestServer(t, s.HomeDir())
			saved, err := restarted.Store().GetAgent("target")
			if err != nil || saved == nil {
				t.Fatal(err)
			}
			second := &p30Session{}
			idleTestRegister(t, restarted, *saved, second).runtimeID = "second-runtime"
			ctx, a, b = queueClients(t, restarted)
			after := p30Review(t, ctx, b)
			if after["attemptId"] != r["attemptId"] {
				t.Fatal(after)
			}
			if out := localRequest(t, ctx, b, "agent.message.send.request", queueRequest("race", "blocked")); out["accepted"] != false {
				t.Fatal(out)
			}
			for _, key := range []string{"serverId", "agentId", "session", "attemptId"} {
				stale := resolution(r)
				stale[key] = "sibling"
				if got := localRequest(t, ctx, b, "agent.rewind.resolve.request", stale); got["accepted"] != false {
					t.Fatal(key, got)
				}
			}
			if failure {
				for _, rows := range [][]sdk.TimelineEntry{nil, {{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "keep", Text: "other history"}}}} {
					second.mu.Lock()
					second.timeline = rows
					second.mu.Unlock()
					got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolution(r))
					if got["accepted"] != false {
						t.Fatal("inconclusive history released guard", got)
					}
					t.Log("inconclusive", got)
				}
			}
			second.mu.Lock()
			second.timeline = []sdk.TimelineEntry{retained}
			second.mu.Unlock()
			for _, want := range []bool{true, false} {
				got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolution(r))
				t.Log("reconciliation", got)
				if got["accepted"] != want {
					t.Fatal(got)
				}
			}
			if len(second.Timeline()) != 1 || second.calls.Load() != 0 || len(second.promptedTexts()) != 0 {
				t.Fatal("reconciliation replayed work")
			}
			fresh := queueRequest("deliberate", "intentional new turn")
			fresh["type"] = "agent.message.send.request"
			sendSessionFrame(t, ctx, a, fresh)
			for {
				got := localRequest(t, ctx, b, "agent.message.get_delivery.request", map[string]any{"agentId": "target", "messageId": "deliberate", "requestId": "delivery"})
				if got["status"] == "accepted" {
					break
				}
				if got["status"] != "unknown" && got["status"] != "pending" {
					t.Fatal(got)
				}
			}
			_ = a.CloseNow()
			got := localRequest(t, ctx, b, "agent.message.send.request", queueRequest("deliberate", "intentional new turn"))
			if got["accepted"] != true || len(second.promptedTexts()) != 1 {
				t.Fatal(got, second.promptedTexts())
			}
			stale := localRequest(t, ctx, b, "agent.rewind.request", map[string]any{"agentId": "target", "mode": "conversation", "messageId": "keep", "requestId": "lost"})
			if stale["ok"] != false || second.calls.Load() != 0 {
				t.Fatal(stale)
			}
			t.Log("prompt after dropped receipt", got, second.promptedTexts(), "stale rewind", stale)
		})
	}
}

func TestP30QueueStaysHeld(t *testing.T) {
	s := newAgentCreateTestServer(t)
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	rec.ManualTitleSet = true
	p := &p30Session{}
	p.status = "running"
	p.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "m1", Text: "prior"}}})
	idleTestRegister(t, s, rec, p)
	ctx, a, b := queueClients(t, s)
	for i, id := range []string{"one", "two"} {
		if out := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest(id, id)); out["seq"] != float64(i+1) {
			t.Fatal(out)
		}
	}
	if out := localRequest(t, ctx, b, "agent.cancel.request", map[string]any{"agentId": "target", "requestId": "stop"}); out["error"] != nil {
		t.Fatal(out)
	}

	out := localRequest(t, ctx, a, "agent.rewind.request", map[string]any{"agentId": "target", "messageId": "m1", "mode": "both", "requestId": "rw"})
	if out["ok"] != false || out["recovery"] == nil {
		t.Fatal(out)
	}
	s.StartAgentQueues()
	list := func() map[string]any {
		out := localRequest(t, ctx, b, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
		rows := out["items"].([]any)
		if out["held"] != true || len(rows) != 2 || rows[0].(map[string]any)["messageId"] != "one" || rows[1].(map[string]any)["messageId"] != "two" || len(p.promptedTexts()) != 0 {
			t.Fatal(out, p.promptedTexts())
		}
		return out
	}
	reopen := func() map[string]any {
		return localRequest(t, ctx, b, "agent.queue.reopen.request", map[string]any{"agentId": "target", "requestId": "release", "revision": list()["revision"]})
	}
	if got := reopen(); got["error"] == nil {
		t.Fatal(got)
	}
	if got := localRequest(t, ctx, b, "agent.queue.admit.request", queueRequest("one", "one")); got["seq"] != float64(1) {
		t.Fatal(got)
	}
	if got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolution(p30Review(t, ctx, b))); got["accepted"] != true {
		t.Fatal(got)
	}
	t.Log("after resolution", list())
	if got := reopen(); got["error"] != nil {
		t.Fatal(got)
	}
	waitForEmptyQueue(t, ctx, a)
	if got := p.promptedTexts(); strings.Join(got, ",") != "one,two" {
		t.Fatal(got)
	}
}

func TestP30RefusalAndTimeout(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		s := newAgentCreateTestServer(t)
		rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
		rec.ManualTitleSet = true
		p := &p30Session{refuse: !timeout, timedOut: timeout}
		p.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "m1", Text: "prior"}}})
		idleTestRegister(t, s, rec, p)
		ctx, a, b := queueClients(t, s)
		req := map[string]any{"agentId": "target", "requestId": "rw", "mode": "conversation", "messageId": "m1"}
		out := localRequest(t, ctx, a, "agent.rewind.request", req)
		if out["ok"] != false {
			t.Fatal(out)
		}
		if timeout {
			r := p30Review(t, ctx, b)
			if r["conversation"] != "unknown" {
				t.Fatal(r)
			}
			if got := localRequest(t, ctx, b, "agent.rewind.resolve.request", resolution(r)); got["accepted"] != false {
				t.Fatal(got)
			}
			if got := localRequest(t, ctx, b, "agent.rewind.request", req); got["ok"] != false {
				t.Fatal(got)
			}
		}
		got := localRequest(t, ctx, b, "agent.message.send.request", queueRequest("fresh", "deliberate"))
		if got["accepted"] == timeout || p.calls.Load() != 1 {
			t.Fatal(got, p.calls.Load())
		}
		t.Log(out, got)
	}
}

func TestP30QueueFencedMutations(t *testing.T) {
	s := newAgentCreateTestServer(t)
	rec := idleTestAgentRecord(idleTestWorkspace(t, s, t.TempDir()), "target", "mock", time.Now())
	rec.ManualTitleSet = true
	p := &p30Session{}
	p.status = "running"
	p.SeedTimeline([]sdk.TimelineEntry{{Seq: 1, Item: sdk.TimelineItem{Type: "user_message", MessageID: "m1", Text: "prior"}}})
	idleTestRegister(t, s, rec, p)
	ctx, a, b := queueClients(t, s)
	for i, id := range []string{"one", "two"} {
		if out := localRequest(t, ctx, a, "agent.queue.admit.request", queueRequest(id, id)); out["seq"] != float64(i+1) {
			t.Fatal(out)
		}
	}
	// Simulate restart between recording an uncertain rewind and pausing the queue.
	if _, updated, err := s.store.UpdateAgent(rec.ID, func(current *store.AgentRecord) bool {
		current.Rewind = &store.RewindAttempt{ID: "pending", Conversation: "unknown"}
		return true
	}); err != nil || !updated {
		t.Fatal("record rewind", err)
	}
	for _, op := range []string{"promote", "withdraw"} {
		req := map[string]any{"agentId": "target", "requestId": op, "messageId": "two"}
		if op == "promote" {
			req["activeTurnBehavior"] = "interrupt"
		} else {
			req["messageId"] = "one"
		}
		if got := localRequest(t, ctx, b, "agent.queue."+op+".request", req); got["error"] == nil {
			t.Errorf("%s succeeded during reconciliation", op)
		}
	}
	if err := s.store.ClaimQueuedPrompt("target", 1, s.epoch); err != store.ErrRewindPending {
		t.Fatal("claim during rewind", err)
	}
	q, err := s.store.ReadAgentQueue("target")
	if err != nil || len(q.Items) != 2 || q.Items[0].ID != "one" || len(p.promptedTexts()) != 0 {
		t.Fatal("fenced queue changed", err)
	}
}
