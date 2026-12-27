package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/coder/websocket"
)

func uploadServer(t *testing.T) (*Server, frameSink) {
	t.Helper()
	sink := &recordingSink{}
	s := &Server{homeDir: t.TempDir(), connections: map[frameSink]bool{sink: true}}
	t.Cleanup(func() { s.discardSinkUploads(sink) })
	return s, sink
}

func endUpload(t *testing.T, srv *Server, sink frameSink, requestID string) map[string]any {
	t.Helper()
	reply := srv.receiveUploadFrame(sink, &terminal.FileFrame{Opcode: terminal.OpcodeFileEnd, RequestID: requestID})
	if reply == nil {
		t.Fatal("missing FileEnd reply")
	}
	return reply.response
}

// The bytes arrive as binary frames, not as a JSON data field. Reading a `data` field (which the
// schema does not have) produced an empty file every time.
func TestChunkedUploadWritesFile(t *testing.T) {
	srv, sink := uploadServer(t)
	upload, err := srv.beginUpload(sink, "req-1", "note.txt", "text/plain", 11, "")
	if err != nil {
		t.Fatal(err)
	}

	// Begin frame only confirms the transfer.
	if resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{
		Opcode: terminal.OpcodeFileBegin, RequestID: "req-1",
		Metadata: &terminal.FileBeginMetadata{Mime: "text/plain", Size: 11, Encoding: "binary"},
	}); resp != nil {
		t.Fatalf("begin should not respond: %+v", resp)
	}

	for _, part := range []string{"hello ", "world"} {
		if resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{
			Opcode: terminal.OpcodeFileChunk, RequestID: "req-1", Payload: []byte(part),
		}); resp != nil {
			t.Fatalf("chunk should not respond: %+v", resp)
		}
	}

	resp := endUpload(t, srv, sink, "req-1")
	if resp == nil {
		t.Fatal("end should produce a response")
	}
	if resp["error"] != nil {
		t.Fatalf("unexpected error: %v", resp["error"])
	}
	file, _ := resp["file"].(map[string]any)
	if file["fileName"] != "note.txt" || file["size"] != int64(11) {
		t.Fatalf("file: %+v", file)
	}

	body, readErr := os.ReadFile(upload.path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(body) != "hello world" {
		t.Fatalf("content = %q", body)
	}
}

// A short write relative to the declared size means the client died mid-transfer; reporting
// success would hand the user a truncated file with no indication.
func TestUploadReportsIncompleteTransfer(t *testing.T) {
	srv, sink := uploadServer(t)
	upload, err := srv.beginUpload(sink, "req-2", "big.bin", "application/octet-stream", 100, "")
	if err != nil {
		t.Fatal(err)
	}
	if resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{
		Opcode: terminal.OpcodeFileChunk, RequestID: "req-2", Payload: []byte("only-a-few"),
	}); resp != nil {
		t.Fatalf("chunk should not respond: %+v", resp)
	}
	resp := endUpload(t, srv, sink, "req-2")
	if resp == nil || resp["error"] == nil {
		t.Fatalf("incomplete upload must be reported: %+v", resp)
	}
	file, _ := resp["file"].(map[string]any)
	if file != nil {
		t.Fatalf("no file should be reported: %+v", file)
	}
	if _, statErr := os.Stat(filepath.Dir(upload.path)); !os.IsNotExist(statErr) {
		t.Fatalf("incomplete upload left staging directory behind (err=%v)", statErr)
	}
}

