package server

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// labelRefreshGateSink lets a test hold one correlated list response in flight while later
// catalog mutations and another list request are processed on the same connection.
type labelRefreshGateSink struct {
	mu              sync.Mutex
	frames          []string
	notify          chan struct{}
	gateRequestID   string
	responseStarted chan struct{}
	releaseResponse chan struct{}
	gateOnce        sync.Once
	releaseOnce     sync.Once
}

func newLabelRefreshGateSink() *labelRefreshGateSink {
	return &labelRefreshGateSink{
		notify:          make(chan struct{}, 1),
		responseStarted: make(chan struct{}),
		releaseResponse: make(chan struct{}),
	}
}

func (s *labelRefreshGateSink) gateResponse(requestID string) {
	s.mu.Lock()
	s.gateRequestID = requestID
	s.mu.Unlock()
}

func (s *labelRefreshGateSink) SendText(_ context.Context, text string) error {
	var envelope struct {
		Message struct {
			Type    string `json:"type"`
			Payload struct {
				RequestID string `json:"requestId"`
			} `json:"payload"`
		} `json:"message"`
	}
	_ = json.Unmarshal([]byte(text), &envelope)
	s.mu.Lock()
	gate := s.gateRequestID
	s.mu.Unlock()
	if envelope.Message.Type == "workspace.label.list.response" &&
		envelope.Message.Payload.RequestID == gate && gate != "" {
		s.gateOnce.Do(func() { close(s.responseStarted) })
		<-s.releaseResponse
	}
	s.mu.Lock()
	s.frames = append(s.frames, text)
	s.mu.Unlock()
	select {
	case s.notify <- struct{}{}:
	default:
	}
	return nil
}

func (s *labelRefreshGateSink) SendBinary(context.Context, []byte) error { return nil }
func (s *labelRefreshGateSink) Close(websocket.StatusCode, string) error { return nil }

func (s *labelRefreshGateSink) release() {
	s.releaseOnce.Do(func() { close(s.releaseResponse) })
}

func (s *labelRefreshGateSink) snapshotFrames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.frames...)
}

type labelWireFrame struct {
	Type    string
	Payload map[string]any
}

func parseLabelWireFrame(t *testing.T, text string) labelWireFrame {
	t.Helper()
	var envelope struct {
		Type    string `json:"type"`
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		t.Fatalf("decode label frame: %v", err)
	}
	if envelope.Type != "session" {
		t.Fatalf("label frame envelope = %q, want session: %s", envelope.Type, text)
	}
	return labelWireFrame{Type: envelope.Message.Type, Payload: envelope.Message.Payload}
}

func waitForLabelFrame(t *testing.T, sink *labelRefreshGateSink, match func(labelWireFrame) bool) labelWireFrame {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, text := range sink.snapshotFrames() {
			frame := parseLabelWireFrame(t, text)
			if match(frame) {
				return frame
			}
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatal("timed out waiting for label frame")
		}
		select {
		case <-sink.notify:
		case <-time.After(remaining):
			t.Fatal("timed out waiting for label frame")
		}
	}
}

func waitForQueuedLabelResponse(t *testing.T, srv *Server, sink frameSink) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		labels := &srv.workspaceLabels
		labels.mu.Lock()
		queued := false
		if state := labels.sinks[sink]; state != nil {
			for _, item := range state.queue {
				if item.response {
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
			t.Fatal("list response was not queued while the earlier response was in flight")
		}
		time.Sleep(time.Millisecond)
	}
}

