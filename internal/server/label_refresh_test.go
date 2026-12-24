package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/store"
)

// labelRefreshGateSink lets a test hold one correlated list response in flight while later
// catalog mutations and list requests are processed on the same connection.
type labelRefreshGateSink struct {
	mu              sync.Mutex
	frames          []string
	gateRequestID   string
	responseStarted chan struct{}
	releaseResponse chan struct{}
	gateOnce        sync.Once
	releaseOnce     sync.Once
}

func newLabelRefreshGateSink() *labelRefreshGateSink {
	return &labelRefreshGateSink{
		responseStarted: make(chan struct{}),
		releaseResponse: make(chan struct{}),
	}
}

func (s *labelRefreshGateSink) gateResponse(requestID string) {
	s.mu.Lock()
	s.gateRequestID = requestID
	s.mu.Unlock()
}

func (s *labelRefreshGateSink) SendText(ctx context.Context, text string) error {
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
		select {
		case <-s.releaseResponse:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s.mu.Lock()
	s.frames = append(s.frames, text)
	s.mu.Unlock()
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

func labelFrameSummary(t *testing.T, text string) string {
	t.Helper()
	frame := parseLabelWireFrame(t, text)
	requestID, _ := frame.Payload["requestId"].(string)
	if requestID != "" {
		return frame.Type + "(" + requestID + ")"
	}
	return frame.Type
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

func seedUnassignedLabel(t *testing.T, srv *Server, workspaceID, name, color string) {
	t.Helper()
	label := store.LabelDefinition{Name: name, Color: color}
	if _, err := srv.Store().SetWorkspaceLabelAssignment(workspaceID, label, true); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Store().SetWorkspaceLabelAssignment(workspaceID, label, false); err != nil {
		t.Fatal(err)
	}
}

func newSynctestLabelServer(t *testing.T, home string) (*Server, func()) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	var closeOnce sync.Once
	closeServer := func() {
		closeOnce.Do(func() { _ = srv.Close() })
	}
	t.Cleanup(closeServer)
	return srv, closeServer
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
			srv, closeServer := newSynctestLabelServer(t, t.TempDir())
			_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
			if err != nil {
				t.Fatal(err)
			}
			seedUnassignedLabel(t, srv, workspace.WorkspaceID, "A", "red")
			seedUnassignedLabel(t, srv, workspace.WorkspaceID, "B", "sky")
			synctest.Test(t, func(t *testing.T) {
				defer closeServer()
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				sink := newLabelRefreshGateSink()
				writer := &recordingSink{}
				registerLabelTestConnection(srv, sink)
				registerLabelTestConnection(srv, writer)
				defer srv.workspaceLabels.detachSink(sink)
				defer sink.release()

				srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("subscribe", nil)))
				frames := sink.snapshotFrames()
				if len(frames) != 1 {
					t.Fatalf("initial subscription frames = %v, want one", frames)
				}
				replica := newTestLabelReplica()
				applyLabelWireFrameForTest(t, replica, parseLabelWireFrame(t, frames[0]))
				generation := replica.generation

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
				<-sink.responseStarted

				// Rename or delete B at seq 3. Its update queues behind the blocked response.
				srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, tc.mutate))

				// A second overlapping refresh with the same base cursor arrives before the first
				// response is written. It queues behind the first response and waits for the writer.
				refresh1Done := make(chan struct{})
				go func() {
					defer close(refresh1Done)
					srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("refresh-1", map[string]any{
						"generation": generation,
						"afterSeq":   1,
					})))
				}()
				synctest.Wait()

				sink.release()
				<-refresh0Done
				<-refresh1Done
				synctest.Wait()

				seenRefresh := map[string]bool{}
				for _, text := range sink.snapshotFrames()[1:] {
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
		})
	}
}

