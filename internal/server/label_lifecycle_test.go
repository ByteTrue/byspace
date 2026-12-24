package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func registerLabelTestConnection(srv *Server, sink frameSink) {
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
}

func mustLabelSessionRaw(t *testing.T, message map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(message)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func labelSinkTracked(srv *Server, sink frameSink) bool {
	labels := &srv.workspaceLabels
	labels.mu.Lock()
	defer labels.mu.Unlock()
	_, ok := labels.sinks[sink]
	return ok
}

func labelTestFrameType(t *testing.T, text string) string {
	t.Helper()
	var envelope struct {
		Message struct {
			Type string `json:"type"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		t.Fatalf("decode label frame: %v", err)
	}
	return envelope.Message.Type
}

// labelGateSink can block the first label update until released or canceled, while still
// accepting the list response. It rejects overlapping writes like a real websocket sink.
type labelGateSink struct {
	mu            sync.Mutex
	active        int
	concurrent    bool
	frames        []string
	gateUpdates   bool
	updateStarted chan struct{}
	releaseUpdate chan struct{}
	startOnce     sync.Once
	releaseOnce   sync.Once
	notify        chan struct{}
	closed        chan struct{}
	closeOnce     sync.Once
}

func newLabelGateSink(gateUpdates bool) *labelGateSink {
	release := make(chan struct{})
	if !gateUpdates {
		close(release)
	}
	return &labelGateSink{
		gateUpdates:   gateUpdates,
		updateStarted: make(chan struct{}),
		releaseUpdate: release,
		notify:        make(chan struct{}, 1),
		closed:        make(chan struct{}),
	}
}

func (s *labelGateSink) SendText(ctx context.Context, text string) error {
	var envelope struct {
		Message struct {
			Type string `json:"type"`
		} `json:"message"`
	}
	labelFrame := json.Unmarshal([]byte(text), &envelope) == nil && strings.HasPrefix(envelope.Message.Type, "workspace.label.")
	if labelFrame {
		s.mu.Lock()
		s.active++
		if s.active > 1 {
			s.concurrent = true
		}
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.active--
			s.mu.Unlock()
		}()
	}
	if json.Unmarshal([]byte(text), &envelope) == nil && envelope.Message.Type == "workspace.label.update" {
		if s.gateUpdates {
			s.startOnce.Do(func() { close(s.updateStarted) })
			select {
			case <-s.releaseUpdate:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	s.mu.Lock()
	s.frames = append(s.frames, text)
	s.mu.Unlock()
	if envelope.Message.Type == "workspace.label.update" {
		select {
		case s.notify <- struct{}{}:
		default:
		}
	}
	return nil
}

func (s *labelGateSink) SendBinary(context.Context, []byte) error { return nil }

func (s *labelGateSink) Close(websocket.StatusCode, string) error {
	s.closeOnce.Do(func() { close(s.closed) })
	return nil
}

func (s *labelGateSink) updateCount(t *testing.T) int {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for _, text := range s.frames {
		if labelTestFrameType(t, text) == "workspace.label.update" {
			count++
		}
	}
	return count
}

func (s *labelGateSink) release() {
	s.releaseOnce.Do(func() {
		select {
		case <-s.releaseUpdate:
		default:
			close(s.releaseUpdate)
		}
	})
}

// labelCtxSink blocks the first update until the write context cancels and reports that context.
type labelCtxSink struct {
	started     chan context.Context
	returned    chan error
	release     chan struct{}
	releaseOnce sync.Once
}

func newLabelCtxSink() *labelCtxSink {
	return &labelCtxSink{
		started:  make(chan context.Context, 1),
		returned: make(chan error, 1),
		release:  make(chan struct{}),
	}
}

func (s *labelCtxSink) SendText(ctx context.Context, text string) error {
	var envelope struct {
		Message struct {
			Type string `json:"type"`
		} `json:"message"`
	}
	_ = json.Unmarshal([]byte(text), &envelope)
	if envelope.Message.Type != "workspace.label.update" {
		return nil
	}
	select {
	case s.started <- ctx:
	default:
	}
	select {
	case <-ctx.Done():
		s.returned <- ctx.Err()
		return ctx.Err()
	case <-s.release:
		s.returned <- nil
		return nil
	}
}

func (s *labelCtxSink) SendBinary(context.Context, []byte) error { return nil }
func (s *labelCtxSink) Close(websocket.StatusCode, string) error { return nil }

func (s *labelCtxSink) unblock() {
	s.releaseOnce.Do(func() { close(s.release) })
}

func TestLabelDisconnectReleasesSinkState(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	sink := &recordingSink{}
	registerLabelTestConnection(srv, sink)
	srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("list", nil)))
	if !labelSinkTracked(srv, sink) {
		t.Fatal("subscribed label sink is not tracked")
	}
	if got := srv.labelSubscriberCount(); got != 1 {
		t.Fatalf("subscriber count = %d, want 1", got)
	}
	srv.cleanupConnection(sink)
	if labelSinkTracked(srv, sink) {
		t.Fatal("disconnected label sink kept delivery state")
	}
	if got := srv.labelSubscriberCount(); got != 0 {
		t.Fatalf("subscriber count after cleanup = %d, want 0", got)
	}
}

func TestSlowLabelSinkDoesNotBlockOtherSubscribersOrMutation(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	slow := newLabelGateSink(true)
	fast := newLabelGateSink(false)
	writer := &recordingSink{}
	registerLabelTestConnection(srv, slow)
	registerLabelTestConnection(srv, fast)
	registerLabelTestConnection(srv, writer)
	defer slow.release()
	srv.handleSessionMessage(ctx, slow, mustLabelSessionRaw(t, labelListRequest("slow-list", nil)))
	srv.handleSessionMessage(ctx, fast, mustLabelSessionRaw(t, labelListRequest("fast-list", nil)))

	assignRaw := mustLabelSessionRaw(t, map[string]any{
		"type": "workspace.label.assignment.set.request", "requestId": "assign",
		"workspaceId": workspace.WorkspaceID, "assigned": true,
		"label": map[string]any{"name": "A", "color": "red"},
	})
	mutationDone := make(chan struct{})
	go func() {
		defer close(mutationDone)
		srv.handleSessionMessage(ctx, writer, assignRaw)
	}()
	select {
	case <-slow.updateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber never received the update write")
	}
	select {
	case <-mutationDone:
	case <-time.After(3 * time.Second):
		slow.release()
		<-mutationDone
		t.Fatal("label mutation blocked on the slow subscriber")
	}
	select {
	case <-fast.notify:
	case <-time.After(3 * time.Second):
		t.Fatal("fast subscriber did not receive the update while the slow sink was blocked")
	}
	slow.mu.Lock()
	concurrent := slow.concurrent
	slow.mu.Unlock()
	if concurrent {
		t.Fatal("label frames wrote to the same sink concurrently")
	}
}

func TestLabelQueueOverflowClosesSlowSinkInsteadOfSilentlyDropping(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	slow := newLabelGateSink(true)
	fast := newLabelGateSink(false)
	writer := &recordingSink{}
	registerLabelTestConnection(srv, slow)
	registerLabelTestConnection(srv, fast)
	registerLabelTestConnection(srv, writer)
	defer slow.release()
	srv.handleSessionMessage(ctx, slow, mustLabelSessionRaw(t, labelListRequest("slow-list", nil)))
	srv.handleSessionMessage(ctx, fast, mustLabelSessionRaw(t, labelListRequest("fast-list", nil)))

	floodDone := make(chan error, 1)
	go func() {
		srv.handleSessionMessage(ctx, writer, mustLabelSessionRawNoT(map[string]any{
			"type": "workspace.label.assignment.set.request", "requestId": "seed",
			"workspaceId": workspace.WorkspaceID, "assigned": true,
			"label": map[string]any{"name": "Seed", "color": "red"},
		}))
		select {
		case <-fast.notify:
		case <-ctx.Done():
			floodDone <- ctx.Err()
			return
		}
		for i := 0; i < workspaceLabelQueueLimit+2; i++ {
			color := "sky"
			if i%2 == 1 {
				color = "red"
			}
			message := map[string]any{
				"type": "workspace.label.update.request", "requestId": "flood",
				"name": "Seed", "color": color,
			}
			srv.handleSessionMessage(ctx, writer, mustLabelSessionRawNoT(message))
			select {
			case <-fast.notify:
			case <-ctx.Done():
				floodDone <- ctx.Err()
				return
			}
		}
		floodDone <- nil
	}()

	select {
	case <-slow.updateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("slow subscriber never received the first update")
	}
	select {
	case err := <-floodDone:
		if err != nil {
			t.Fatalf("flood did not complete: %v", err)
		}
	case <-time.After(10 * time.Second):
		slow.release()
		<-floodDone
		t.Fatal("label mutations blocked while one sink was slow")
	}
	select {
	case <-slow.closed:
	case <-time.After(3 * time.Second):
		slow.release()
		t.Fatal("overflowed slow sink was not closed")
	}
	if labelSinkTracked(srv, slow) {
		t.Fatal("overflowed sink kept delivery state")
	}
	if !labelSinkTracked(srv, fast) {
		t.Fatal("fast sink was detached by the slow sink's overflow")
	}
	if got := fast.updateCount(t); got != workspaceLabelQueueLimit+3 {
		t.Fatalf("fast subscriber updates = %d, want %d", got, workspaceLabelQueueLimit+3)
	}
}

func mustLabelSessionRawNoT(message map[string]any) json.RawMessage {
	raw, _ := json.Marshal(message)
	return raw
}

func TestLabelDisconnectCancelsQueuedWriteContext(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	sink := newLabelCtxSink()
	writer := &recordingSink{}
	registerLabelTestConnection(srv, sink)
	registerLabelTestConnection(srv, writer)
	defer sink.unblock()
	srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("list", nil)))
	assignRaw := mustLabelSessionRaw(t, map[string]any{
		"type": "workspace.label.assignment.set.request", "requestId": "assign",
		"workspaceId": workspace.WorkspaceID, "assigned": true,
		"label": map[string]any{"name": "A", "color": "red"},
	})
	mutationDone := make(chan struct{})
	go func() {
		defer close(mutationDone)
		srv.handleSessionMessage(ctx, writer, assignRaw)
	}()
	var writeCtx context.Context
	select {
	case writeCtx = <-sink.started:
	case <-time.After(3 * time.Second):
		t.Fatal("label update write did not start")
	}
	srv.cleanupConnection(sink)
	select {
	case err := <-sink.returned:
		if err == nil {
			t.Fatal("label update write returned success after disconnect")
		}
	case <-time.After(3 * time.Second):
		sink.unblock()
		<-sink.returned
		t.Fatal("disconnect did not cancel the blocked label update write")
	}
	if writeCtx.Err() == nil {
		t.Fatal("label update write used a context that disconnect cannot cancel")
	}
	select {
	case <-mutationDone:
	case <-time.After(3 * time.Second):
		t.Fatal("mutation handler did not finish after disconnect")
	}
}

func TestLabelWriterJoinedOnServerClose(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = srv.Close()
		}
	}()
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	sink := newLabelCtxSink()
	writer := &recordingSink{}
	registerLabelTestConnection(srv, sink)
	registerLabelTestConnection(srv, writer)
	defer sink.unblock()
	srv.handleSessionMessage(context.Background(), sink, mustLabelSessionRaw(t, labelListRequest("list", nil)))
	assignRaw := mustLabelSessionRaw(t, map[string]any{
		"type": "workspace.label.assignment.set.request", "requestId": "assign",
		"workspaceId": workspace.WorkspaceID, "assigned": true,
		"label": map[string]any{"name": "A", "color": "red"},
	})
	mutationDone := make(chan struct{})
	go func() {
		defer close(mutationDone)
		srv.handleSessionMessage(context.Background(), writer, assignRaw)
	}()
	select {
	case <-sink.started:
	case <-time.After(3 * time.Second):
		t.Fatal("label update write did not start")
	}
	closeDone := make(chan error, 1)
	go func() { closeDone <- srv.Close() }()
	select {
	case err := <-closeDone:
		closed = true
		if err != nil {
			t.Fatalf("Server.Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		sink.unblock()
		<-closeDone
		closed = true
		t.Fatal("Server.Close did not cancel the blocked label writer")
	}
	select {
	case err := <-sink.returned:
		if err == nil {
			t.Fatal("blocked label write was released without cancellation")
		}
	case <-time.After(3 * time.Second):
		sink.unblock()
		<-sink.returned
		t.Fatal("Server.Close returned before the label writer exited")
	}
	select {
	case <-mutationDone:
	case <-time.After(3 * time.Second):
		t.Fatal("mutation handler did not finish during shutdown")
	}
}

func TestWorkspaceLabelSubscribesRejectsBooleanCompatibility(t *testing.T) {
	for _, raw := range []string{"true", "false", `"true"`, "null", "", "{}", `{"subscriptionId":""}`} {
		if workspaceLabelSubscribes(json.RawMessage(raw)) {
			t.Fatalf("workspaceLabelSubscribes(%q) = true, want false", raw)
		}
	}
	if !workspaceLabelSubscribes(json.RawMessage(`{"subscriptionId":"labels-test"}`)) {
		t.Fatal("canonical subscribe object was rejected")
	}
}