// A filesystem failure while applying the request's modifiedAt must not report a
// successful upload or leave its staging directory behind.
func TestUploadModifiedTimeFailureCleansUpStaging(t *testing.T) {
	srv, sink := uploadServer(t)
	upload, err := srv.beginUpload(sink, "req-set-fail", "note.txt", "text/plain", 5, "2026-05-02T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{
		Opcode: terminal.OpcodeFileChunk, RequestID: "req-set-fail", Payload: []byte("hello"),
	}); resp != nil {
		t.Fatalf("chunk should not respond: %+v", resp)
	}
	upload.mu.Lock()
	if upload.file != nil {
		if closeErr := upload.file.Close(); closeErr != nil {
			upload.mu.Unlock()
			t.Fatal(closeErr)
		}
		upload.file = nil
	}
	upload.mu.Unlock()
	if err := os.Remove(upload.path); err != nil {
		t.Fatal(err)
	}

	resp := endUpload(t, srv, sink, "req-set-fail")
	if resp == nil || resp["error"] == nil {
		t.Fatalf("failed modifiedAt application must be reported: %+v", resp)
	}
	if file, _ := resp["file"].(map[string]any); file != nil {
		t.Fatalf("failed modifiedAt application reported a file: %+v", file)
	}
	if resp["error"] != "could not set upload modified time" {
		t.Fatalf("unexpected error: %v", resp["error"])
	}
	if _, statErr := os.Stat(filepath.Dir(upload.path)); !os.IsNotExist(statErr) {
		t.Fatalf("failed modifiedAt application left staging directory behind (err=%v)", statErr)
	}
	if late := srv.receiveUploadFrame(sink, &terminal.FileFrame{Opcode: terminal.OpcodeFileEnd, RequestID: "req-set-fail"}); late != nil {
		t.Fatalf("failed upload still accepted frames: %+v", late)
	}
}

// A frame for an unknown request arrives after the client gave up; dropping it keeps a stale
// socket from resurrecting an abandoned upload.
func TestUploadIgnoresUnknownRequest(t *testing.T) {
	srv, sink := uploadServer(t)
	if resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{
		Opcode: terminal.OpcodeFileChunk, RequestID: "never-started", Payload: []byte("x"),
	}); resp != nil {
		t.Fatalf("unknown request should be ignored: %+v", resp)
	}
}