func TestLabelSnapshotOnlyListOnSubscribedSinkQueuesBehindWriter(t *testing.T) {
	srv, closeServer := newSynctestLabelServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	seedUnassignedLabel(t, srv, workspace.WorkspaceID, "A", "red")
	seedUnassignedLabel(t, srv, workspace.WorkspaceID, "B", "sky")
	synctest.Test(t, func(t *testing.T) {
		defer closeServer()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		sink := newLabelRefreshGateSink()
		writer := &recordingSink{}
		registerLabelTestConnection(srv, sink)
		registerLabelTestConnection(srv, writer)
		defer srv.workspaceLabels.detachSink(sink)
		defer sink.release()

		srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("subscribe", nil)))
		if got := len(sink.snapshotFrames()); got != 1 {
			t.Fatalf("initial frames = %d, want subscription response", got)
		}

		sink.gateResponse("hold")
		holdDone := make(chan struct{})
		go func() {
			defer close(holdDone)
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("hold", nil)))
		}()
		<-sink.responseStarted

		srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, map[string]any{
			"type": "workspace.label.update.request", "requestId": "rename-b",
			"name": "B", "newName": "C",
		}))

		snapshotDone := make(chan struct{})
		go func() {
			defer close(snapshotDone)
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(map[string]any{
				"type": "workspace.label.list.request", "requestId": "snapshot-only",
			}))
		}()
		synctest.Wait()
		select {
		case <-snapshotDone:
			t.Fatalf("snapshot-only response bypassed the active label writer: frames=%v", sink.snapshotFrames())
		default:
		}

		sink.release()
		<-holdDone
		<-snapshotDone
		synctest.Wait()

		frames := sink.snapshotFrames()
		summaries := make([]string, len(frames))
		for i, text := range frames {
			summaries[i] = labelFrameSummary(t, text)
		}
		want := []string{
			"workspace.label.list.response(subscribe)",
			"workspace.label.list.response(hold)",
			"workspace.label.update",
			"workspace.label.list.response(snapshot-only)",
		}
		if !reflect.DeepEqual(summaries, want) {
			t.Fatalf("label frame order = %v, want %v", summaries, want)
		}
		replica := newTestLabelReplica()
		for _, text := range frames {
			applyLabelWireFrameForTest(t, replica, parseLabelWireFrame(t, text))
		}
		assertLabelReplicaMatchesCatalog(t, srv, replica)

		// The snapshot-only request must not detach the existing subscription.
		srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, map[string]any{
			"type": "workspace.label.update.request", "requestId": "rename-c",
			"name": "C", "newName": "D",
		}))
		synctest.Wait()
		frames = sink.snapshotFrames()
		if got := labelFrameSummary(t, frames[len(frames)-1]); got != "workspace.label.update" {
			t.Fatalf("last frame after follow-up mutation = %s, want workspace.label.update", got)
		}
		applyLabelWireFrameForTest(t, replica, parseLabelWireFrame(t, frames[len(frames)-1]))
		assertLabelReplicaMatchesCatalog(t, srv, replica)
	})
}

func TestFailedLabelListKeepsQueuedResponsesAndSubscription(t *testing.T) {
	srv, closeServer := newSynctestLabelServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	seedUnassignedLabel(t, srv, workspace.WorkspaceID, "A", "red")
	labelsPath := filepath.Join(srv.HomeDir(), "projects", "labels.json")
	synctest.Test(t, func(t *testing.T) {
		defer closeServer()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		sink := newLabelRefreshGateSink()
		writer := &recordingSink{}
		registerLabelTestConnection(srv, sink)
		registerLabelTestConnection(srv, writer)
		defer srv.workspaceLabels.detachSink(sink)
		defer sink.release()

		srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("subscribe", nil)))
		validCatalog, err := os.ReadFile(labelsPath)
		if err != nil {
			t.Fatal(err)
		}

		sink.gateResponse("hold")
		holdDone := make(chan struct{})
		go func() {
			defer close(holdDone)
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("hold", nil)))
		}()
		<-sink.responseStarted

		r1Done := make(chan struct{})
		go func() {
			defer close(r1Done)
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("r1", nil)))
		}()
		synctest.Wait()

		if err := os.WriteFile(labelsPath, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		r2Done := make(chan struct{})
		go func() {
			defer close(r2Done)
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(labelListRequest("r2", nil)))
		}()
		synctest.Wait()

		sink.release()
		<-holdDone
		<-r1Done
		<-r2Done
		synctest.Wait()

		frames := sink.snapshotFrames()
		summaries := make([]string, len(frames))
		for i, text := range frames {
			summaries[i] = labelFrameSummary(t, text)
		}
		want := []string{
			"workspace.label.list.response(subscribe)",
			"workspace.label.list.response(hold)",
			"workspace.label.list.response(r1)",
			"rpc_error(r2)",
		}
		if !reflect.DeepEqual(summaries, want) {
			t.Fatalf("label frame order = %v, want %v", summaries, want)
		}
		rpcError := parseLabelWireFrame(t, frames[3])
		if code, _ := rpcError.Payload["code"].(string); code != "workspace_label_storage_uncertain" {
			t.Fatalf("failed list error code = %q, want workspace_label_storage_uncertain: %+v", code, rpcError.Payload)
		}

		if err := os.WriteFile(labelsPath, validCatalog, 0600); err != nil {
			t.Fatal(err)
		}
		srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("retry", nil)))
		frames = sink.snapshotFrames()
		if got := labelFrameSummary(t, frames[len(frames)-1]); got != "workspace.label.list.response(retry)" {
			t.Fatalf("retry frame = %s, want workspace.label.list.response(retry)", got)
		}
		srv.handleSessionMessage(ctx, writer, mustLabelSessionRaw(t, map[string]any{
			"type": "workspace.label.update.request", "requestId": "recolor-a",
			"name": "A", "color": "sky",
		}))
		synctest.Wait()
		frames = sink.snapshotFrames()
		if got := labelFrameSummary(t, frames[len(frames)-1]); got != "workspace.label.update" {
			t.Fatalf("frame after retry mutation = %s, want workspace.label.update", got)
		}
	})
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