func waitForLabelDone(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func applyLabelUpdateFrameForTest(t *testing.T, replica *testLabelReplica, payload map[string]any) {
	t.Helper()
	generation, _ := payload["generation"].(string)
	seq, _ := payload["seq"].(float64)
	if replica.generation != generation || int(seq) != replica.afterSeq+1 {
		t.Fatalf("update cursor = %s/%d, replica cursor = %s/%d", generation, int(seq), replica.generation, replica.afterSeq)
	}
	kind, _ := payload["kind"].(string)
	if kind == "remove" {
		name, _ := payload["name"].(string)
		delete(replica.labels, testLabelKey(name))
	} else {
		if previous, _ := payload["previousName"].(string); previous != "" {
			delete(replica.labels, testLabelKey(previous))
		}
		label, _ := payload["label"].(map[string]any)
		name, _ := label["name"].(string)
		color, _ := label["color"].(string)
		replica.labels[testLabelKey(name)] = name + "\x00" + color
	}
	replica.afterSeq = int(seq)
}

func applyLabelWireFrameForTest(t *testing.T, replica *testLabelReplica, frame labelWireFrame) {
	t.Helper()
	switch frame.Type {
	case "workspace.label.list.response":
		replica.applyList(t, frame.Payload)
	case "workspace.label.update":
		applyLabelUpdateFrameForTest(t, replica, frame.Payload)
	default:
		t.Fatalf("unexpected label subscription frame %q: %+v", frame.Type, frame.Payload)
	}
}

func assertLabelReplicaMatchesCatalog(t *testing.T, srv *Server, replica *testLabelReplica) {
	t.Helper()
	catalog, err := srv.Store().LoadLabelCatalog()
	if err != nil {
		t.Fatal(err)
	}
	want := make(map[string]string, len(catalog.Labels))
	for _, label := range catalog.Labels {
		want[testLabelKey(label.Name)] = label.Name + "\x00" + label.Color
	}
	if !reflect.DeepEqual(replica.labels, want) {
		t.Fatalf("replica labels = %+v, want catalog %+v", replica.labels, want)
	}
	if replica.generation != catalog.Generation || replica.afterSeq != catalog.HeadSeq {
		t.Fatalf("replica cursor = %s/%d, want %s/%d", replica.generation, replica.afterSeq, catalog.Generation, catalog.HeadSeq)
	}
}

func labelRefreshMutations() []struct {
	name         string
	mutate       map[string]any
	responseType string
} {
	return []struct {
		name         string
		mutate       map[string]any
		responseType string
	}{
		{
			name: "rename",
			mutate: map[string]any{
				"type": "workspace.label.update.request", "requestId": "rename-b",
				"name": "B", "newName": "C",
			},
			responseType: "workspace.label.update.response",
		},
		{
			name: "delete",
			mutate: map[string]any{
				"type": "workspace.label.delete.request", "requestId": "delete-b", "name": "B",
			},
			responseType: "workspace.label.delete.response",
		},
	}
}

func TestLabelRefreshWithOverlappingResponsesDoesNotLeaveGhostLabel(t *testing.T) {
	for _, tc := range labelRefreshMutations() {
		t.Run(tc.name, func(t *testing.T) {
			srv := newLabelSyncTestServer(t, t.TempDir())
			_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			sink := newLabelRefreshGateSink()
			writer := &recordingSink{}
			registerLabelTestConnection(srv, sink)
			registerLabelTestConnection(srv, writer)
			defer sink.release()

			// Seed A at seq 1 and subscribe at that cursor.
			srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, map[string]any{
				"type":        "workspace.label.assignment.set.request",
				"requestId":   "seed-a",
				"workspaceId": workspace.WorkspaceID,
				"label":       map[string]any{"name": "A", "color": "red"},
				"assigned":    true,
			}))
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("subscribe", nil)))
			subscribed := waitForLabelFrame(t, sink, func(frame labelWireFrame) bool {
				return frame.Type == "workspace.label.list.response" && frame.Payload["requestId"] == "subscribe"
			})
			replica := newTestLabelReplica()
			applyLabelWireFrameForTest(t, replica, subscribed)
			generation := replica.generation

			// Create temporary B at seq 2 and let the existing subscription apply it.
			srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, map[string]any{
				"type":        "workspace.label.assignment.set.request",
				"requestId":   "create-b",
				"workspaceId": workspace.WorkspaceID,
				"label":       map[string]any{"name": "B", "color": "sky"},
				"assigned":    true,
			}))
			created := waitForLabelFrame(t, sink, func(frame labelWireFrame) bool {
				return frame.Type == "workspace.label.update" && frame.Payload["seq"] == float64(2)
			})
			applyLabelWireFrameForTest(t, replica, created)

			// Refresh at the seq 1 cursor, but hold its response in the writer.
			sink.gateResponse("refresh-0")
			refresh0Done := make(chan struct{})
			go func() {
				defer close(refresh0Done)
				srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("refresh-0", map[string]any{
					"generation": generation,
					"afterSeq":   1,
				})))
			}()
			waitForLabelDone(t, sink.responseStarted, "first refresh response")

			// Rename or delete B at seq 3. Its update queues behind the blocked response.
			srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, tc.mutate))
			waitForLabelUpdateQueued(t, srv, sink)

			// A second overlapping refresh with the same base cursor arrives before the first
			// response is written. The candidate drops the queued seq 3 update and computes a
			// compressed delta relative to seq 1.
			refresh1Done := make(chan struct{})
			go func() {
				defer close(refresh1Done)
				srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("refresh-1", map[string]any{
					"generation": generation,
					"afterSeq":   1,
				})))
			}()
			waitForQueuedLabelResponse(t, srv, sink)
			beforeRelease := len(sink.snapshotFrames())
			sink.release()
			waitForLabelDone(t, refresh0Done, "first refresh handler")
			waitForLabelDone(t, refresh1Done, "second refresh handler")

			frames := sink.snapshotFrames()
			if len(frames) <= beforeRelease {
				t.Fatalf("no responses were written after releasing the gate: %v", frames)
			}
			seenRefresh := map[string]bool{}
			for _, text := range frames[beforeRelease:] {
				frame := parseLabelWireFrame(t, text)
				if frame.Type == "workspace.label.list.response" {
					requestID, _ := frame.Payload["requestId"].(string)
					if requestID == "refresh-0" || requestID == "refresh-1" {
						seenRefresh[requestID] = true
					}
				}
				applyLabelWireFrameForTest(t, replica, frame)
			}
			if !seenRefresh["refresh-0"] || !seenRefresh["refresh-1"] {
				t.Fatalf("refresh responses = %v, want both refresh-0 and refresh-1", seenRefresh)
			}
			assertLabelReplicaMatchesCatalog(t, srv, replica)
		})
	}
}

