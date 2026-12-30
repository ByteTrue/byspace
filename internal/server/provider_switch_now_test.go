package server

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestProviderSwitchNow(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "before", "prior context", nil, ""); !ok {
		t.Fatal(err)
	}
	f.finish(t)
	ctx, desk, phone := queueClients(t, f.server)
	req := map[string]any{"agentId": f.id, "requestId": "switch", "messageId": "idle-switch", "providerSwitch": map[string]any{"provider": "target", "model": "alt"}, "interrupt": false}
	if out := localRequest(t, ctx, desk, "agent.provider.switch.request", req); out["error"] != nil {
		t.Fatal(out)
	}
	req["requestId"] = "reconcile"
	if out := localRequest(t, ctx, phone, "agent.provider.switch.request", req); out["error"] != nil {
		t.Fatal(out)
	}
	log, err := os.ReadFile(f.targetLog)
	if err != nil || strings.Contains(string(log), "session/prompt") {
		t.Fatal("unexpected model invocation", err)
	}
	r, err := f.server.historyForRead(f.id)
	if err != nil || r.record.Provider != "target" || len(r.record.ProviderHistory.Previous) != 1 || !r.record.ProviderHistory.ContextPending {
		t.Fatal("missing switch", err)
	}
}

func TestProviderSwitchReadyBeforeInterrupt(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "hold", "/hold", nil, ""); !ok {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.targetGate, []byte("fail"), 0600); err != nil {
		t.Fatal(err)
	}
	choice := map[string]any{"provider": "target", "model": "alt"}
	if ok, _ := f.send(t, "unready", "continue", choice, "interrupt"); ok {
		t.Fatal("unready target accepted")
	}
	data, err := os.ReadFile(f.sourceLog)
	if err != nil || strings.Contains(string(data), "session/cancel") {
		t.Fatal("source interrupted before target readiness", err)
	}
	if err := os.Remove(f.targetGate); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.send(t, "implicit", "continue", choice, ""); ok {
		t.Fatal("implicit interruption")
	}
	if ok, err := f.send(t, "explicit", "continue", choice, "interrupt"); !ok {
		t.Fatal(err)
	}
	f.finish(t)
}

func TestProviderSwitchQueueBoundary(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "hold", "/hold", nil, ""); !ok {
		t.Fatal(err)
	}
	ctx, desk, phone := queueClients(t, f.server)
	choice := map[string]any{"provider": "target", "model": "alt"}
	admit := func(id string, sw bool) {
		t.Helper()
		req := queueRequest(id, id)
		req["agentId"] = f.id
		ws := phone
		if sw {
			req["providerSwitch"] = choice
			ws = desk
		}
		if out := localRequest(t, ctx, ws, "agent.queue.admit.request", req); out["error"] != nil {
			t.Fatal(out)
		}
	}
	admit("before", false)
	admit("switch", true)
	admit("after", false)
	promote := map[string]any{"agentId": f.id, "messageId": "after", "requestId": "cross", "activeTurnBehavior": "interrupt"}
	if out := localRequest(t, ctx, phone, "agent.queue.promote.request", promote); out["error"] == nil {
		t.Fatal("promoted across a switch")
	}
	withdraw := map[string]any{"agentId": f.id, "messageId": "switch", "requestId": "edit"}
	out := localRequest(t, ctx, phone, "agent.queue.withdraw.request", withdraw)
	if out["error"] != nil || !reflect.DeepEqual(out["providerSwitch"], choice) {
		t.Fatalf("withdraw lost target: %v", out)
	}
	q, err := f.server.store.ReadAgentQueue(f.id)
	if err != nil || len(q.Items) != 2 || q.Items[0].ID != "before" || q.Items[1].ID != "after" {
		t.Fatal("wrong rows after edit", err)
	}
}

func TestProviderSwitchNowRejectsPending(t *testing.T) {
	f := newSwitchPeerFixture(t)
	old, err := f.server.ensureAgentLoaded(f.id)
	if err != nil {
		t.Fatal(err)
	}
	old.session = switchPermissionSession{old.session}
	ctx, desk, _ := queueClients(t, f.server)
	req := map[string]any{"agentId": f.id, "requestId": "blocked", "messageId": "pending-switch", "providerSwitch": map[string]any{"provider": "target"}, "interrupt": true}
	if out := localRequest(t, ctx, desk, "agent.provider.switch.request", req); out["error"] == nil || old.closing.Load() || old.recordSnapshot().Provider != "source" {
		t.Fatal(out)
	}
	if _, err := os.Stat(f.targetLog); !os.IsNotExist(err) {
		t.Fatalf("target started during pending decision: %v", err)
	}
}

func TestProviderSwitchPromoteHead(t *testing.T) {
	f := newSwitchPeerFixture(t)
	if ok, err := f.send(t, "hold", "/hold", nil, ""); !ok {
		t.Fatal(err)
	}
	ctx, desk, phone := queueClients(t, f.server)
	req := map[string]any{"agentId": f.id, "requestId": "queue", "messageId": "handoff", "text": "transfer", "providerSwitch": map[string]any{"provider": "target", "model": "alt"}}
	if out := localRequest(t, ctx, desk, "agent.queue.admit.request", req); out["error"] != nil {
		t.Fatal(out)
	}
	promote := map[string]any{"agentId": f.id, "messageId": "handoff", "requestId": "steer", "activeTurnBehavior": "steer"}
	if out := localRequest(t, ctx, phone, "agent.queue.promote.request", promote); out["error"] == nil {
		t.Fatal("steering interrupted the source")
	}
	promote["requestId"] = "now"
	promote["activeTurnBehavior"] = "interrupt"
	if out := localRequest(t, ctx, phone, "agent.queue.promote.request", promote); out["error"] != nil {
		t.Fatal(out)
	}
	waitForCondition(t, 10*time.Second, func() bool {
		q, err := f.server.store.ReadAgentQueue(f.id)
		return err == nil && len(q.Items) == 0
	}, "queued switch dispatched")
	f.finish(t)
	log, err := os.ReadFile(f.targetLog)
	if err != nil || strings.Count(string(log), "session/prompt") != 1 {
		t.Fatal("expected one prompt", err)
	}
}
