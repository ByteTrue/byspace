package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/chief"
)

func bindReviewTopic(t *testing.T, srv *Server, main string, thread int) {
	t.Helper()
	if _, err := srv.chief.switchSessionKeyToAgent(chief.MakeTelegramSessionKey(42, thread), main); err != nil {
		t.Fatal(err)
	}
}

func delegateReviewWorker(t *testing.T, srv *Server, main string) string {
	t.Helper()
	sink := &recordingSink{}
	srv.bindSinkAgentIdentity(sink, main)
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "agent.create.request", "requestId": "launch", "callerAgentId": main,
		"config":        map[string]string{"provider": "pi", "cwd": t.TempDir()},
		"initialPrompt": "Check the build",
	}))
	resp := lastSessionPayload[struct{ Status, AgentID, Error string }](t, sink, "agent.create.response")
	if resp.Status != "agent_created" || resp.AgentID == "" {
		t.Fatalf("launch: %+v", resp)
	}
	return resp.AgentID
}

func finishReview(t *testing.T, target, worker *inboxSession, deliveries <-chan string, want string) {
	t.Helper()
	worker.event("completed", "build")
	nextInboxPrompt(t, target)
	target.event("completed", "review")
	var got []string
	for len(deliveries) > 0 {
		got = append(got, <-deliveries)
	}
	if want == "" && len(got) == 0 {
		return
	}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("review deliveries = %q, want %q", got, want)
	}
}

func TestChiefReviewKeepsDelegationTopicAcrossRestart(t *testing.T) {
	srv, _, _, main := inboxFixture(t)
	observeChiefDelivery(t, srv)
	bindReviewTopic(t, srv, main, 7)
	id := delegateReviewWorker(t, srv, main)
	bindReviewTopic(t, srv, main, 8)
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestServer(t, srv.HomeDir())
	reopened.startProviderSession = srv.startProviderSession
	deliveries := observeChiefDelivery(t, reopened)
	target, err := reopened.ensureAgentLoaded(main)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := reopened.ensureAgentLoaded(id)
	if err != nil {
		t.Fatal(err)
	}
	finishReview(t, target.session.(*inboxSession), worker.session.(*inboxSession), deliveries, "42/7: Report")
}

func TestChiefReviewKeepsAdoptionTopic(t *testing.T) {
	srv, target, _, main := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	worker := inboxWorker(t, srv, "original", "existing")
	bindReviewTopic(t, srv, main, 7)
	sink := &recordingSink{}
	srv.bindSinkAgentIdentity(sink, main)
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type": "agent.update.request", "requestId": "follow", "agentId": "existing",
		"labels": map[string]string{"byspace.chief-follow-agent-id": main},
	}))
	if !lastSessionPayload[struct{ Accepted bool }](t, sink, "agent.update.response").Accepted {
		t.Fatal("adoption declined")
	}
	bindReviewTopic(t, srv, main, 8)
	finishReview(t, target, worker, deliveries, "42/7: Report")
}

func TestChiefReviewReadoptionDropsPreviousMail(t *testing.T) {
	srv, target, _, main := inboxFixture(t)
	observeChiefDelivery(t, srv)
	worker := inboxWorker(t, srv, "original", "existing")
	target.event("started", "busy")
	adopt := func(topic int) {
		t.Helper()
		bindReviewTopic(t, srv, main, topic)
		sink := &recordingSink{}
		srv.bindSinkAgentIdentity(sink, main)
		srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
			"type": "agent.update.request", "requestId": "follow", "agentId": "existing",
			"labels": map[string]string{"byspace.chief-follow-agent-id": main},
		}))
		if !lastSessionPayload[struct{ Accepted bool }](t, sink, "agent.update.response").Accepted {
			t.Fatal("adoption declined")
		}
	}
	adopt(7)
	worker.event("completed", "old")
	if len(inboxList(t, srv)) != 1 {
		t.Fatal("expected pending mail before Detach")
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "agent.detach.request", "agentId": "existing", "requestId": "detach"}))
	if !lastSessionPayload[struct{ Accepted bool }](t, sink, "agent.detach.response").Accepted {
		t.Fatal("detach declined")
	}
	adopt(8)
	worker.event("completed", "new")
	if items := inboxList(t, srv); len(items) != 1 || items[0]["turnId"] != "new" {
		t.Fatalf("mail after re-adoption: %v", items)
	}
}

func TestChiefReviewLegacyWorkerStaysLocal(t *testing.T) {
	srv, target, _, main := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	worker := inboxWorkerWithDestination(t, srv, main, "legacy", nil)
	finishReview(t, target, worker, deliveries, "")
}

func TestChiefReviewKeepsWebDeliveryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, key string
		chatID    int64
		want      string
	}{
		{"Web only", "", 0, ""},
		{"configured chat", "", 21, "21/0: Report"},
		{"configured topic", chief.MakeTelegramSessionKey(42, 7), 21, "42/7: Report"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, target, _, main := inboxFixture(t)
			deliveries := observeChiefDelivery(t, srv)
			srv.chief.mu.Lock()
			srv.chief.cfg.Telegram.DefaultSessionKey = tc.key
			srv.chief.cfg.Telegram.DefaultChatID = tc.chatID
			srv.chief.mu.Unlock()
			id := delegateReviewWorker(t, srv, main)
			bindReviewTopic(t, srv, main, 8)
			worker, err := srv.ensureAgentLoaded(id)
			if err != nil {
				t.Fatal(err)
			}
			finishReview(t, target, worker.session.(*inboxSession), deliveries, tc.want)
		})
	}
}

// Sample only after the wait fails. The fixture can omit a Worker start, so
// an unrecorded turn alone doesn't prove rejection. Check the receipt too.
func reviewPromptDiagnostic(srv *Server, main, id string, target *inboxSession) string {
	worker, loaded := srv.snapshotAgentRuntime(id)
	completed := false
	if loaded {
		turn, _ := worker.runtime.turns.lookup("build")
		completed = turn.state == turnCompleted
	}
	mail := "absent"
	items, err := srv.Store().ListChiefInbox(nil) // Skip pruning during diagnosis.
	if err != nil {
		mail = "unreadable"
	}
	for _, item := range items {
		if item.AgentID == id && item.TurnID == "build" && item.Kind == "completed" {
			mail = item.State
			if item.ChiefID != main {
				mail = "other-chief"
			}
			break
		}
	}
	b := srv.chief
	b.inbox.mu.Lock()
	again, draining := b.inbox.draining[main]
	b.inbox.mu.Unlock()
	current, present := srv.snapshotAgentRuntime(main)
	return fmt.Sprintf("workerLoaded=%t workerRunning=%t buildCompleted=%t mail=%s draining=%t queuedWake=%t chiefLoaded=%t sameSession=%t running=%t admitted=%d settling=%d transition=%t stream=%t",
		loaded, worker.agentRecord.LastStatus == "running", completed, mail, draining, again,
		present, current.session == target, current.agentRecord.LastStatus == "running",
		current.admittedPrompts, current.settlingTurns, current.transition != nil, b.hasActiveStream(main))
}

func TestChiefReviewPromptTimeoutDiagnostic(t *testing.T) {
	srv, target, worker, main := inboxFixture(t)
	target.event("started", "private-chat")
	worker.event("started", "private-work")
	worker.event("completed", "build") // Rejected while a different turn owns the Worker.
	got := reviewPromptDiagnostic(srv, main, "worker", target)
	if !strings.Contains(got, "workerRunning=true buildCompleted=false mail=absent") || strings.Contains(got, "private") {
		t.Fatalf("rejected completion: %s", got)
	}
	worker.event("completed", "private-work")
	worker.event("started", "build")
	worker.event("completed", "build")
	got = reviewPromptDiagnostic(srv, main, "worker", target)
	if !strings.Contains(got, "workerRunning=false buildCompleted=true mail=pending") || !strings.Contains(got, "sameSession=true running=true") {
		t.Fatalf("busy Chief: %s", got)
	}
	if got := reviewPromptDiagnostic(srv, main, "worker", worker); !strings.Contains(got, "sameSession=false") {
		t.Fatalf("wrong session: %s", got)
	}
}

func TestChiefReviewInheritsInitiatingTurnDuringRebind(t *testing.T) {
	srv, target, _, main := inboxFixture(t)
	srv.chief.handleTelegramPrompt(&fakeChiefCommandPlatform{}, &chief.TelegramMessage{
		SessionKey: chief.MakeTelegramSessionKey(42, 7),
		ReplyCtx:   chief.TelegramReplyContext{ChatID: 42, ThreadID: 7},
		Content:    "Check the build",
	})
	nextInboxPrompt(t, target)
	target.event("started", "chat")
	bindReviewTopic(t, srv, main, 8)
	id := delegateReviewWorker(t, srv, main)
	target.event("completed", "chat")
	deliveries := observeChiefDelivery(t, srv)
	worker, err := srv.ensureAgentLoaded(id)
	if err != nil {
		t.Fatal(err)
	}
	target.onTimeout = func() string { return reviewPromptDiagnostic(srv, main, id, target) }
	finishReview(t, target, worker.session.(*inboxSession), deliveries, "42/7: Report")
}
