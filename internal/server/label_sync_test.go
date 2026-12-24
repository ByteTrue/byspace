package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func newLabelSyncTestServer(t *testing.T, home string) *Server {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

func openLabelSyncClient(t *testing.T, ctx context.Context, srv *Server, clientID string) *websocket.Conn {
	t.Helper()
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	return dialOpenSession(t, ctx, wsURL, clientID)
}

func sendLabelRequestAwait(t *testing.T, ctx context.Context, conn *websocket.Conn, message map[string]any, wantType string) map[string]any {
	t.Helper()
	requestID, _ := message["requestId"].(string)
	sendSessionFrame(t, ctx, conn, message)
	kind, payload := readSessionResponseForTestRequest(t, ctx, conn, requestID)
	if kind != wantType {
		t.Fatalf("%s response type = %s, want %s: %+v", message["type"], kind, wantType, payload)
	}
	return payload
}

func labelListSyncPayload(t *testing.T, payload map[string]any) ([]map[string]any, map[string]any) {
	t.Helper()
	rawLabels, ok := payload["labels"].([]any)
	if !ok {
		t.Fatalf("labels is not an array: %+v", payload)
	}
	labels := make([]map[string]any, 0, len(rawLabels))
	for _, raw := range rawLabels {
		label, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("label entry = %#v", raw)
		}
		labels = append(labels, label)
	}
	sync, ok := payload["sync"].(map[string]any)
	if !ok {
		t.Fatalf("sync is missing: %+v", payload)
	}
	return labels, sync
}

func labelListRequest(requestID string, sync map[string]any) map[string]any {
	message := map[string]any{
		"type":      "workspace.label.list.request",
		"requestId": requestID,
		"subscribe": map[string]any{"subscriptionId": "labels-" + requestID},
	}
	if sync != nil {
		message["sync"] = sync
	}
	return message
}

// labelCursorReplay opens a fresh connection with a persisted cursor, matching a client that
// reconnects after being offline. A connection that already owns a live stream gets a snapshot,
// because its replica may have advanced through updates while the request was in flight.
func labelCursorReplay(t *testing.T, ctx context.Context, srv *Server, clientID, requestID string, sync map[string]any) map[string]any {
	t.Helper()
	conn := openLabelSyncClient(t, ctx, srv, clientID)
	payload := sendLabelRequestAwait(t, ctx, conn, labelListRequest(requestID, sync), "workspace.label.list.response")
	if err := conn.Close(websocket.StatusNormalClosure, "caught up"); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestLabelListCursorReturnsChangesAndCompactsRemovals(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn := openLabelSyncClient(t, ctx, srv, "label-sync-cursor")

	initial := sendLabelRequestAwait(t, ctx, conn, labelListRequest("list0", nil), "workspace.label.list.response")
	labels, sync := labelListSyncPayload(t, initial)
	if sync["mode"] != "snapshot" || sync["headSeq"] != float64(0) || len(labels) != 0 || len(sync["removals"].([]any)) != 0 {
		t.Fatalf("initial list = %+v", initial)
	}
	generation, _ := sync["generation"].(string)
	if generation == "" {
		t.Fatalf("initial list has no generation: %+v", initial)
	}

	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-a",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "A", "color": "red"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")

	caughtUp := labelCursorReplay(t, ctx, srv, "label-sync-cursor-list1", "list1", map[string]any{
		"generation": generation,
		"afterSeq":   0,
	})
	labels, sync = labelListSyncPayload(t, caughtUp)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(1) || len(sync["removals"].([]any)) != 0 {
		t.Fatalf("catch-up list = %+v", caughtUp)
	}
	if len(labels) != 1 || labels[0]["name"] != "A" || labels[0]["color"] != "red" {
		t.Fatalf("catch-up labels = %+v", labels)
	}

	current := labelCursorReplay(t, ctx, srv, "label-sync-cursor-list2", "list2", map[string]any{
		"generation": generation,
		"afterSeq":   1,
	})
	labels, sync = labelListSyncPayload(t, current)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(1) || len(labels) != 0 || len(sync["removals"].([]any)) != 0 {
		t.Fatalf("current-cursor list = %+v", current)
	}

	// A rename cycle compacts to the unchanged label with no tombstones.
	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type": "workspace.label.update.request", "requestId": "rename-ab", "name": "A", "newName": "B",
	}, "workspace.label.update.response")
	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type": "workspace.label.update.request", "requestId": "rename-ba", "name": "B", "newName": "A",
	}, "workspace.label.update.response")
	cycle := labelCursorReplay(t, ctx, srv, "label-sync-cursor-list3", "list3", map[string]any{
		"generation": generation,
		"afterSeq":   1,
	})
	labels, sync = labelListSyncPayload(t, cycle)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(3) || len(labels) != 1 || labels[0]["name"] != "A" || len(sync["removals"].([]any)) != 0 {
		t.Fatalf("rename cycle list = %+v", cycle)
	}

	// A chained rename-delete leaves only the original label's tombstone.
	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type": "workspace.label.update.request", "requestId": "rename-bc", "name": "A", "newName": "B",
	}, "workspace.label.update.response")
	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type": "workspace.label.update.request", "requestId": "rename-cd", "name": "B", "newName": "C",
	}, "workspace.label.update.response")
	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type": "workspace.label.delete.request", "requestId": "delete-c", "name": "C",
	}, "workspace.label.delete.response")
	deleted := labelCursorReplay(t, ctx, srv, "label-sync-cursor-list4", "list4", map[string]any{
		"generation": generation,
		"afterSeq":   3,
	})
	labels, sync = labelListSyncPayload(t, deleted)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(6) || len(labels) != 0 {
		t.Fatalf("delete catch-up list = %+v", deleted)
	}
	removals, _ := sync["removals"].([]any)
	if len(removals) != 1 {
		t.Fatalf("delete catch-up removals = %+v", sync["removals"])
	}
	removal, _ := removals[0].(map[string]any)
	if removal["name"] != "A" || removal["seq"] != float64(4) {
		t.Fatalf("delete catch-up removal = %+v", removal)
	}
}

