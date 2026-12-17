package server

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

type reviewChatSession struct {
	*inboxSession
	active   atomic.Bool
	steered  atomic.Bool
	terminal string
	images   []sdk.ImageContent
}

func (s *reviewChatSession) ActiveTurn() (string, string) {
	if s.active.Load() {
		return "review", ""
	}
	return "", ""
}

func (s *reviewChatSession) Steer(context.Context, string, []sdk.ImageContent) error {
	s.steered.Store(true)
	return nil
}

func (s *reviewChatSession) Abort(context.Context) error {
	if s.active.Swap(false) {
		s.event(s.terminal, "review")
	}
	return nil
}

func (s *reviewChatSession) Prompt(ctx context.Context, text string, images []sdk.ImageContent) error {
	s.images = images
	return s.inboxSession.Prompt(ctx, text, images)
}

func startChatReview(t *testing.T, terminal string) (*Server, *reviewChatSession, string, <-chan string) {
	t.Helper()
	srv := newTestServer(t, t.TempDir())
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	deliveries := observeChiefDelivery(t, srv)
	target := &reviewChatSession{terminal: terminal}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		session := &inboxSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), prompts: make(chan string, 10)}
		if cfg.Cwd == main.Cwd {
			target.inboxSession = session
			return target, nil
		}
		return session, nil
	}
	if _, err := srv.ensureAgentLoaded(main.ID); err != nil {
		t.Fatal(err)
	}
	worker := inboxWorker(t, srv, main.ID, "worker")
	worker.event("completed", "build")
	nextInboxPrompt(t, target.inboxSession)
	target.active.Store(true)
	target.event("started", "review")
	return srv, target, main.ID, deliveries
}

func TestChiefReviewTelegramChat(t *testing.T) {
	// The provider can complete normally while the interrupt is in flight.
	srv, target, id, deliveries := startChatReview(t, "completed")
	inboxWorker(t, srv, id, "second").event("completed", "other-result")
	platform := &fakeChiefCommandPlatform{}
	srv.chief.handleTelegramPrompt(platform, &chief.TelegramMessage{
		SessionKey: chief.MakeTelegramSessionKey(42, 7),
		ReplyCtx:   chief.TelegramReplyContext{ChatID: 42, ThreadID: 7, MessageID: 12},
		Content:    "only macOS",
		Files:      []chief.FileAttachment{{FileName: "scope.txt", Data: []byte("macOS")}},
		Images:     []chief.ImageAttachment{{MimeType: "image/png", Data: []byte("pic")}},
	})
	if target.steered.Load() || platform.lastReply() != "" {
		t.Fatalf("chat steered into hidden review: %v, reply: %q", target.steered.Load(), platform.lastReply())
	}
	if p := nextInboxPrompt(t, target.inboxSession); !strings.HasPrefix(p, "only macOS\n\n[Attached files saved to workspace: ") || !strings.HasSuffix(p, "scope.txt]") {
		t.Fatalf("next turn: %s", p)
	}
	if len(target.images) != 1 || target.images[0].Data != "cGlj" || target.images[0].MimeType != "image/png" {
		t.Fatalf("chat images: %+v", target.images)
	}
	target.event("started", "chat")
	target.event("completed", "chat")
	if len(deliveries) != 1 || <-deliveries != "42/7: Report" {
		t.Fatal("missing chat reply or stale review delivery")
	}
	if p := nextInboxPrompt(t, target.inboxSession); !strings.Contains(p, "other-result") {
		t.Fatalf("lost other delegation: %s", p)
	}
	target.event("completed", "second-review")
	if items := inboxList(t, srv); len(items) != 1 || items[0]["turnId"] != "build" || items[0]["state"] != "review" {
		t.Fatalf("stale review acknowledged: %v", items)
	}
}

type pausedReviewDelivery struct {
	*chiefDelivery
	started chan struct{}
	resume  chan struct{}
}

func (d *pausedReviewDelivery) Reply(ctx context.Context, rc chief.TelegramReplyContext, text string) error {
	close(d.started)
	select {
	case <-d.resume:
		return d.chiefDelivery.Reply(ctx, rc, text)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestChiefReviewWebChatDuringDelivery(t *testing.T) {
	srv, target, id, deliveries := startChatReview(t, "canceled")
	b := srv.chief
	b.mu.Lock()
	d := &pausedReviewDelivery{b.telegram.(*chiefDelivery), make(chan struct{}), make(chan struct{})}
	b.telegram = d
	b.mu.Unlock()
	target.active.Store(false)
	go target.event("completed", "review")
	select {
	case <-d.started:
	case <-time.After(5 * time.Second):
		t.Fatal("review never reached delivery")
	}

	sink := &recordingSink{}
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		srv.handleSessionMessage(t.Context(), sink, []byte(strings.Replace(deliverySend, "target", id, 1)))
	}()
	query := strings.Replace(deliveryQuery, "target", id, 1)
	waitForCondition(t, 3*time.Second, func() bool {
		return deliveryRequest(t, srv, query, "agent.message.get_delivery.response")["status"] == "pending"
	}, "web message reserved during review delivery")
	if len(target.prompts) != 0 {
		t.Fatal("chat overlapped review delivery")
	}
	close(d.resume)
	if p := nextInboxPrompt(t, target.inboxSession); p != "B" {
		t.Fatalf("next turn: %s", p)
	}
	<-sent
	if out := decodeLastSessionPayload(t, sink, "send_agent_message_response"); out["accepted"] != true {
		t.Fatalf("web response: %v", out)
	}
	b.mu.Lock()
	b.telegram = d.chiefDelivery
	b.mu.Unlock()
	target.event("completed", "chat")
	if len(deliveries) != 2 || len(inboxList(t, srv)) != 0 {
		t.Fatal("expected one completed review and a separate chat reply")
	}
}

func TestChiefReviewWebChat(t *testing.T) {
	for _, terminal := range []string{"canceled", "failed"} {
		t.Run(terminal, func(t *testing.T) {
			srv, target, id, deliveries := startChatReview(t, terminal)
			sink := &recordingSink{}
			req := fmt.Sprintf(`{"type":"send_agent_message_request","requestId":"web","messageId":"scope","agentId":%q,"activeTurnBehavior":"steer","text":"only macOS","images":[{"data":"cGlj","mimeType":"image/png"}]}`, id)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			srv.handleSessionMessage(ctx, sink, []byte(req))
			resp := lastSessionPayload[struct {
				Accepted bool
				Error    *string
			}](t, sink, "send_agent_message_response")
			if !resp.Accepted || resp.Error != nil || target.steered.Load() {
				t.Fatalf("web response %+v, steered into review: %v", resp, target.steered.Load())
			}
			if p := nextInboxPrompt(t, target.inboxSession); p != "only macOS" || len(target.images) != 1 || target.images[0].Data != "cGlj" {
				t.Fatalf("next turn: %s, images: %+v", p, target.images)
			}
			// A replay after a lost response must refer to the chat, never to the review.
			if out := deliveryRequest(t, srv, req, "send_agent_message_response"); out["accepted"] != true || len(target.prompts) > 0 {
				t.Fatalf("replayed web message: %v", out)
			}
			target.event("started", "chat")
			target.event("completed", "chat")
			if len(deliveries) != 1 || <-deliveries != "10/0: Report" {
				t.Fatal("missing web chat reply or stale review delivery")
			}
		})
	}
}