// The name comes from the client and becomes a path component.
func TestSanitizeUploadFileName(t *testing.T) {
	cases := map[string]string{
		"note.txt":           "note.txt",
		"../../etc/passwd":   "passwd",
		"/abs/path/file.png": "file.png",
		"with\x00null":       "withnull",
		"..":                 "",
		".":                  "",
	}
	for input, want := range cases {
		if got := sanitizeUploadFileName(input); got != want {
			t.Fatalf("sanitizeUploadFileName(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestUploadCompletionDoesNotPublishReplacedFile(t *testing.T) {
	s, sink := uploadServer(t)
	old, err := s.beginUpload(sink, "again", "old.txt", "text/plain", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	current, err := s.beginUpload(sink, "again", "new.txt", "text/plain", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	// A frame handler can have captured old before beginUpload replaced it.
	old.mu.Lock()
	stale := s.finishUpload(old)
	old.mu.Unlock()
	if stale != nil {
		t.Fatalf("replaced upload replied on the new request: %v", stale)
	}
	s.abandonUpload(old)
	result := endUpload(t, s, sink, "again")
	if result == nil || result["error"] != nil || result["file"].(map[string]any)["path"] != current.path {
		t.Fatalf("current upload lost: %v", result)
	}
}

// A client that retries the same request id must not leave an orphan directory behind.
func TestUploadReplacesPreviousAttempt(t *testing.T) {
	srv, sink := uploadServer(t)
	first, err := srv.beginUpload(sink, "req-3", "a.txt", "text/plain", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	firstDir := filepath.Dir(first.path)

	second, err := srv.beginUpload(sink, "req-3", "a.txt", "text/plain", 1, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.id == first.id {
		t.Fatal("the retry should get its own staging directory")
	}
	if _, statErr := os.Stat(firstDir); statErr == nil {
		t.Fatal("the previous attempt's directory was left behind")
	}
}

type uploadReplySink struct {
	mu     sync.Mutex
	texts  []string
	onSend func(ctx context.Context, text string) error
}

func (s *uploadReplySink) SendText(ctx context.Context, text string) error {
	s.mu.Lock()
	s.texts = append(s.texts, text)
	onSend := s.onSend
	s.mu.Unlock()
	if onSend != nil {
		return onSend(ctx, text)
	}
	return nil
}

func (s *uploadReplySink) SendBinary(context.Context, []byte) error { return nil }

func (s *uploadReplySink) Close(websocket.StatusCode, string) error { return nil }

func (s *uploadReplySink) snapshotTexts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.texts...)
}

func newUploadReplyServer(t *testing.T, sink frameSink) (*Server, string) {
	t.Helper()
	home := t.TempDir()
	srv := &Server{homeDir: home, connections: map[frameSink]bool{sink: true}}
	t.Cleanup(func() { srv.discardSinkUploads(sink) })
	return srv, home
}

func uploadReplyPayload(t *testing.T, sink *uploadReplySink, msgType, requestID string) map[string]any {
	t.Helper()
	texts := sink.snapshotTexts()
	for i := len(texts) - 1; i >= 0; i-- {
		var envelope struct {
			Type    string `json:"type"`
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(texts[i]), &envelope) != nil || envelope.Type != "session" {
			continue
		}
		if envelope.Message.Type != msgType {
			continue
		}
		if requestID != "" && envelope.Message.Payload["requestId"] != requestID {
			continue
		}
		return envelope.Message.Payload
	}
	t.Fatalf("no %s payload for request %q", msgType, requestID)
	return nil
}

func startUploadRequest(t *testing.T, srv *Server, sink *uploadReplySink, requestID, fileName string, body string) string {
	t.Helper()
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{
		"type":       "file.upload.request",
		"requestId":  requestID,
		"fileName":   fileName,
		"mimeType":   "text/plain",
		"size":       len(body),
		"modifiedAt": "",
	}))
	accepted := uploadReplyPayload(t, sink, "file.upload.accepted", requestID)
	uploadID, _ := accepted["uploadId"].(string)
	if uploadID == "" {
		t.Fatalf("accepted upload has no uploadId: %+v", accepted)
	}
	return uploadID
}

func uploadFrameBytes(t *testing.T, requestID, fileName, body string) ([]byte, []byte, []byte) {
	t.Helper()
	begin, err := terminal.EncodeFileBegin(requestID, terminal.FileBeginMetadata{
		Mime: "text/plain", Size: int64(len(body)), Encoding: "binary", ModifiedAt: "", FileName: fileName,
	})
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := terminal.EncodeFileChunk(requestID, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	end, err := terminal.EncodeFileEnd(requestID)
	if err != nil {
		t.Fatal(err)
	}
	return begin, chunk, end
}

func finishUploadOverWire(t *testing.T, srv *Server, sink frameSink, requestID, fileName, body string) {
	t.Helper()
	begin, chunk, end := uploadFrameBytes(t, requestID, fileName, body)
	srv.handleBinaryFrame(t.Context(), sink, begin)
	srv.handleBinaryFrame(t.Context(), sink, chunk)
	srv.handleBinaryFrame(t.Context(), sink, end)
}

func TestFlowControlledHostUploadKeepsParentReadLoopLiveAfterFileEnd(t *testing.T) {
	_, ts, _ := hostTestServer(t, filepath.Join(t.TempDir(), "home"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "upload-flow-owner")
	opened := hostRPCRequest(t, ctx, ws, map[string]any{
		"type": "hosts.link.open.request", "requestId": "upload_flow_open",
		"channelId": "upload_flow_channel", "flowControl": true,
	}, "hosts.link.open.response")
	routeID, _ := opened["routeId"].(string)
	if routeID == "" || opened["flowControl"] != true {
		t.Fatalf("flow-controlled host link response = %+v", opened)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "hosts.route.frame.request", "routeId": routeID, "binary": false,
		"data": string(mustJSONForTest(map[string]any{
			"type": "hello", "clientId": "upload-flow-client", "clientType": "browser", "protocolVersion": 1,
		})),
	})
	if info := readRouteSessionResponse(t, ctx, ws, routeID, "status", ""); info["status"] != "server_info" {
		t.Fatalf("host channel status = %+v, want server_info", info)
	}
	ackHostLinkFrame := func(sequence uint64) {
		t.Helper()
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type": "hosts.link.ack.request", "routeId": routeID, "sequence": sequence,
		})
	}
	ackHostLinkFrame(1)

	const requestID = "upload_flow_request"
	const body = "host-link upload"
	sendRouteSessionFrame(t, ctx, ws, routeID, map[string]any{
		"type": "file.upload.request", "requestId": requestID, "fileName": "note.txt",
		"mimeType": "text/plain", "size": len(body), "modifiedAt": "",
	})
	accepted := readRouteSessionResponse(t, ctx, ws, routeID, "file.upload.accepted", requestID)
	if accepted["uploadId"] == "" {
		t.Fatalf("upload accepted response = %+v", accepted)
	}
	ackHostLinkFrame(2)

	begin, chunk, end := uploadFrameBytes(t, requestID, "note.txt", body)
	for _, frame := range [][]byte{begin, chunk, end} {
		routed, err := encodeHostRouteFrame(routeID, frame)
		if err != nil {
			t.Fatal(err)
		}
		if err := ws.Write(ctx, websocket.MessageBinary, routed); err != nil {
			t.Fatalf("write routed file frame: %v", err)
		}
	}
	response := readRouteSessionResponse(t, ctx, ws, routeID, "file.upload.response", requestID)
	if response["error"] != nil {
		t.Fatalf("routed upload failed: %+v", response)
	}
	file, _ := response["file"].(map[string]any)
	path, _ := file["path"].(string)
	if path == "" {
		t.Fatalf("successful upload response has no path: %+v", response)
	}

	// The response has been written to the real parent socket but is not ACKed
	// yet. A malformed retry must not cancel it, and a valid same-key replacement
	// must not delete the file already named by the successful response.
	sendRouteSessionFrame(t, ctx, ws, routeID, map[string]any{
		"type": "file.upload.request", "requestId": requestID, "fileName": "bad-replacement.txt",
		"mimeType": "text/plain", "size": len(body),
	})
	invalidRetry := readRouteSessionResponse(t, ctx, ws, routeID, "file.upload.response", requestID)
	if invalidRetry["error"] == nil {
		t.Fatalf("malformed replacement response = %+v, want error", invalidRetry)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("malformed retry removed the successful upload before ACK: %v", err)
	}

	sendRouteSessionFrame(t, ctx, ws, routeID, map[string]any{
		"type": "file.upload.request", "requestId": requestID, "fileName": "replacement.txt",
		"mimeType": "text/plain", "size": len(body), "modifiedAt": "",
	})
	validRetry := readRouteSessionResponse(t, ctx, ws, routeID, "file.upload.response", requestID)
	if validRetry["error"] == nil {
		t.Fatalf("same-key replacement response = %+v, want error while the prior reply is pending", validRetry)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("same-key replacement removed the successful upload before ACK: %v", err)
	}
	ackHostLinkFrame(3)
	ackHostLinkFrame(4)
	ackHostLinkFrame(5)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("successfully delivered upload disappeared after ACK: %v", err)
	}

	// A real Host Link sends its ACK on this same WebSocket. The next ping is
	// observable proof that the daemon read and settled that ACK after FileEnd.
	probeCtx, stopProbe := context.WithTimeout(ctx, time.Second)
	defer stopProbe()
	if err := ws.Write(probeCtx, websocket.MessageText, mustJSONForTest(map[string]any{
		"type": "session", "message": map[string]any{"type": "ping", "requestId": "after_upload_ack"},
	})); err != nil {
		t.Fatal(err)
	}
	pong := readUntilSessionType(t, probeCtx, ws, "pong", "")
	if pong["requestId"] != "after_upload_ack" {
		t.Fatalf("post-upload pong = %+v", pong)
	}
}

func TestUploadFinalResponseFailureDiscardsReadyFile(t *testing.T) {
	sink := &uploadReplySink{onSend: func(_ context.Context, text string) error {
		if strings.Contains(text, `"type":"file.upload.response"`) {
			return errors.New("sink write failed")
		}
		return nil
	}}
	srv, home := newUploadReplyServer(t, sink)
	const requestID = "final-response-fails"
	const fileName = "note.txt"
	const body = "uploaded bytes"
	uploadID := startUploadRequest(t, srv, sink, requestID, fileName, body)
	path := filepath.Join(home, "uploads", uploadID, fileName)

	finishUploadOverWire(t, srv, sink, requestID, fileName, body)

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("failed final response left uploaded file behind: %v", err)
	}
	assertUploadDirEmpty(t, home)
}