func readLabelRefreshResponse(
	t *testing.T,
	ctx context.Context,
	conn *websocket.Conn,
	replica *testLabelReplica,
	requestID string,
) map[string]any {
	t.Helper()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			t.Fatalf("read refresh %s: %v", requestID, err)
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
		if envelope.Message.Type == "workspace.label.update" {
			applyLabelUpdateFrameForTest(t, replica, envelope.Message.Payload)
			continue
		}
		if envelope.Message.Type != "workspace.label.list.response" {
			continue
		}
		if envelope.Message.Payload["requestId"] == requestID {
			return envelope.Message.Payload
		}
	}
}

func TestLabelRefreshOnSubscribedSocketSnapshotsWhileFreshSocketReplays(t *testing.T) {
	for _, tc := range labelRefreshMutations() {
		t.Run(tc.name, func(t *testing.T) {
			srv := newLabelSyncTestServer(t, t.TempDir())
			_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			writer := openLabelSyncClient(t, ctx, srv, "label-refresh-writer-"+tc.name)
			subscriber := openLabelSyncClient(t, ctx, srv, "label-refresh-subscriber-"+tc.name)

			_ = sendLabelRequestAwait(t, ctx, writer, map[string]any{
				"type":        "workspace.label.assignment.set.request",
				"requestId":   "seed-a",
				"workspaceId": workspace.WorkspaceID,
				"label":       map[string]any{"name": "A", "color": "red"},
				"assigned":    true,
			}, "workspace.label.assignment.set.response")
			initial := sendLabelRequestAwait(t, ctx, subscriber, labelListRequest("subscribe", nil), "workspace.label.list.response")
			replica := newTestLabelReplica()
			replica.applyList(t, initial)
			generation := replica.generation

			_ = sendLabelRequestAwait(t, ctx, writer, map[string]any{
				"type":        "workspace.label.assignment.set.request",
				"requestId":   "create-b",
				"workspaceId": workspace.WorkspaceID,
				"label":       map[string]any{"name": "B", "color": "sky"},
				"assigned":    true,
			}, "workspace.label.assignment.set.response")
			update := readUntilSessionType(t, ctx, subscriber, "workspace.label.update", "")
			if update["seq"] != float64(2) {
				t.Fatalf("seq 2 update = %+v", update)
			}
			applyLabelUpdateFrameForTest(t, replica, update)

			_ = sendLabelRequestAwait(t, ctx, writer, tc.mutate, tc.responseType)

			sendSessionFrame(t, ctx, subscriber, labelListRequest("refresh", map[string]any{
				"generation": generation,
				"afterSeq":   1,
			}))
			refreshed := readLabelRefreshResponse(t, ctx, subscriber, replica, "refresh")
			_, refreshSync := labelListSyncPayload(t, refreshed)
			if refreshSync["mode"] != "snapshot" {
				t.Fatalf("same-connection refresh mode = %v, want snapshot: %+v", refreshSync["mode"], refreshed)
			}
			replica.applyList(t, refreshed)
			assertLabelReplicaMatchesCatalog(t, srv, replica)

			// A fresh connection has not received any label traffic for this subscription yet,
			// so its persisted cursor is still answered with a real incremental delta.
			fresh := openLabelSyncClient(t, ctx, srv, "label-refresh-fresh-"+tc.name)
			freshReplica := newTestLabelReplica()
			freshReplica.applyList(t, initial)
			replayed := sendLabelRequestAwait(t, ctx, fresh, labelListRequest("replay", map[string]any{
				"generation": generation,
				"afterSeq":   1,
			}), "workspace.label.list.response")
			_, replaySync := labelListSyncPayload(t, replayed)
			if replaySync["mode"] != "changes" {
				t.Fatalf("fresh connection replay mode = %v, want changes: %+v", replaySync["mode"], replayed)
			}
			freshReplica.applyList(t, replayed)
			assertLabelReplicaMatchesCatalog(t, srv, freshReplica)
		})
	}
}
