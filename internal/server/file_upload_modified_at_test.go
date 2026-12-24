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

func (c *uploadWireClient) sendUploadRequest(requestID, fileName, mimeType string, size int, modifiedAt any, includeModifiedAt bool) {
	c.t.Helper()
	message := map[string]any{
		"type":      "file.upload.request",
		"requestId": requestID,
		"fileName":  fileName,
		"mimeType":  mimeType,
		"size":      size,
	}
	if includeModifiedAt {
		message["modifiedAt"] = modifiedAt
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

	client.sendUploadRequest(requestID, "notes.txt", "text/plain", len(body), modifiedAt, true)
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

func waitForFileContent(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		content, err := os.ReadFile(path)
		if err == nil && string(content) == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("uploaded file %s content = %q (err=%v), want %q", path, content, err, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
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
			client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), tc.modifiedAt, true)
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

func TestUploadRequestMissingModifiedAtKeepsFileModTime(t *testing.T) {
	client, home := newUploadWireClient(t)
	const requestID = "req-default-mtime"
	const body = "hello default"

	client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), nil, false)
	accepted := client.readAccepted(requestID)
	uploadID, _ := accepted["uploadId"].(string)
	if uploadID == "" {
		t.Fatalf("accepted upload has no uploadId: %+v", accepted)
	}
	path := filepath.Join(uploadsRoot(home), uploadID, "note.txt")
	client.sendBegin(requestID, "note.txt", "text/plain", "", len(body))
	client.sendChunk(requestID, body)
	waitForFileContent(t, path, body)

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
		t.Fatalf("missing modifiedAt changed file mtime to %s, want default %s", info.ModTime().UTC().Format(time.RFC3339Nano), sentinel.Format(time.RFC3339Nano))
	}
}

func TestUploadReplacementCancelsPreviousAndAppliesNewModifiedAt(t *testing.T) {
	client, home := newUploadWireClient(t)
	const requestID = "req-replaced"
	const oldModifiedAt = "2026-05-02T00:00:00Z"
	const newModifiedAt = "2026-07-03T00:00:00Z"
	const body = "replacement bytes"

	client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), oldModifiedAt, true)
	oldAccepted := client.readAccepted(requestID)
	oldUploadID, _ := oldAccepted["uploadId"].(string)
	if oldUploadID == "" {
		t.Fatalf("old upload has no uploadId: %+v", oldAccepted)
	}
	client.sendBegin(requestID, "note.txt", "text/plain", oldModifiedAt, len(body))
	client.sendChunk(requestID, "partial")

	client.sendUploadRequest(requestID, "note.txt", "text/plain", len(body), newModifiedAt, true)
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
	client.sendUploadRequest(requestID, "note.txt", "text/plain", 4, "2026-05-02T00:00:00Z", true)
	accepted := client.readAccepted(requestID)
	uploadID, _ := accepted["uploadId"].(string)
	if uploadID == "" {
		t.Fatalf("accepted upload has no uploadId: %+v", accepted)
	}
	client.sendUploadRequest(requestID, "note.txt", "text/plain", 4, "not-a-timestamp", true)
	response := client.readUploadResponse(requestID)
	if response["file"] != nil {
		t.Fatalf("invalid replacement reported a file: %+v", response)
	}
	if errText, _ := response["error"].(string); !strings.Contains(errText, "modifiedAt") {
		t.Fatalf("invalid replacement error = %q", errText)
	}
	assertUploadDirEmpty(t, home)
}
