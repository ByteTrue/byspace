package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// Drive the provider boundary synchronously, including redelivery of a terminal event.
type inboxSession struct {
	providers.ManagedSession
	emit        func(map[string]any)
	prompts     chan string
	permission  atomic.Pointer[map[string]any]
	onFinalText func()
	onTimeout   func() string
}

func (s *inboxSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{}, nil
}
func (s *inboxSession) OnEvent(fn func(map[string]any)) func() { s.emit = fn; return func() {} }
func (s *inboxSession) Prompt(_ context.Context, text string, _ []sdk.ImageContent) error {
	s.prompts <- text
	return nil
}
func (s *inboxSession) event(kind, turn string) {
	s.emit(map[string]any{"type": "byspace_turn_" + kind, "turnId": turn})
}

func inboxFixture(t *testing.T) (*Server, *inboxSession, *inboxSession, string) {
	t.Helper()
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	return inboxSessions(t, newTestServer(t, home))
}
func inboxSessions(t *testing.T, srv *Server) (*Server, *inboxSession, *inboxSession, string) {
	t.Helper()
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		return &inboxSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cfg.Cwd}), prompts: make(chan string, 10)}, nil
	}
	chief, err := srv.ensureAgentLoaded(main.ID)
	if err != nil {
		t.Fatal(err)
	}
	child := inboxWorker(t, srv, main.ID, "worker")
	return srv, chief.session.(*inboxSession), child, main.ID
}
func inboxWorker(t *testing.T, srv *Server, parent, id string) *inboxSession {
	t.Helper()
	return inboxWorkerWithDestination(t, srv, parent, id, new("telegram:10"))
}
func inboxWorkerWithDestination(t *testing.T, srv *Server, parent, id string, destination *string) *inboxSession {
	t.Helper()
	rec := store.AgentRecord{ID: id, Cwd: t.TempDir(), Provider: "pi", ParentAgentID: &parent, LastStatus: "idle", ChiefReviewKey: destination}
	if err := srv.Store().UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	mp, err := srv.ensureAgentLoaded(id)
	if err != nil {
		t.Fatal(err)
	}
	return mp.session.(*inboxSession)
}
func inboxList(t *testing.T, srv *Server) []map[string]any {
	t.Helper()
	sink := &recordingSink{}
	srv.handleSessionMessage(context.Background(), sink, json.RawMessage(`{"type":"chief.inbox.list.request","requestId":"mail"}`))
	resp := lastSessionPayload[struct {
		Items     []map[string]any
		RequestID string
		Error     *string
	}](t, sink, "chief.inbox.list.response")
	if resp.Error != nil || resp.RequestID != "mail" || resp.Items == nil {
		t.Fatalf("inbox response: %+v", resp)
	}
	return resp.Items
}
func nextInboxPrompt(t *testing.T, s *inboxSession) string {
	t.Helper()
	select {
	case p := <-s.prompts:
		return p
	case <-time.After(3 * time.Second):
		if s.onTimeout != nil {
			t.Log(s.onTimeout())
		}
		t.Fatal("no inbox turn")
	}
	return ""
}
func TestChiefInboxResumesWithUndeliveredDraft(t *testing.T) {
	srv, target, worker, _ := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	worker.event("completed", "original")
	nextInboxPrompt(t, target)
	target.event("started", "review")
	worker.event("completed", "repair")
	target.event("completed", "review")
	prompt := nextInboxPrompt(t, target)
	if len(deliveries) != 0 || !strings.Contains(prompt, `"priorDraftWithheld":true`) || !strings.Contains(prompt, "repair") {
		t.Fatalf("expected no stale delivery and a fresh review with receipt evidence: %s", prompt)
	}
	target.event("completed", "final")
	if len(deliveries) != 1 || len(inboxList(t, srv)) != 0 {
		t.Fatal("expected one publication and no pending mail")
	}
}

