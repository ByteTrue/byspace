package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ByteTrue/byspace/internal/terminal"
)

func uploadServer(t *testing.T) (*Server, frameSink) {
	t.Helper()
	sink := &recordingSink{}
	s := &Server{homeDir: t.TempDir(), connections: map[frameSink]bool{sink: true}}
	t.Cleanup(func() { s.discardSinkUploads(sink) })
	return s, sink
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

	resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{Opcode: terminal.OpcodeFileEnd, RequestID: "req-1"})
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
	resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{Opcode: terminal.OpcodeFileEnd, RequestID: "req-2"})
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

	resp := srv.receiveUploadFrame(sink, &terminal.FileFrame{Opcode: terminal.OpcodeFileEnd, RequestID: "req-set-fail"})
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
	result := s.receiveUploadFrame(sink, &terminal.FileFrame{Opcode: terminal.OpcodeFileEnd, RequestID: "again"})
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
