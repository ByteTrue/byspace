package server

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/terminal"
)

type uploadWireClient struct {
	t   *testing.T
	ctx context.Context
	ws  *websocket.Conn
}

func newUploadWireClient(t *testing.T) (*uploadWireClient, string) {
	t.Helper()
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	return &uploadWireClient{
		t:   t,
		ctx: ctx,
		ws:  dialOpenSession(t, ctx, wsURL, "upload-wire"),
	}, home
}

func (c *uploadWireClient) sendUploadRequest(requestID, fileName, mimeType string, size int, modifiedAt any) {
	c.t.Helper()
	message := map[string]any{
		"type":       "file.upload.request",
		"requestId":  requestID,
		"fileName":   fileName,
		"mimeType":   mimeType,
		"size":       size,
		"modifiedAt": modifiedAt,
	}
	sendSessionFrame(c.t, c.ctx, c.ws, message)
}

func (c *uploadWireClient) readAccepted(requestID string) map[string]any {
	c.t.Helper()
	payload := readUntilSessionType(c.t, c.ctx, c.ws, "file.upload.accepted", "")
	if payload["requestId"] != requestID {
		c.t.Fatalf("file.upload.accepted requestId = %v, want %q", payload["requestId"], requestID)
	}
	return payload
}

func (c *uploadWireClient) readUploadResponse(requestID string) map[string]any {
	c.t.Helper()
	payload := readUntilSessionType(c.t, c.ctx, c.ws, "file.upload.response", "")
	if payload["requestId"] != requestID {
		c.t.Fatalf("file.upload.response requestId = %v, want %q", payload["requestId"], requestID)
	}
	return payload
}

func (c *uploadWireClient) sendBegin(requestID, fileName, mimeType, modifiedAt string, size int) {
	c.t.Helper()
	frame, err := terminal.EncodeFileBegin(requestID, terminal.FileBeginMetadata{
		Mime:       mimeType,
		Size:       int64(size),
		Encoding:   "binary",
		ModifiedAt: modifiedAt,
		FileName:   fileName,
	})
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.ws.Write(c.ctx, websocket.MessageBinary, frame); err != nil {
		c.t.Fatal(err)
	}
}

func (c *uploadWireClient) sendChunk(requestID, body string) {
	c.t.Helper()
	frame, err := terminal.EncodeFileChunk(requestID, []byte(body))
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.ws.Write(c.ctx, websocket.MessageBinary, frame); err != nil {
		c.t.Fatal(err)
	}
}

func (c *uploadWireClient) waitForChunks() {
	c.t.Helper()
	// The reader handles FileChunk inline before dispatching the next ping.
	sendSessionFrame(c.t, c.ctx, c.ws, map[string]any{"type": "ping", "requestId": "chunk-written", "connectionSentAt": 1})
	if kind, _ := readSessionResponseForTestRequest(c.t, c.ctx, c.ws, "chunk-written"); kind != "pong" {
		c.t.Fatalf("chunk barrier returned %s", kind)
	}
}

func (c *uploadWireClient) sendEnd(requestID string) {
	c.t.Helper()
	frame, err := terminal.EncodeFileEnd(requestID)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.ws.Write(c.ctx, websocket.MessageBinary, frame); err != nil {
		c.t.Fatal(err)
	}
}

func uploadFilePayload(t *testing.T, response map[string]any) (string, map[string]any) {
	t.Helper()
	if response["error"] != nil {
		t.Fatalf("upload failed: %v", response["error"])
	}
	file, ok := response["file"].(map[string]any)
	if !ok || file == nil {
		t.Fatalf("upload response has no file: %+v", response)
	}
	path, _ := file["path"].(string)
	if path == "" {
		t.Fatalf("upload response path is empty: %+v", response)
	}
	return path, file
}