func TestChiefInboxHandlesNextBatchSeparately(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	chief.event("started", "chat")
	worker.event("completed", "build")
	chief.event("completed", "chat")
	if p := nextInboxPrompt(t, chief); !strings.Contains(p, "worker") || !strings.Contains(p, "build") {
		t.Fatalf("wrong source: %s", p)
	}
	chief.event("started", "review")
	worker.event("completed", "correction")
	if items := inboxList(t, srv); len(items) != 2 || items[0]["state"] != "processing" || items[1]["state"] != "pending" {
		t.Fatalf("during review: %v", items)
	}
	chief.event("completed", "review")
	if p := nextInboxPrompt(t, chief); !strings.Contains(p, "correction") || strings.Contains(p, "build") {
		t.Fatalf("wrong source: %s", p)
	}
	chief.event("completed", "review2")
	worker.event("completed", "build")
	if items := inboxList(t, srv); len(items) != 0 {
		t.Fatalf("duplicate mail: %v", items)
	}
	if len(chief.prompts) > 0 {
		t.Fatal("unexpected extra prompt")
	}
}

func (s *inboxSession) PendingPermissions() []map[string]any {
	if id := s.permission.Load(); id != nil {
		return []map[string]any{*id}
	}
	return nil
}
func (s *inboxSession) request(id string) {
	card := map[string]any{"id": id, "kind": "approval"}
	s.permission.Store(&card)
	s.emit(map[string]any{"type": "permission_requested", "request": card})
}
func (s *inboxSession) RespondToPermission(id string, _ map[string]any) error {
	s.permission.Store(nil)
	return nil
}
func denyInboxRequest(t *testing.T, s *Server, handle string) {
	t.Helper()
	caller := permissionCaller{current: func(store.AgentRecord) bool { return true }}
	if err := s.commands().respondPermission(t.Context(), "worker", handle, map[string]any{"behavior": "deny"}, caller); err != nil {
		t.Fatal(err)
	}
}
func TestChiefInboxRechecksRequestsAndAssociations(t *testing.T) {
	srv, chief, worker, parent := inboxFixture(t)
	second := inboxWorker(t, srv, parent, "second")
	detached := inboxWorker(t, srv, parent, "detached")
	chief.event("started", "chat")
	worker.event("started", "build")
	worker.request("ask-1")
	askHandle := permissionTestHandle(srv, "worker", "ask-1")
	detached.event("completed", "old")
	if items := inboxList(t, srv); len(items) != 2 || items[0]["requestId"] != permissionTestHandle(srv, "worker", "ask-1") || items[0]["turnId"] != "build" {
		t.Fatalf("pending: %v", items)
	}
	denyInboxRequest(t, srv, permissionTestHandle(srv, "worker", "ask-1"))
	srv.handleSessionMessage(context.Background(), &recordingSink{}, json.RawMessage(`{"type":"agent.detach.request","agentId":"detached","requestId":"unlink"}`))
	second.event("failed", "macos")
	if items := inboxList(t, srv); len(items) != 1 || items[0]["agentId"] != "second" {
		t.Fatalf("stale: %v", items)
	}
	chief.event("completed", "chat")
	if p := nextInboxPrompt(t, chief); strings.Contains(p, askHandle) || strings.Contains(p, `"agentId":"detached"`) || !strings.Contains(p, "macos") {
		t.Fatalf("wrong source: %s", p)
	}
	chief.event("completed", "review")
}