func TestLabelRepliesUseExistingWriterInSubmissionOrder(t *testing.T) {
	srv, closeServer := newSynctestLabelServer(t, t.TempDir())
	_, workspace, err := srv.Store().CreateWorkspaceForDirectory(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	seedUnassignedLabel(t, srv, workspace.WorkspaceID, "A", "red")
	seedUnassignedLabel(t, srv, workspace.WorkspaceID, "B", "red")
	synctest.Test(t, func(t *testing.T) {
		defer closeServer()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		sink := newLabelRefreshGateSink()
		registerLabelTestConnection(srv, sink)
		defer srv.workspaceLabels.detachSink(sink)
		defer sink.release()

		srv.handleSessionMessage(ctx, sink, mustLabelSessionRaw(t, labelListRequest("subscribe", nil)))
		if frames := sink.snapshotFrames(); len(frames) != 1 {
			t.Fatalf("initial subscription frames = %d, want 1", len(frames))
		}

		// Hold a snapshot-only list response in the sink's writer. Every later label reply on
		// this sink must queue behind it in submission order instead of writing directly.
		sink.gateResponse("hold")
		holdDone := make(chan struct{})
		go func() {
			defer close(holdDone)
			srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(map[string]any{
				"type": "workspace.label.list.request", "requestId": "hold",
			}))
		}()
		<-sink.responseStarted

		submit := func(message map[string]any) <-chan struct{} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				srv.handleSessionMessage(ctx, sink, mustLabelSessionRawNoT(message))
			}()
			synctest.Wait()
			return done
		}
		assigned := submit(map[string]any{
			"type": "workspace.label.assignment.set.request", "requestId": "assign-a",
			"workspaceId": workspace.WorkspaceID, "assigned": false,
			"label": map[string]any{"name": "A", "color": "red"},
		})
		recolored := submit(map[string]any{
			"type": "workspace.label.update.request", "requestId": "recolor-b",
			"name": "B", "color": "sky",
		})
		deleted := submit(map[string]any{
			"type": "workspace.label.delete.request", "requestId": "delete-b", "name": "B",
		})
		inspected := submit(map[string]any{
			"type": "workspace.label.delete.inspect.request", "requestId": "inspect-a", "name": "A",
		})
		refused := submit(map[string]any{
			"type": "workspace.label.update.request", "requestId": "update-missing",
			"name": "Missing", "newName": "Other",
		})

		sink.release()
		for _, done := range []<-chan struct{}{holdDone, assigned, recolored, deleted, inspected, refused} {
			<-done
		}
		synctest.Wait()

		summaries := make([]string, 0)
		for _, text := range sink.snapshotFrames() {
			frame := parseLabelWireFrame(t, text)
			if frame.Type == "workspace_update" {
				continue
			}
			if frame.Type == "rpc_error" {
				requestID, _ := frame.Payload["requestId"].(string)
				if requestID != "update-missing" {
					continue
				}
			}
			summaries = append(summaries, labelFrameSummary(t, text))
		}
		want := []string{
			"workspace.label.list.response(subscribe)",
			"workspace.label.list.response(hold)",
			"workspace.label.assignment.set.response(assign-a)",
			"workspace.label.update",
			"workspace.label.update.response(recolor-b)",
			"workspace.label.update",
			"workspace.label.delete.response(delete-b)",
			"workspace.label.delete.inspect.response(inspect-a)",
			"rpc_error(update-missing)",
		}
		if !reflect.DeepEqual(summaries, want) {
			t.Fatalf("label frame order = %v, want %v", summaries, want)
		}
	})
}