func TestUploadRequestModifiedAtSetsFileModTime(t *testing.T) {
	client, _ := newUploadWireClient(t)
	const requestID = "req-mtime"
	const modifiedAt = "2026-05-02T00:00:00.000Z"
	const body = "hello upload"

	client.sendUploadRequest(requestID, "notes.txt", "text/plain", len(body), modifiedAt)
	client.readAccepted(requestID)
	client.sendBegin(requestID, "notes.txt", "text/plain", modifiedAt, len(body))
	client.sendChunk(requestID, body)
	client.sendEnd(requestID)

	response := client.readUploadResponse(requestID)
	path, file := uploadFilePayload(t, response)
	if file["fileName"] != "notes.txt" || file["mimeType"] != "text/plain" || file["size"] != float64(len(body)) {
		t.Fatalf("uploaded file = %+v", file)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != body {
		t.Fatalf("uploaded content = %q, want %q", content, body)
	}
	want, err := time.Parse(time.RFC3339Nano, modifiedAt)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().UTC().Equal(want) {
		t.Fatalf("uploaded file mtime = %s, want %s", info.ModTime().UTC().Format(time.RFC3339Nano), modifiedAt)
	}
}

func uploadsRoot(home string) string {
	return filepath.Join(home, "uploads")
}

func assertUploadDirEmpty(t *testing.T, home string) {
	t.Helper()
	entries, err := os.ReadDir(uploadsRoot(home))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("rejected upload left staging entries: %v", entries)
	}
}

func TestUploadRequestModifiedAtInvalidValuesRejected(t *testing.T) {
	cases := []struct {
		name       string
		modifiedAt any
	}{
		{name: "malformed", modifiedAt: "not-a-timestamp"},
		{name: "before representable range", modifiedAt: "1600-01-01T00:00:00Z"},
		{name: "after representable range", modifiedAt: "9999-12-31T23:59:59Z"},
		{name: "non-string", modifiedAt: 12345},
		{name: "null", modifiedAt: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, home := newUploadWireClient(t)
			const requestID = "req-invalid"
			const body = "hello invalid"
			client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), tc.modifiedAt)
			client.sendBegin(requestID, "note.txt", "text/plain", "2026-05-02T00:00:00Z", len(body))
			client.sendChunk(requestID, body)
			client.sendEnd(requestID)

			response := client.readUploadResponse(requestID)
			if response["file"] != nil {
				t.Fatalf("rejected upload reported a file: %+v", response)
			}
			errText, _ := response["error"].(string)
			if !strings.Contains(errText, "modifiedAt") {
				t.Fatalf("rejected upload error = %q, want modifiedAt detail", errText)
			}
			assertUploadDirEmpty(t, home)
		})
	}
}

func TestUploadRequiresDeclaredMetadataBeforeAcceptingBytes(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
	}{
		{"modifiedAt", nil}, {"fileName", ""}, {"mimeType", ""}, {"size", -1}, {"size", 1.5}, {"size", nil},
	} {
		t.Run(tc.field, func(t *testing.T) {
			client, home := newUploadWireClient(t)
			request := map[string]any{"type": "file.upload.request", "requestId": "invalid", "size": 0,
				"fileName": "note.txt", "mimeType": "text/plain", "modifiedAt": "2026-05-02T00:00:00Z"}
			if tc.value == nil {
				delete(request, tc.field)
			} else {
				request[tc.field] = tc.value
			}
			sendSessionFrame(t, client.ctx, client.ws, request)
			kind, response := readSessionResponseForTestRequest(t, client.ctx, client.ws, "invalid")
			message, _ := response["error"].(string)
			if kind != "file.upload.response" || response["file"] != nil || !strings.Contains(message, tc.field) {
				t.Fatalf("invalid %s received %s %+v", tc.field, kind, response)
			}
			assertUploadDirEmpty(t, home)
		})
	}
}