func TestChiefInboxPiRestartWithHeartbeatDisabled(t *testing.T) {
	received := make(chan string, 4)
	srv := newHeartbeatPi(t, func(_, last string) string { received <- last; return "INBOX_OK" })
	if err := os.WriteFile(filepath.Join(srv.chief.workspaceDir(), "HEARTBEAT.md"), []byte("## Active Tasks\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := srv.Store().LoadDaemonConfig()
	cfg["chief"].(map[string]any)["heartbeat"] = map[string]any{"enabled": false}
	if _, err := srv.Store().SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	_, chief, worker, mainID := inboxSessions(t, srv)
	chief.event("started", "chat")
	worker.event("completed", "build")
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(isolatedServerOptions(t, Options{HomeDir: srv.HomeDir(), Version: "test", PiCommand: "node"}))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	select {
	case prompt := <-received:
		if !strings.Contains(prompt, "build") {
			t.Fatalf("wrong recovery prompt: %s", prompt)
		}
	case <-time.After(45 * time.Second):
		t.Fatalf("pending after restart: %v", inboxList(t, reopened))
	}
	deadline := time.Now().Add(20 * time.Second)
	for len(inboxList(t, reopened)) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("unacknowledged inbox")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := reopened.chief.heartbeat.Trigger(); err != nil {
		t.Fatal(err)
	}
	if len(received) != 0 {
		t.Fatal("duplicate dispatch")
	}
	sink := &recordingSink{}
	reopened.handleFetchAgentTimeline(t.Context(), sink, request(t, map[string]any{"requestId": "quiet", "agentId": mainID}))
	entries, _ := responsePayload(t, sink)["entries"].([]any)
	for _, entry := range entries {
		item := entryItem(t, entry)
		if item["type"] == "user_message" || item["type"] == "assistant_message" {
			t.Errorf("internal inbox traffic shown as %s: %.60s", item["type"], item["text"])
		}
	}
}

func (s *inboxSession) message(id string) {
	s.emit(map[string]any{"type": "byspace_stream_timeline", "turnId": "build", "item": sdk.TimelineItem{Type: "user_message", MessageID: id, Text: "only macOS"}})
}
func TestChiefInboxChangesRetainOrderAcrossTurns(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	chief.event("started", "chat")
	worker.event("started", "build")
	worker.message("macos")
	worker.message("macos")
	worker.event("canceled", "build")
	worker.message("linux")
	worker.event("started", "")
	worker.event("completed", "")
	worker.event("completed", "")
	items := inboxList(t, srv)
	if len(items) != 4 || items[0]["messageId"] != "macos" || items[1]["kind"] != "canceled" || items[2]["messageId"] != "linux" || items[3]["turnId"] == "seq:2" {
		t.Fatalf("ordered changes: %v", items)
	}
}

func TestChiefInboxRuntimeTurnCounterCanRestart(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	worker.event("started", "turn_1")
	worker.event("completed", "turn_1")
	nextInboxPrompt(t, chief)
	chief.event("completed", "review")
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestServer(t, srv.HomeDir())
	reopened.startProviderSession = srv.startProviderSession
	main, err := reopened.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	target, err := reopened.ensureAgentLoaded(main.ID)
	if err != nil {
		t.Fatal(err)
	}
	target.session.(*inboxSession).event("started", "chat")
	source, err := reopened.ensureAgentLoaded("worker")
	if err != nil {
		t.Fatal(err)
	}
	next := source.session.(*inboxSession)
	next.event("completed", "turn_1") // redelivery before a new start
	if items := inboxList(t, reopened); len(items) != 0 {
		t.Fatalf("old turn replayed: %v", items)
	}
	next.event("started", "turn_1")
	next.event("completed", "turn_1")
	if items := inboxList(t, reopened); len(items) != 1 {
		t.Fatalf("fresh turn lost: %v", items)
	}
}

func (s *inboxSession) LastAssistantText() string {
	if s.onFinalText != nil {
		s.onFinalText()
	}
	return "Report"
}

// A worker can finish after the daemon has published idle but before Chief has
// consumed the previous turn's final text. That text cannot acknowledge new mail.
func TestChiefInboxWaitsForPreviousReply(t *testing.T) {
	srv, chief, worker, parent := inboxFixture(t)
	chief.event("started", "chat")
	var during []map[string]any
	chief.onFinalText = func() {
		worker.event("completed", "build")
		// Wait for the wake triggered by the worker to finish its admission check.
		waitForCondition(t, 2*time.Second, func() bool {
			during = inboxList(t, srv)
			srv.chief.inbox.mu.Lock()
			_, draining := srv.chief.inbox.draining[parent]
			srv.chief.inbox.mu.Unlock()
			return !draining || (len(during) == 1 && during[0]["state"] == "processing")
		}, "inbox admission")
	}
	chief.event("completed", "chat")
	chief.onFinalText = nil
	if len(during) != 1 || during[0]["state"] != "pending" {
		t.Fatalf("old reply took ownership of new mail: %v", during)
	}
	if p := nextInboxPrompt(t, chief); !strings.Contains(p, "build") {
		t.Fatal(p)
	}
	chief.event("completed", "review")
	if items := inboxList(t, srv); len(items) != 0 {
		t.Fatalf("mail still pending: %v", items)
	}
}
func TestChiefInboxLateAnswerSuppressesStaleDelivery(t *testing.T) {
	srv, chief, worker, parent := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	second := inboxWorker(t, srv, parent, "second")
	worker.event("started", "build")
	worker.request("question")
	if p := nextInboxPrompt(t, chief); !strings.Contains(p, permissionTestHandle(srv, "worker", "question")) {
		t.Fatal(p)
	}
	worker.message("correction")
	denyInboxRequest(t, srv, permissionTestHandle(srv, "worker", "question"))
	second.event("completed", "independent")
	chief.event("completed", "approval")
	if p := nextInboxPrompt(t, chief); !strings.Contains(p, "independent") || strings.Contains(p, `"messageId":"correction"`) {
		t.Fatalf("crossed delegations: %s", p)
	}
	chief.event("completed", "second-result")
	if len(deliveries) != 1 {
		t.Fatalf("got %d deliveries", len(deliveries))
	}
	if got := <-deliveries; got != "10/0: Report" {
		t.Fatalf("wrong destination %s", got)
	}
	if items := inboxList(t, srv); len(items) != 1 || items[0]["messageId"] != "correction" {
		t.Fatalf("late correction lost: %v", items)
	}
}

func TestChiefInboxResolvedPermissionInvalidatesMixedDraft(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	chief.event("started", "chat")
	worker.event("completed", "build")
	worker.request("approval")
	chief.event("completed", "chat")
	if p := nextInboxPrompt(t, chief); !strings.Contains(p, "build") || !strings.Contains(p, permissionTestHandle(srv, "worker", "approval")) {
		t.Fatalf("expected a mixed batch: %s", p)
	}
	chief.event("started", "review")
	denyInboxRequest(t, srv, permissionTestHandle(srv, "worker", "approval"))
	if items := inboxList(t, srv); len(items) != 1 || items[0]["turnId"] != "build" {
		t.Fatalf("answered request still active: %v", items)
	}
	chief.event("completed", "review")
	if len(deliveries) != 0 {
		t.Fatal("published a draft for an already resolved permission")
	}
	if items := inboxList(t, srv); len(items) != 1 || items[0]["state"] != "review" || items[0]["turnId"] != "build" {
		t.Fatalf("completion needs reconciliation: %v", items)
	}
}

func inboxAck(t *testing.T, srv *Server, batch string, wantSuccess bool) {
	t.Helper()
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "chief.inbox.ack.request", "requestId": "ack", "batchId": batch}))
	resp := lastSessionPayload[struct {
		RequestID, BatchID string
		Error              *string
	}](t, sink, "chief.inbox.ack.response")
	if resp.RequestID != "ack" || resp.BatchID != batch || (resp.Error == nil) != wantSuccess {
		t.Fatalf("ack %q: %+v", batch, resp)
	}
}