func TestUploadFinalResponseSuccessKeepsReadyFile(t *testing.T) {
	sink := &uploadReplySink{}
	srv, home := newUploadReplyServer(t, sink)
	const requestID = "final-response-succeeds"
	const fileName = "note.txt"
	const body = "uploaded bytes"
	uploadID := startUploadRequest(t, srv, sink, requestID, fileName, body)
	path := filepath.Join(home, "uploads", uploadID, fileName)

	finishUploadOverWire(t, srv, sink, requestID, fileName, body)

	response := uploadReplyPayload(t, sink, "file.upload.response", requestID)
	if response["error"] != nil {
		t.Fatalf("upload response error = %v", response["error"])
	}
	file, _ := response["file"].(map[string]any)
	if file["path"] != path {
		t.Fatalf("upload response path = %v, want %q", file["path"], path)
	}
	srv.cleanupConnection(sink)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("uploaded content = %q, want %q", data, body)
	}
}

func TestUploadDisconnectDuringFinalResponseDiscardsReadyFile(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSend := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseSend)

	sink := &uploadReplySink{onSend: func(_ context.Context, text string) error {
		if strings.Contains(text, `"type":"file.upload.response"`) {
			close(started)
			<-release
			return errors.New("connection closed")
		}
		return nil
	}}
	srv, home := newUploadReplyServer(t, sink)
	const requestID = "disconnect-during-response"
	const fileName = "note.txt"
	const body = "uploaded bytes"
	uploadID := startUploadRequest(t, srv, sink, requestID, fileName, body)
	path := filepath.Join(home, "uploads", uploadID, fileName)

	begin, chunk, end := uploadFrameBytes(t, requestID, fileName, body)
	srv.handleBinaryFrame(t.Context(), sink, begin)
	srv.handleBinaryFrame(t.Context(), sink, chunk)

	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		srv.handleBinaryFrame(t.Context(), sink, end)
	}()
	awaitSignal(t, started, "file.upload.response send starts")

	cleanupDone := make(chan struct{})
	go func() {
		defer close(cleanupDone)
		srv.cleanupConnection(sink)
	}()
	awaitSignal(t, cleanupDone, "disconnect cleanup finishes while response send is blocked")

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("disconnect during response send left uploaded file behind: %v", err)
	}
	assertUploadDirEmpty(t, home)

	releaseSend()
	awaitSignal(t, handlerDone, "FileEnd handler finishes after disconnect")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("late response completion resurrected uploaded file: %v", err)
	}
}