func TestUploadStagingFailureDoesNotExposeHome(t *testing.T) {
	client, home := newUploadWireClient(t)
	if err := os.WriteFile(uploadsRoot(home), []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	client.sendUploadRequest("blocked", "note.txt", "text/plain", 0, "")
	kind, response := readSessionResponseForTestRequest(t, client.ctx, client.ws, "blocked")
	if kind != "file.upload.response" || response["file"] != nil || response["error"] != "could not create upload staging file" {
		t.Fatalf("unexpected staging failure: %s %+v", kind, response)
	}
}

func TestUploadRequestEmptyModifiedAtKeepsFileModTime(t *testing.T) {
	client, home := newUploadWireClient(t)
	const requestID = "req-default-mtime"
	const body = "hello default"

	client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), "")
	accepted := client.readAccepted(requestID)
	uploadID, _ := accepted["uploadId"].(string)
	if uploadID == "" {
		t.Fatalf("accepted upload has no uploadId: %+v", accepted)
	}
	path := filepath.Join(uploadsRoot(home), uploadID, "note.txt")
	client.sendBegin(requestID, "note.txt", "text/plain", "", len(body))
	client.sendChunk(requestID, body)
	client.waitForChunks()
	if content, err := os.ReadFile(path); err != nil || string(content) != body {
		t.Fatalf("staged content = %q, err=%v, want %q", content, err, body)
	}

	sentinel := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(path, sentinel, sentinel); err != nil {
		t.Fatal(err)
	}
	client.sendEnd(requestID)

	response := client.readUploadResponse(requestID)
	responsePath, _ := uploadFilePayload(t, response)
	if responsePath != path {
		t.Fatalf("upload response path = %q, want %q", responsePath, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().UTC().Equal(sentinel) {
		t.Fatalf("empty modifiedAt changed file mtime to %s, want default %s", info.ModTime().UTC().Format(time.RFC3339Nano), sentinel.Format(time.RFC3339Nano))
	}
}

// Partial files are leases of a client, not of the whole daemon. Two
// independent clients may both start their local request counters at one.
func TestUploadClientsOwnPendingTransfersUntilDisconnect(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	url := directHelloGateURL(t, srv)
	open := func(id string) *uploadWireClient {
		return &uploadWireClient{t: t, ctx: ctx, ws: dialOpenSession(t, ctx, url, id)}
	}
	first := open("uploader-one")
	waitForDisconnect := registerCleanupProbe(t, ctx, srv, soleConnectionSink(t, srv), "upload-disconnect")
	second := open("uploader-two")
	const id = "upload-1"
	begin := func(client *uploadWireClient) string {
		t.Helper()
		client.sendUploadRequest(id, "note.txt", "text/plain", 3, "")
		uploadID, _ := client.readAccepted(id)["uploadId"].(string)
		if uploadID == "" {
			t.Fatal("missing upload id")
		}
		return filepath.Join(uploadsRoot(home), uploadID, "note.txt")
	}
	firstPath := begin(first)
	first.sendChunk(id, "a")
	first.waitForChunks()
	secondPath := begin(second)
	second.sendChunk(id, "b")
	if _, err := os.Stat(firstPath); err != nil {
		t.Errorf("second client replaced the first upload: %v", err)
	}
	if err := first.ws.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForDisconnect()
	if _, err := os.Stat(filepath.Dir(firstPath)); !os.IsNotExist(err) {
		t.Errorf("disconnected client's staging directory remains: %v", err)
	}
	second.sendChunk(id, "cd")
	second.sendEnd(id)
	path, _ := uploadFilePayload(t, second.readUploadResponse(id))
	if data, err := os.ReadFile(path); err != nil || path != secondPath || string(data) != "bcd" {
		t.Fatalf("remaining client upload = %q at %s, err=%v", data, path, err)
	}
}

func TestUploadZeroLengthIsNotAnUnspecifiedSize(t *testing.T) {
	client, home := newUploadWireClient(t)
	client.sendUploadRequest("zero", "empty.txt", "text/plain", 0, "")
	client.readAccepted("zero")
	client.sendChunk("zero", "x")
	client.sendEnd("zero")
	response := client.readUploadResponse("zero")
	if response["file"] != nil || response["error"] != "upload incomplete: received 1 of 0 bytes" {
		t.Fatalf("unexpected size mismatch response: %+v", response)
	}
	assertUploadDirEmpty(t, home)
}

func TestIncompleteUploadIsReleasedOnDisconnect(t *testing.T) {
	home := t.TempDir()
	srv := newIsolatedTestServer(t, home)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	ws := dialOpenSession(t, ctx, directHelloGateURL(t, srv), "one-upload")
	client := &uploadWireClient{t: t, ctx: ctx, ws: ws}
	waitForDisconnect := registerCleanupProbe(t, ctx, srv, soleConnectionSink(t, srv), "upload-disconnect")
	client.sendUploadRequest("partial", "note.txt", "text/plain", 10, "")
	client.readAccepted("partial")
	client.sendChunk("partial", "held")
	if err := ws.Close(websocket.StatusNormalClosure, "offline"); err != nil {
		t.Fatal(err)
	}
	waitForDisconnect()
	assertUploadDirEmpty(t, home)
}

func TestUploadReplacementCancelsPreviousAndAppliesNewModifiedAt(t *testing.T) {
	client, home := newUploadWireClient(t)
	const requestID = "req-replaced"
	const oldModifiedAt = "2026-05-02T00:00:00Z"
	const newModifiedAt = "2026-07-03T00:00:00Z"
	const body = "replacement bytes"

	client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), oldModifiedAt)
	oldAccepted := client.readAccepted(requestID)
	oldUploadID, _ := oldAccepted["uploadId"].(string)
	if oldUploadID == "" {
		t.Fatalf("old upload has no uploadId: %+v", oldAccepted)
	}
	client.sendBegin(requestID, "note.txt", "text/plain", oldModifiedAt, len(body))
	client.sendChunk(requestID, "partial")

	client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), newModifiedAt)
	newAccepted := client.readAccepted(requestID)
	newUploadID, _ := newAccepted["uploadId"].(string)
	if newUploadID == "" || newUploadID == oldUploadID {
		t.Fatalf("replacement upload id = %q, old = %q", newUploadID, oldUploadID)
	}
	if _, err := os.Stat(filepath.Join(uploadsRoot(home), oldUploadID)); !os.IsNotExist(err) {
		t.Fatalf("cancelled upload directory still exists (err=%v)", err)
	}

	client.sendBegin(requestID, "note.txt", "text/plain", newModifiedAt, len(body))
	client.sendChunk(requestID, body)
	client.sendEnd(requestID)
	response := client.readUploadResponse(requestID)
	path, _ := uploadFilePayload(t, response)
	if filepath.Dir(path) != filepath.Join(uploadsRoot(home), newUploadID) {
		t.Fatalf("uploaded path = %q, want directory for %q", path, newUploadID)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != body {
		t.Fatalf("uploaded content = %q, want %q", content, body)
	}
	want, err := time.Parse(time.RFC3339Nano, newModifiedAt)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().UTC().Equal(want) {
		t.Fatalf("replacement file mtime = %s, want %s", info.ModTime().UTC().Format(time.RFC3339Nano), newModifiedAt)
	}
	entries, err := os.ReadDir(uploadsRoot(home))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != newUploadID {
		t.Fatalf("remaining upload entries = %v, want only %q", entries, newUploadID)
	}
}

func TestUploadInvalidReplacementCleansCancelledAttempt(t *testing.T) {
	client, home := newUploadWireClient(t)
	const requestID = "req-cancelled-by-invalid"
	client.sendUploadRequest(requestID, "note.txt", "text/plain", 4, "2026-05-02T00:00:00Z")
	accepted := client.readAccepted(requestID)
	uploadID, _ := accepted["uploadId"].(string)
	if uploadID == "" {
		t.Fatalf("accepted upload has no uploadId: %+v", accepted)
	}
	client.sendUploadRequest(requestID, "note.txt", "text/plain", 4, "not-a-timestamp")
	response := client.readUploadResponse(requestID)
	if response["file"] != nil {
		t.Fatalf("invalid replacement reported a file: %+v", response)
	}
	if errText, _ := response["error"].(string); !strings.Contains(errText, "modifiedAt") {
		t.Fatalf("invalid replacement error = %q", errText)
	}
	assertUploadDirEmpty(t, home)
}