func TestChiefInboxCrashBeforePromptCanBeReconciled(t *testing.T) {
	srv, chief, worker, main := inboxFixture(t)
	chief.event("started", "busy")
	worker.message("correction")
	worker.event("completed", "build")
	// Leave the claim durable without submitting it to a provider.
	batch := "msg_0123456789abcdef"
	if items, err := srv.Store().ClaimChiefInbox(main, batch, srv.chief.inactiveInboxEvents); err != nil || len(items) != 2 {
		t.Fatalf("claim: %v, %v", items, err)
	}
	inboxAck(t, srv, batch, false)
	worker.message("later")
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestServer(t, srv.HomeDir())
	if items := inboxList(t, reopened); len(items) != 3 || items[0]["state"] != "review" || items[1]["batchId"] != batch || items[2]["state"] != "pending" {
		t.Fatalf("missing review or correction: %v", items)
	}
	inboxAck(t, reopened, "", false)
	inboxAck(t, reopened, "msg_0123", false)
	inboxAck(t, reopened, batch, true)
	inboxAck(t, reopened, batch, false)
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	again := newTestServer(t, srv.HomeDir())
	if items := inboxList(t, again); len(items) != 1 || items[0]["messageId"] != "later" {
		t.Fatalf("ack touched other mail: %v", items)
	}
}