func TestUploadResponseFailureKeepsSameNameSibling(t *testing.T) {
	var responseCalls atomic.Int32
	sink := &uploadReplySink{onSend: func(_ context.Context, text string) error {
		if strings.Contains(text, `"type":"file.upload.response"`) && responseCalls.Add(1) == 2 {
			return errors.New("second response failed")
		}
		return nil
	}}
	srv, home := newUploadReplyServer(t, sink)
	const fileName = "shared.txt"
	const keptBody = "keep this upload"
	const failedBody = "drop this upload"

	keptID := startUploadRequest(t, srv, sink, "keep", fileName, keptBody)
	keptPath := filepath.Join(home, "uploads", keptID, fileName)
	finishUploadOverWire(t, srv, sink, "keep", fileName, keptBody)

	failedID := startUploadRequest(t, srv, sink, "fail", fileName, failedBody)
	failedPath := filepath.Join(home, "uploads", failedID, fileName)
	finishUploadOverWire(t, srv, sink, "fail", fileName, failedBody)

	data, err := os.ReadFile(keptPath)
	if err != nil {
		t.Fatalf("failed sibling response removed kept upload: %v", err)
	}
	if string(data) != keptBody {
		t.Fatalf("kept upload content = %q, want %q", data, keptBody)
	}
	if _, err := os.Stat(failedPath); !os.IsNotExist(err) {
		t.Fatalf("failed response left its upload behind: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(home, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != keptID {
		t.Fatalf("remaining uploads = %v, want only %q", entries, keptID)
	}
}

func TestUploadResponseFailureDoesNotDeleteSameRequestIDReplacement(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSend := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseSend)
	var responseCalls atomic.Int32
	sink := &uploadReplySink{onSend: func(_ context.Context, text string) error {
		if strings.Contains(text, `"type":"file.upload.response"`) && responseCalls.Add(1) == 1 {
			close(started)
			<-release
			return errors.New("old response failed")
		}
		return nil
	}}
	srv, home := newUploadReplyServer(t, sink)
	const requestID = "replace-me"
	const fileName = "shared.txt"
	const oldBody = "old upload"
	const newBody = "new upload"

	oldID := startUploadRequest(t, srv, sink, requestID, fileName, oldBody)
	oldPath := filepath.Join(home, "uploads", oldID, fileName)
	oldBegin, oldChunk, oldEnd := uploadFrameBytes(t, requestID, fileName, oldBody)
	srv.handleBinaryFrame(t.Context(), sink, oldBegin)
	srv.handleBinaryFrame(t.Context(), sink, oldChunk)

	oldDone := make(chan struct{})
	go func() {
		defer close(oldDone)
		srv.handleBinaryFrame(t.Context(), sink, oldEnd)
	}()
	awaitSignal(t, started, "old file.upload.response send starts")

	replaceRequest := request(t, map[string]any{
		"type":       "file.upload.request",
		"requestId":  requestID,
		"fileName":   fileName,
		"mimeType":   "text/plain",
		"size":       len(newBody),
		"modifiedAt": "",
	})
	replaceDone := make(chan struct{})
	go func() {
		defer close(replaceDone)
		srv.handleSessionMessage(t.Context(), sink, replaceRequest)
	}()
	awaitSignal(t, replaceDone, "replacement upload starts while old response is blocked")

	releaseSend()
	awaitSignal(t, oldDone, "old FileEnd handler finishes")

	newID := uploadReplyPayload(t, sink, "file.upload.accepted", requestID)["uploadId"].(string)
	if newID == oldID {
		t.Fatalf("replacement reused upload id %q", newID)
	}
	newPath := filepath.Join(home, "uploads", newID, fileName)
	finishUploadOverWire(t, srv, sink, requestID, fileName, newBody)

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old upload survived replacement: %v", err)
	}
	data, err := os.ReadFile(newPath)
	if err != nil {
		t.Fatalf("old response failure removed replacement upload: %v", err)
	}
	if string(data) != newBody {
		t.Fatalf("replacement content = %q, want %q", data, newBody)
	}
	entries, err := os.ReadDir(filepath.Join(home, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != newID {
		t.Fatalf("remaining uploads = %v, want only %q", entries, newID)
	}
}
