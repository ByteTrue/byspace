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
	"github.com/ByteTrue/byspace/internal/store"
)

type reviewChatSession struct {
	*inboxSession
	active     atomic.Bool
	steered    atomic.Bool
	terminal   string
	images     []sdk.ImageContent
	rejectChat func()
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
	if text == "reject this chat" && s.rejectChat != nil {
		s.rejectChat()
		return fmt.Errorf("chat rejected")
	}
	s.images = images
	return s.inboxSession.Prompt(ctx, text, images)
}

func startChatReview(t *testing.T, terminal string) (*Server, *reviewChatSession, string, <-chan string) {
	t.Helper()
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	srv := newTestServer(t, home)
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

// A Telegram prompt has been accepted but the provider has not emitted its
// started event yet. Mail arriving in that gap must remain pending for the
// chat's terminal event, not become an interrupted review without a prompt.
func TestChiefReviewTelegramBeforeProviderStart(t *testing.T) {
	srv, target, id, deliveries := startChatReview(t, "completed")
	srv.chief.handleTelegramPrompt(&fakeChiefCommandPlatform{}, &chief.TelegramMessage{
		SessionKey: chief.MakeTelegramSessionKey(42, 7), ReplyCtx: chief.TelegramReplyContext{ChatID: 42, ThreadID: 7}, Content: "only macOS",
	})
	if got := nextInboxPrompt(t, target.inboxSession); got != "only macOS" {
		t.Fatalf("chat: %s", got)
	}
	inboxWorker(t, srv, id, "second")
	deliverDuringChatStartup(t, srv, id)
	items := inboxList(t, srv)
	if len(items) != 2 || items[1]["turnId"] != "other-result" || items[1]["state"] != "pending" {
		t.Fatalf("expected second delegation pending during chat startup: %v", items)
	}
	target.event("started", "chat")
	target.event("completed", "chat")
	if len(deliveries) != 1 || <-deliveries != "42/7: Report" {
		t.Fatal("missing chat reply")
	}
	if p := nextInboxPrompt(t, target.inboxSession); !strings.Contains(p, "other-result") {
		t.Fatalf("missing later mail: %s", p)
	}
	target.event("completed", "second-review")
}

// Queue the completion without scheduling a competing drain. Run the inbox
// consumer synchronously while the provider is still withholding its start event.
func deliverDuringChatStartup(t *testing.T, srv *Server, id string) {
	t.Helper()
	added, err := srv.Store().ReceiveChiefInbox(store.ChiefInboxEvent{ChiefID: id, AgentID: "second", Kind: "completed", TurnID: "other-result"}, "")
	if err != nil || !added {
		t.Fatalf("queue second result: %v %v", added, err)
	}
	srv.chief.processInbox(id)
}

// Pi reports idle during a manual compaction but rejects new prompts until it returns.
type compactingInboxSession struct {
	*inboxSession
	compact func() error
	busy    atomic.Bool
}

func (s *compactingInboxSession) Compact(context.Context, string) error {
	s.busy.Store(true)
	defer s.busy.Store(false)
	return s.compact()
}

func (s *compactingInboxSession) Prompt(ctx context.Context, prompt string, images []sdk.ImageContent) error {
	if s.busy.Load() {
		return fmt.Errorf("cannot prompt during compaction")
	}
	return s.inboxSession.Prompt(ctx, prompt, images)
}

func (s *reviewChatSession) Compact(context.Context, string) error {
	return fmt.Errorf("unexpected native compaction during review")
}

func TestChiefReviewSurvivesTelegramCompactRequest(t *testing.T) {
	srv, target, _, deliveries := startChatReview(t, "canceled")
	platform := &fakeChiefCommandPlatform{}
	srv.chief.handleTelegramCommand(platform, &chief.TelegramMessage{SessionKey: chief.MakeTelegramSessionKey(42, 7)}, "/compact")
	if items := inboxList(t, srv); len(items) != 1 || items[0]["state"] != "processing" || items[0]["turnId"] != "build" {
		t.Fatalf("compaction displaced the active review: %v", items)
	}
	if !strings.Contains(platform.lastReply(), "稍后再试") {
		t.Fatalf("expected a busy reply, got %q", platform.lastReply())
	}
	target.active.Store(false)
	target.event("completed", "review")
	if len(deliveries) != 1 || <-deliveries != "10/0: Report" {
		t.Fatal("expected one delivery of the original review")
	}
	if items := inboxList(t, srv); len(items) != 0 {
		t.Fatalf("unsettled mail: %v", items)
	}
}

func TestChiefReviewWaitsForTelegramCompaction(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("rejected=%t", reject), func(t *testing.T) {
			home := t.TempDir()
			configureStubFactoryProvider(t, home, "pi", "")
			srv := newTestServer(t, home)
			main, err := srv.chief.EnsureMainAgent()
			if err != nil {
				t.Fatal(err)
			}
			target := &compactingInboxSession{}
			srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				session := &inboxSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), prompts: make(chan string, 2)}
				if cfg.Cwd == main.Cwd {
					target.inboxSession = session
					return target, nil
				}
				return session, nil
			}
			inboxWorker(t, srv, main.ID, "second")
			target.compact = func() error {
				deliverDuringChatStartup(t, srv, main.ID)
				if items := inboxList(t, srv); len(items) != 1 || items[0]["state"] != "pending" || items[0]["turnId"] != "other-result" {
					t.Fatalf("mail claimed during compaction: %v", items)
				}
				if reject {
					return fmt.Errorf("compact rejected")
				}
				return nil
			}
			platform := &fakeChiefCommandPlatform{}
			srv.chief.handleTelegramCommand(platform, &chief.TelegramMessage{SessionKey: chief.MakeTelegramSessionKey(42, 7)}, "/compact")
			if strings.Contains(platform.lastReply(), "compact rejected") != reject {
				t.Fatalf("unexpected compact reply: %q", platform.lastReply())
			}
			if prompt := nextInboxPrompt(t, target.inboxSession); !strings.Contains(prompt, "other-result") {
				t.Fatalf("missing resumed mail: %s", prompt)
			}
			target.event("completed", "resumed-review")
		})
	}
}

func TestChiefReviewTelegramRejectedBeforeStart(t *testing.T) {
	srv, target, id, _ := startChatReview(t, "completed")
	inboxWorker(t, srv, id, "second")
	target.rejectChat = func() { deliverDuringChatStartup(t, srv, id) }
	platform := &fakeChiefCommandPlatform{}
	srv.chief.handleTelegramPrompt(platform, &chief.TelegramMessage{SessionKey: chief.MakeTelegramSessionKey(42, 7), Content: "reject this chat"})
	if !strings.Contains(platform.lastReply(), "chat rejected") {
		t.Fatalf("missing failure: %s", platform.lastReply())
	}
	if prompt := nextInboxPrompt(t, target.inboxSession); !strings.Contains(prompt, "other-result") {
		t.Fatalf("lost pending mail: %s", prompt)
	}
	target.event("completed", "second-review")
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