func TestChiefInboxInterruptedDeliveryNeedsReview(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	worker.event("completed", "build")
	nextInboxPrompt(t, chief)
	chief.event("started", "verify")
	worker.message("new-scope")
	chief.event("completed", "verify")
	if len(deliveries) > 0 {
		t.Fatal("reported result before rechecking correction")
	}
	worker.event("completed", "fix")
	nextInboxPrompt(t, chief)
	chief.event("started", "second")
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestServer(t, srv.HomeDir())
	items := inboxList(t, reopened)
	if len(items) != 2 || items[0]["messageId"] != "new-scope" || items[1]["turnId"] != "fix" || items[0]["state"] != "review" || items[0]["batchId"] == nil || items[1]["batchId"] != items[0]["batchId"] {
		t.Fatalf("missing uncertain outcome: %v", items)
	}
}

type uncertainDelivery struct{ *chiefDelivery }

func (d *uncertainDelivery) Reply(ctx context.Context, rc chief.TelegramReplyContext, text string) error {
	_ = d.chiefDelivery.Reply(ctx, rc, text)
	return context.DeadlineExceeded
}
func TestChiefInboxRestartAfterUnconfirmedDelivery(t *testing.T) {
	srv, chiefSession, worker, _ := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	srv.chief.mu.Lock()
	srv.chief.telegram = &uncertainDelivery{srv.chief.telegram.(*chiefDelivery)}
	srv.chief.mu.Unlock()
	worker.event("completed", "test")
	nextInboxPrompt(t, chiefSession)
	chiefSession.event("started", "review")
	chiefSession.event("completed", "review")
	if len(deliveries) != 1 {
		t.Fatal("expected a single delivery")
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := newTestServer(t, srv.HomeDir())
	items := inboxList(t, reopened)
	if len(items) != 1 || items[0]["state"] != "review" || items[0]["delivery"] != "unknown" || items[0]["batchId"] == nil {
		t.Fatalf("missing delivery evidence: %v", items)
	}
	batch := items[0]["batchId"].(string)
	sink := &recordingSink{}
	reopened.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "agent.detach.request", "agentId": "worker", "requestId": "detach"}))
	if out := decodeLastSessionPayload(t, sink, "agent.detach.response"); out["accepted"] != true {
		t.Fatalf("detach: %v", out)
	}
	if got := inboxList(t, reopened); len(got) != 1 || got[0]["batchId"] != batch || got[0]["state"] != "review" {
		t.Fatalf("detach erased delivery evidence: %v", got)
	}
	inboxAck(t, reopened, batch, true)
	if got := inboxList(t, reopened); len(got) != 0 {
		t.Fatalf("ack left reconciled review: %v", got)
	}
}

func TestChiefInboxLongBacklogKeepsSourceAndOrder(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	chief.event("started", "chat")
	for i := 0; i < 70; i++ {
		worker.message(fmt.Sprintf("edit-%d", i))
	}
	worker.event("canceled", "build")
	items := inboxList(t, srv)
	if len(items) > 64 || len(items) < 2 || items[0]["earlier"] == nil || items[len(items)-2]["messageId"] != "edit-69" || items[len(items)-1]["kind"] != "canceled" {
		t.Fatalf("unbounded or lost latest change: %d items", len(items))
	}
}

