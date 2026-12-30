package server

import (
	"os"
	"strings"
	"testing"
	"time"
)

func (f switchPeerFixture) sourceCalls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(f.sourceLog)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestProviderSwitchSameProviderAuthority(t *testing.T) {
	for _, kind := range []string{"immediate", "queued", "queued-restored"} {
		t.Run(kind, func(t *testing.T) {
			f := newSwitchPeerFixture(t)
			s := f.server
			ctx, owner, requester := queueClients(t, s)
			scope := &sessionScopeFixture{ctx: ctx, ownerWS: owner, scopedWS: requester}
			sid := scope.sessionIDForOtherConnection(t)
			mp, err := s.ensureAgentLoaded(f.id)
			if err != nil {
				t.Fatal(err)
			}
			choice := map[string]any{"provider": "source", "model": "alt", "thinkingOptionId": "high"}
			req := map[string]any{"agentId": f.id, "requestId": "blocked", "messageId": "blocked", "providerSwitch": choice}
			before := f.sourceCalls(t)
			var release func()
			if kind == "immediate" {
				// Hold the lifecycle gate after the RPC has reserved its receipt.
				release = s.beginLifecycleMutation(f.id)
				defer release()
				req["type"] = "agent.provider.switch.request"
				req["interrupt"] = false
				sendSessionFrame(t, ctx, requester, req)
				waitForCondition(t, 5*time.Second, func() bool {
					status, _, err := s.store.MessageReceipt(f.id, "blocked")
					return err == nil && status == "pending"
				}, "switch receipt reserved")
			} else {
				// Pause the ownership check after the queue claim and live catalog probe.
				mp.projectionMu.Lock()
				release = mp.projectionMu.Unlock
				defer func() {
					if release != nil {
						release()
					}
				}()
				req["text"] = "must stay held"
				if out := localRequest(t, ctx, requester, "agent.queue.admit.request", req); out["seq"] != float64(1) {
					t.Fatal(out)
				}
				waitForCondition(t, 5*time.Second, func() bool {
					q, err := s.store.ReadAgentQueue(f.id)
					return err == nil && len(q.Items) == 1 && q.Items[0].Attempt == s.epoch && strings.Contains(strings.TrimPrefix(f.sourceCalls(t), before), `"method":"session/new"`)
				}, "claimed switch reached catalog")
			}
			if out := localRequest(t, ctx, owner, "access.session.set_scope.request", map[string]any{"sessionId": sid, "requestId": "narrow", "scope": map[string]any{"workspaceIds": []string{"other"}}}); out["updated"] != true {
				t.Fatal(out)
			}
			afterRevoke := f.sourceCalls(t)
			if kind == "queued-restored" {
				// A later grant must not revive a row revoked under the old one.
				if out := localRequest(t, ctx, owner, "access.session.set_scope.request", map[string]any{"sessionId": sid, "requestId": "restore", "scope": nil}); out["updated"] != true {
					t.Fatal(out)
				}
			}
			release()
			release = nil
			if kind == "immediate" {
				waitForCondition(t, 5*time.Second, func() bool {
					status, _, err := s.store.MessageReceipt(f.id, "blocked")
					return err == nil && status != "pending"
				}, "switch receipt settled")
				status, _, err := s.store.MessageReceipt(f.id, "blocked")
				if err != nil || status != "unknown" {
					t.Errorf("revoked switch receipt: %s, %v", status, err)
				}
			} else {
				waitForCondition(t, 5*time.Second, func() bool { return !s.queues.active(f.id) }, "revoked queue dispatch stopped")
				q, err := s.store.ReadAgentQueue(f.id)
				if err != nil || q.Hold == 0 || len(q.Items) != 1 || !q.Items[0].Revoked || q.Items[0].Attempt != "" {
					t.Fatal("revoked row was not retained and held", err)
				}
			}
			if calls := strings.TrimPrefix(f.sourceCalls(t), afterRevoke); calls != "" {
				t.Errorf("provider requests after revocation: %d", strings.Count(calls, `"method"`))
			}
			if cfg := mp.recordSnapshot().Config; cfg != nil && derefOr(cfg.Model, "") == "alt" {
				t.Error("revoked model persisted")
			}
		})
	}
}

func TestProviderSwitchSameProviderAllowed(t *testing.T) {
	f := newSwitchPeerFixture(t)
	ctx, desk, phone := queueClients(t, f.server)
	req := map[string]any{"agentId": f.id, "requestId": "allowed", "messageId": "allowed", "providerSwitch": map[string]any{"provider": "source", "model": "alt"}, "interrupt": false}
	if out := localRequest(t, ctx, desk, "agent.provider.switch.request", req); out["error"] != nil {
		t.Fatal(out)
	}
	if status, _, err := f.server.store.MessageReceipt(f.id, "allowed"); err != nil || status != "accepted" {
		t.Fatal(status, err)
	}
	if calls := f.sourceCalls(t); strings.Contains(calls, "session/prompt") || !strings.Contains(calls, `"value":"alt"`) {
		t.Fatal("expected only a model change")
	}
	queued := map[string]any{"agentId": f.id, "requestId": "queued", "messageId": "queued", "text": "allowed turn", "providerSwitch": map[string]any{"provider": "source", "model": "base", "thinkingOptionId": "high"}}
	if out := localRequest(t, ctx, phone, "agent.queue.admit.request", queued); out["seq"] != float64(1) {
		t.Fatal(out)
	}
	waitForCondition(t, 8*time.Second, func() bool { q, err := f.server.store.ReadAgentQueue(f.id); return err == nil && len(q.Items) == 0 }, "authorized queue delivered")
	f.finish(t)
	read, err := f.server.historyForRead(f.id)
	if err != nil || read.record.ProviderHistory != nil || strings.Count(f.sourceCalls(t), "session/prompt") != 1 {
		t.Fatal("unexpected switch or prompt count", err)
	}
	for _, row := range read.rows {
		if strings.Contains(row.Item.Text, "allowed turn; model base; thinking high") {
			return
		}
	}
	t.Fatal("missing queued settings")
}