func TestLabelListFallsBackToSnapshotForIncompatibleOrExpiredCursor(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn := openLabelSyncClient(t, ctx, srv, "label-sync-fallback")

	initial := sendLabelRequestAwait(t, ctx, conn, labelListRequest("list0", nil), "workspace.label.list.response")
	_, initialSync := labelListSyncPayload(t, initial)
	generation := initialSync["generation"].(string)
	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-a",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "A", "color": "red"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")

	for _, tc := range []struct {
		name   string
		cursor map[string]any
	}{
		{name: "wrong generation", cursor: map[string]any{"generation": "previous-daemon", "afterSeq": 0}},
		{name: "ahead of head", cursor: map[string]any{"generation": generation, "afterSeq": 99}},
		{name: "negative", cursor: map[string]any{"generation": generation, "afterSeq": -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := sendLabelRequestAwait(t, ctx, conn, labelListRequest("list-"+strings.ReplaceAll(tc.name, " ", "-"), tc.cursor), "workspace.label.list.response")
			labels, sync := labelListSyncPayload(t, payload)
			if sync["mode"] != "snapshot" || sync["headSeq"] != float64(1) || len(sync["removals"].([]any)) != 0 {
				t.Fatalf("fallback list = %+v", payload)
			}
			if len(labels) != 1 || labels[0]["name"] != "A" || labels[0]["color"] != "red" {
				t.Fatalf("fallback labels = %+v", labels)
			}
		})
	}

	// A persisted head from before this daemon started has no retained journal, so a cursor
	// behind it cannot be answered incrementally.
	_ = os.Remove(filepath.Join(srv.HomeDir(), "projects", "labels.json"))
	if err := os.WriteFile(filepath.Join(srv.HomeDir(), "projects", "labels.json"), []byte(`{"generation":"persisted","headSeq":7,"labels":[{"name":"Persisted","color":"sky"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	expired := sendLabelRequestAwait(t, ctx, conn, labelListRequest("list-expired", map[string]any{
		"generation": "persisted",
		"afterSeq":   6,
	}), "workspace.label.list.response")
	labels, sync := labelListSyncPayload(t, expired)
	if sync["mode"] != "snapshot" || sync["headSeq"] != float64(7) || len(sync["removals"].([]any)) != 0 {
		t.Fatalf("expired list = %+v", expired)
	}
	if len(labels) != 1 || labels[0]["name"] != "Persisted" {
		t.Fatalf("expired labels = %+v", labels)
	}
}

func TestLabelListCursorAtPersistedHeadIsEmptyChanges(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "projects"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "projects", "labels.json"), []byte(`{"generation":"persisted","headSeq":7,"labels":[{"name":"Persisted","color":"sky"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	srv := newLabelSyncTestServer(t, home)
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	conn := openLabelSyncClient(t, ctx, srv, "label-sync-persisted-head")
	payload := sendLabelRequestAwait(t, ctx, conn, labelListRequest("list", map[string]any{
		"generation": "persisted",
		"afterSeq":   7,
	}), "workspace.label.list.response")
	labels, sync := labelListSyncPayload(t, payload)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(7) || len(labels) != 0 || len(sync["removals"].([]any)) != 0 {
		t.Fatalf("persisted head list = %+v", payload)
	}

	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-next",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "Next", "color": "red"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")
	next := labelCursorReplay(t, ctx, srv, "label-sync-persisted-next", "list-next", map[string]any{
		"generation": "persisted",
		"afterSeq":   7,
	})
	labels, sync = labelListSyncPayload(t, next)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(8) || len(labels) != 1 || labels[0]["name"] != "Next" {
		t.Fatalf("persisted head next change = %+v", next)
	}
}

func TestLabelListExpiresCursorBeyondRetainedJournal(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	conn := openLabelSyncClient(t, ctx, srv, "label-sync-journal-limit")
	initial := sendLabelRequestAwait(t, ctx, conn, labelListRequest("list0", nil), "workspace.label.list.response")
	_, sync := labelListSyncPayload(t, initial)
	generation := sync["generation"].(string)

	_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-a",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "A", "color": "red"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")
	for i := 0; i < workspaceLabelJournalLimit+1; i++ {
		color := "sky"
		if i%2 == 1 {
			color = "red"
		}
		_ = sendLabelRequestAwait(t, ctx, conn, map[string]any{
			"type": "workspace.label.update.request", "requestId": "recolor-" + strconv.Itoa(i),
			"name": "A", "color": color,
		}, "workspace.label.update.response")
	}
	headSeq := float64(workspaceLabelJournalLimit + 2)

	expired := labelCursorReplay(t, ctx, srv, "label-sync-journal-expired", "list-expired", map[string]any{
		"generation": generation,
		"afterSeq":   1,
	})
	expiredLabels, expiredSync := labelListSyncPayload(t, expired)
	if expiredSync["mode"] != "snapshot" || expiredSync["headSeq"] != headSeq || len(expiredLabels) != 1 || expiredLabels[0]["color"] != "sky" {
		t.Fatalf("expired journal list = %+v", expired)
	}

	caughtUp := labelCursorReplay(t, ctx, srv, "label-sync-journal-caught-up", "list-caught-up", map[string]any{
		"generation": generation,
		"afterSeq":   2,
	})
	caughtUpLabels, caughtUpSync := labelListSyncPayload(t, caughtUp)
	if caughtUpSync["mode"] != "changes" || caughtUpSync["headSeq"] != headSeq || len(caughtUpLabels) != 1 || caughtUpLabels[0]["color"] != "sky" {
		t.Fatalf("oldest valid journal list = %+v", caughtUp)
	}
}

func readSessionTypesUntilPong(t *testing.T, ctx context.Context, conn *websocket.Conn, requestID string) []string {
	t.Helper()
	sendSessionFrame(t, ctx, conn, map[string]any{"type": "ping", "requestId": requestID, "connectionSentAt": 1})
	var seen []string
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read waiting for pong %s: %v", requestID, err)
		}
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal(data, &envelope) != nil || envelope.Type != "session" {
			continue
		}
		seen = append(seen, envelope.Message.Type)
		if envelope.Message.Type == "pong" && envelope.Message.Payload["requestId"] == requestID {
			return seen
		}
	}
}