func TestChiefInboxDirectMessageCannotStealInboxCompletion(t *testing.T) {
	srv, target, worker, id := inboxFixture(t)
	deliveries := observeChiefDelivery(t, srv)
	worker.event("completed", "build")
	nextInboxPrompt(t, target)
	target.event("started", "review")
	rec, err := srv.Store().GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	srv.chief.OnWebPromptSubmitted(*rec, "more context")
	target.event("completed", "review")
	if items := inboxList(t, srv); len(items) != 0 {
		t.Fatalf("lost the review receipt: %v", items)
	}
	if len(deliveries) != 1 {
		t.Fatalf("got %d deliveries", len(deliveries))
	}
}

func TestChiefInboxRestartAfterWorkerInterruption(t *testing.T) {
	srv, chief, worker, _ := inboxFixture(t)
	chief.event("started", "chat")
	worker.event("started", "build")
	worker.message("macos")
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	// Prevent an actual provider launch while inspecting the recovered work.
	reopened, err := New(isolatedServerOptions(t, Options{HomeDir: srv.HomeDir(), Version: "test", PiCommand: filepath.Join(t.TempDir(), "missing")}))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if items := inboxList(t, reopened); len(items) != 2 || items[0]["messageId"] != "macos" || items[1]["turnId"] != "build" || items[1]["kind"] != "interrupted" {
		t.Fatalf("missing interruption: %v", items)
	}
}

func TestChiefInboxExplicitAdoption(t *testing.T) {
	srv, chief, _, main := inboxFixture(t)
	worker := inboxWorker(t, srv, "original", "existing")
	chief.event("started", "chat")
	worker.event("completed", "unrelated")
	if items := inboxList(t, srv); len(items) != 0 {
		t.Fatalf("independent work leaked: %v", items)
	}
	sink := &recordingSink{}
	srv.bindSinkAgentIdentity(sink, main)
	srv.handleSessionMessage(context.Background(), sink, request(t, map[string]any{
		"type": "agent.update.request", "requestId": "follow", "agentId": "existing", "labels": map[string]string{"byspace.chief-follow-agent-id": main},
	}))
	if !lastSessionPayload[struct{ Accepted bool }](t, sink, "agent.update.response").Accepted {
		t.Fatal("adoption declined")
	}
	worker.event("started", "adopted")
	worker.event("completed", "adopted")
	worker.event("completed", "adopted")
	items := inboxList(t, srv)
	if len(items) != 1 || items[0]["agentId"] != "existing" || items[0]["chiefId"] != main {
		t.Fatalf("adopted: %v", items)
	}
	chief.event("completed", "chat")
	prompt := nextInboxPrompt(t, chief)
	var events []store.ChiefInboxEvent
	data := prompt[strings.LastIndexByte(prompt, '\n')+1:]
	if err := json.Unmarshal([]byte(data), &events); err != nil {
		t.Fatalf("invalid inbox references: %v: %s", err, data)
	}
	if len(events) != 1 || events[0].AgentID != "existing" || events[0].TurnID != "adopted" || events[0].ChiefID != main {
		t.Fatalf("expected only the post-adoption completion: %+v", events)
	}
	chief.event("completed", "review")
	rec, err := srv.Store().GetAgent("existing")
	if err != nil || rec.ParentAgentID == nil || *rec.ParentAgentID != "original" {
		t.Fatalf("parent changed: %+v, %v", rec, err)
	}
	chief.event("started", "chat-2")
	worker.event("completed", "before-detach")
	srv.handleSessionMessage(context.Background(), &recordingSink{}, json.RawMessage(`{"type":"agent.detach.request","agentId":"existing","requestId":"detach"}`))
	if items := inboxList(t, srv); len(items) != 0 {
		t.Fatalf("adoption survived Detach: %v", items)
	}
}

