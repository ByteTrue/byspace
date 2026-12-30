package server

import (
	"strings"
	"testing"
)

const deliverySend = `{"type":"agent.message.send.request","requestId":"send","agentId":"target","text":"B","messageId":"original"}`
const deliveryQuery = `{"type":"agent.message.get_delivery.request","requestId":"check","agentId":"target","messageId":"original"}`

func deliveryRequest(t *testing.T, s *Server, request, response string) map[string]any {
	t.Helper()
	sink := &recordingSink{}
	s.handleSessionMessage(t.Context(), sink, []byte(request))
	return decodeLastSessionPayload(t, sink, response)
}

func TestDeliveryReplayAfterLostResponse(t *testing.T) {
	s, sess := newInterruptSession(t)
	sess.end()
	for _, req := range []string{deliverySend, strings.Replace(deliverySend, `"send"`, `"second"`, 1)} {
		out := deliveryRequest(t, s, req, "agent.message.send.response")
		if out["accepted"] != true {
			t.Fatalf("replay failed: %v", out)
		}
		sess.end()
	}
	if got := sess.promptedTexts(); len(got) != 1 {
		t.Fatalf("provider received %v; want just one B", got)
	}
	if out := deliveryRequest(t, s, strings.Replace(deliverySend, `"B"`, `"different"`, 1), "agent.message.send.response"); out["accepted"] != false {
		t.Fatalf("id conflict accepted: %v", out)
	}
	if got := sess.promptedTexts(); len(got) != 1 {
		t.Fatalf("id conflict reached provider: %v", got)
	}
}

func TestDeliveryQueryDuringPrompt(t *testing.T) {
	s, sess := newInterruptSession(t)
	sess.end()
	check := func(want string) {
		t.Helper()
		got := deliveryRequest(t, s, deliveryQuery, "agent.message.get_delivery.response")
		if got["status"] != want || got["requestId"] != "check" || got["error"] != nil {
			t.Fatalf("status want %s got %v", want, got)
		}
	}
	check("unknown")
	sess.beforePrompt = func() {
		check("pending")
		if out := deliveryRequest(t, s, deliverySend, "agent.message.send.response"); out["accepted"] != false {
			t.Fatalf("concurrent replay: %v", out)
		}
	}
	if out := deliveryRequest(t, s, deliverySend, "agent.message.send.response"); out["accepted"] != true {
		t.Fatalf("first send: %v", out)
	}
	check("accepted")
	if got := sess.promptedTexts(); len(got) != 1 {
		t.Fatalf("provider received %v", got)
	}
	other := strings.Replace(deliveryQuery, "target", "other", 1)
	if out := deliveryRequest(t, s, other, "agent.message.get_delivery.response"); out["status"] != "unknown" {
		t.Fatalf("cross-agent receipt: %v", out)
	}
}

func TestPrivateAgentDelivery(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	rec := throwawayChiefRecord("target", "ws", "running")
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.ReserveDelivery(rec.ID, "original", "digest"); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.FinishDelivery(rec.ID, "original", true); err != nil {
		t.Fatal(err)
	}
	got := deliveryRequest(t, srv, deliveryQuery, "agent.message.get_delivery.response")
	if got["status"] != "unknown" || got["seq"] != nil {
		t.Fatalf("private receipt: %v", got)
	}
}