func assertNoLabelUpdateFrame(t *testing.T, seen []string, client string) {
	t.Helper()
	for _, msgType := range seen {
		if msgType == "workspace.label.update" {
			t.Fatalf("%s received label traffic before pong: %v", client, seen)
		}
	}
}

func TestLabelUpdatesReachOnlySubscribedSessions(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	subscriber := openLabelSyncClient(t, ctx, srv, "label-subscriber")
	idle := openLabelSyncClient(t, ctx, srv, "label-idle")
	snapshotOnly := openLabelSyncClient(t, ctx, srv, "label-snapshot-only")
	mutator := openLabelSyncClient(t, ctx, srv, "label-mutator")

	initial := sendLabelRequestAwait(t, ctx, subscriber, labelListRequest("sub0", nil), "workspace.label.list.response")
	_, sync := labelListSyncPayload(t, initial)
	generation := sync["generation"].(string)

	_ = sendLabelRequestAwait(t, ctx, snapshotOnly, map[string]any{
		"type": "workspace.label.list.request", "requestId": "snapshot-only",
	}, "workspace.label.list.response")

	_ = sendLabelRequestAwait(t, ctx, mutator, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-a",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "A", "color": "red"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")

	update := readUntilSessionType(t, ctx, subscriber, "workspace.label.update", "")
	if update["kind"] != "upsert" || update["seq"] != float64(1) || update["generation"] != generation {
		t.Fatalf("subscriber update = %+v", update)
	}

	for _, client := range []struct {
		name string
		conn *websocket.Conn
	}{
		{name: "idle", conn: idle},
		{name: "snapshotOnly", conn: snapshotOnly},
		{name: "mutator", conn: mutator},
	} {
		seen := readSessionTypesUntilPong(t, ctx, client.conn, "ping-"+client.name)
		assertNoLabelUpdateFrame(t, seen, client.name)
	}
}