// A concurrent usage projection can land between the completed turn's durable
// write and its live record merge. Its terminal event still settles the inbox.
func TestChiefInboxSettlesAfterConcurrentCompletionProjection(t *testing.T) {
	shapes := []struct {
		name  string
		start func(*inboxSession, string)
		end   func(*inboxSession, string)
	}{
		{
			name:  "pi-turn-events",
			start: func(s *inboxSession, id string) { s.event("started", id) },
			end:   func(s *inboxSession, id string) { s.event("completed", id) },
		},
		{
			name: "native-turn-events",
			start: func(s *inboxSession, id string) {
				s.emit(map[string]any{"type": "turn_start", "turnId": id})
			},
			end: func(s *inboxSession, id string) {
				s.emit(map[string]any{"type": "agent_end", "turnId": id})
			},
		},
	}
	for _, shape := range shapes {
		t.Run(shape.name, func(t *testing.T) {
			srv, chief, _, mainID := inboxFixture(t)
			rec, err := srv.Store().GetAgent(mainID)
			if err != nil || rec == nil {
				t.Fatalf("read main chief: %+v, %v", rec, err)
			}
			rec.ProviderHistory = &store.ProviderHistory{}
			if err := srv.Store().UpsertAgent(*rec); err != nil {
				t.Fatal(err)
			}
			srv.mu.Lock()
			mp := srv.agents[mainID]
			if mp == nil {
				srv.mu.Unlock()
				t.Fatal("main chief runtime missing")
			}
			mp.replaceRecord(*rec)
			srv.mu.Unlock()

			gate := &turnCompletedRecordGate{entered: make(chan struct{}), release: make(chan struct{})}
			chief.AppendTimelineItem(sdk.TimelineItem{Type: "custom_message", CustomType: "gate", Content: "gated completion", Display: true, Details: gate})
			shape.start(chief, "chat")
			added, err := srv.Store().ReceiveChiefInbox(store.ChiefInboxEvent{ChiefID: mainID, AgentID: "worker", Kind: "completed", TurnID: "build"}, "")
			if err != nil || !added {
				t.Fatalf("queue worker completion: %v %v", added, err)
			}

			completed := make(chan struct{})
			go func() {
				shape.end(chief, "chat")
				close(completed)
			}()
			select {
			case <-gate.entered:
			case <-time.After(5 * time.Second):
				close(gate.release)
				<-completed
				t.Fatal("completion never reached its durable write")
			}
			// The same live projection publishAgentUsage applies, without re-entering
			// the store lock held by the gated durable write.
			srv.mu.Lock()
			mp.mutateRecord(func(rec *store.AgentRecord) { rec.Usage = &sdk.AgentUsage{InputTokens: 1} })
			srv.mu.Unlock()
			close(gate.release)
			select {
			case <-completed:
			case <-time.After(5 * time.Second):
				t.Fatal("completion did not finish")
			}

			if prompt := nextInboxPrompt(t, chief); !strings.Contains(prompt, "worker") || !strings.Contains(prompt, "build") {
				t.Fatalf("wrong source: %s", prompt)
			}
			shape.end(chief, "review")
		})
	}
}

func TestChiefInboxBusyRetainsOneResult(t *testing.T) {
	srv, chief, worker, parent := inboxFixture(t)
	chief.event("started", "chat")
	worker.event("started", "build")
	worker.event("completed", "build")
	worker.event("completed", "build")
	items := inboxList(t, srv)
	if len(items) != 1 || items[0]["chiefId"] != parent || items[0]["agentId"] != "worker" || items[0]["turnId"] != "build" || items[0]["kind"] != "completed" || items[0]["state"] != "pending" || items[0]["eventId"] == "" {
		t.Fatalf("busy Chief mail: %v", items)
	}
	if len(chief.prompts) != 0 {
		t.Fatal("busy Chief was prompted")
	}
}