// serialLabelSink rejects overlapping server writes, as a real websocket sink serializes them,
// and blocks the first list response so a mutation can be queued while it is in flight.
type serialLabelSink struct {
	mu              sync.Mutex
	active          int
	concurrent      bool
	frames          []string
	responseStarted chan struct{}
	releaseResponse chan struct{}
	once            sync.Once
}

func (s *serialLabelSink) SendText(_ context.Context, text string) error {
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

	var envelope struct {
		Message struct {
			Type string `json:"type"`
		} `json:"message"`
	}
	if json.Unmarshal([]byte(text), &envelope) == nil && envelope.Message.Type == "workspace.label.list.response" {
		s.once.Do(func() { close(s.responseStarted) })
		<-s.releaseResponse
	}
	s.mu.Lock()
	s.frames = append(s.frames, text)
	s.mu.Unlock()
	return nil
}

func (s *serialLabelSink) SendBinary(context.Context, []byte) error { return nil }
func (s *serialLabelSink) Close(websocket.StatusCode, string) error { return nil }

func (s *serialLabelSink) frameTypes(t *testing.T) []string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	types := make([]string, 0, len(s.frames))
	for _, text := range s.frames {
		var envelope struct {
			Message struct {
				Type string `json:"type"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(text), &envelope); err != nil {
			t.Fatalf("frame decode: %v", err)
		}
		types = append(types, envelope.Message.Type)
	}
	return types
}

func waitForLabelUpdateQueued(t *testing.T, srv *Server, sink frameSink) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		labels := &srv.workspaceLabels
		labels.mu.Lock()
		queued := false
		if state := labels.sinks[sink]; state != nil {
			for _, item := range state.queue {
				if !item.response {
					queued = true
					break
				}
			}
		}
		labels.mu.Unlock()
		if queued {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("label update was not queued while the subscription response was in flight")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestLabelSubscriptionFirstFramePrecedesQueuedUpdates(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	subscriber := &serialLabelSink{
		responseStarted: make(chan struct{}),
		releaseResponse: make(chan struct{}),
	}
	writer := &recordingSink{}
	srv.mu.Lock()
	srv.connections[subscriber] = true
	srv.connections[writer] = true
	srv.mu.Unlock()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	listRaw, _ := json.Marshal(labelListRequest("list", nil))
	listDone := make(chan struct{})
	go func() {
		defer close(listDone)
		srv.handleSessionMessage(ctx, subscriber, listRaw)
	}()
	<-subscriber.responseStarted

	assignRaw, _ := json.Marshal(map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "A", "color": "red"},
		"assigned":    true,
	})
	assignDone := make(chan struct{})
	go func() {
		defer close(assignDone)
		srv.handleSessionMessage(ctx, writer, assignRaw)
	}()
	waitForLabelUpdateQueued(t, srv, subscriber)
	close(subscriber.releaseResponse)
	<-listDone
	<-assignDone

	var labelFrames []string
	deadline := time.Now().Add(5 * time.Second)
	for {
		types := subscriber.frameTypes(t)
		labelFrames = labelFrames[:0]
		for _, msgType := range types {
			if strings.HasPrefix(msgType, "workspace.label.") {
				labelFrames = append(labelFrames, msgType)
			}
		}
		if len(labelFrames) >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("subscriber label frames = %v, want the list response followed by the queued update", labelFrames)
		}
		time.Sleep(time.Millisecond)
	}

	subscriber.mu.Lock()
	concurrent := subscriber.concurrent
	subscriber.mu.Unlock()
	if concurrent {
		t.Fatal("label update overlapped the subscription response write")
	}
	if len(labelFrames) != 2 || labelFrames[0] != "workspace.label.list.response" || labelFrames[1] != "workspace.label.update" {
		t.Fatalf("subscriber label frame order = %v, want [workspace.label.list.response workspace.label.update]", labelFrames)
	}
}

func TestLabelSubscriptionReconnectsWithSavedCursor(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	first := openLabelSyncClient(t, ctx, srv, "label-reconnect-first")
	mutator := openLabelSyncClient(t, ctx, srv, "label-reconnect-mutator")

	initial := sendLabelRequestAwait(t, ctx, first, labelListRequest("list0", nil), "workspace.label.list.response")
	_, sync := labelListSyncPayload(t, initial)
	generation := sync["generation"].(string)

	_ = sendLabelRequestAwait(t, ctx, mutator, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-a",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "A", "color": "red"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")
	caughtUp := labelCursorReplay(t, ctx, srv, "label-reconnect-replay", "list1", map[string]any{
		"generation": generation,
		"afterSeq":   0,
	})
	labels, sync := labelListSyncPayload(t, caughtUp)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(1) || len(labels) != 1 || labels[0]["name"] != "A" {
		t.Fatalf("pre-disconnect catch-up = %+v", caughtUp)
	}

	if err := first.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for srv.labelSubscriberCount() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("disconnected label subscriber was not released")
		}
		time.Sleep(time.Millisecond)
	}

	_ = sendLabelRequestAwait(t, ctx, mutator, map[string]any{
		"type": "workspace.label.delete.request", "requestId": "delete-a", "name": "A",
	}, "workspace.label.delete.response")

	reconnected := openLabelSyncClient(t, ctx, srv, "label-reconnect-second")
	catchUp := sendLabelRequestAwait(t, ctx, reconnected, labelListRequest("list2", map[string]any{
		"generation": generation,
		"afterSeq":   1,
	}), "workspace.label.list.response")
	labels, sync = labelListSyncPayload(t, catchUp)
	removals, _ := sync["removals"].([]any)
	if sync["mode"] != "changes" || sync["headSeq"] != float64(2) || len(labels) != 0 || len(removals) != 1 {
		t.Fatalf("reconnect catch-up = %+v", catchUp)
	}
	removal, _ := removals[0].(map[string]any)
	if removal["name"] != "A" || removal["seq"] != float64(2) {
		t.Fatalf("reconnect removal = %+v", removal)
	}

	_ = sendLabelRequestAwait(t, ctx, mutator, map[string]any{
		"type":        "workspace.label.assignment.set.request",
		"requestId":   "assign-c",
		"workspaceId": workspace.WorkspaceID,
		"label":       map[string]any{"name": "C", "color": "sky"},
		"assigned":    true,
	}, "workspace.label.assignment.set.response")
	live := readUntilSessionType(t, ctx, reconnected, "workspace.label.update", "")
	if live["kind"] != "upsert" || live["seq"] != float64(3) || live["generation"] != generation {
		t.Fatalf("reconnected live update = %+v", live)
	}
}
