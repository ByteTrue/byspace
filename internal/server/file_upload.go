package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// Chunked file uploads, ported from server/file-upload.
//
// `file.upload.request` carries only metadata: name, mime, size, modifiedAt. The bytes arrive as
// binary FileBegin/FileChunk/FileEnd frames on the same socket, because a base64 blob inside a
// JSON message would be a third larger and would have to be assembled in memory first. A supplied
// modifiedAt sets the completed file's mtime; an absent/empty value keeps the filesystem default.
//
// A half-finished upload is abandoned on a timer: a client that closes the tab mid-transfer must
// not leave a growing directory behind forever.

// StaleUploadTimeout bounds how long an upload may sit without a frame.
const StaleUploadTimeout = 10 * time.Minute

// pendingUpload is one in-flight transfer.
type pendingUpload struct {
	requestID  string
	id         string
	fileName   string
	mimeType   string
	declared   int64
	modifiedAt *time.Time
	path       string
	received   int64
	file       *os.File
	timer      *time.Timer
	mu         sync.Mutex
}

// os.Chtimes converts file times through UnixNano, which is only defined for
// this range; outside it the timestamp wraps and lands on a different date.
var (
	minUploadModifiedAt = time.Unix(0, -1<<63).UTC()
	maxUploadModifiedAt = time.Unix(0, 1<<63-1).UTC()
)

func parseUploadModifiedAt(raw string) (*time.Time, error) {
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return nil, fmt.Errorf("invalid modifiedAt %q: %w", raw, err)
	}
	if parsed.Before(minUploadModifiedAt) || parsed.After(maxUploadModifiedAt) {
		return nil, fmt.Errorf("modifiedAt %q is out of range", raw)
	}
	return &parsed, nil
}

// cancelPendingUpload removes and discards a previous attempt for the same request id.
func (s *Server) cancelPendingUpload(requestID string) {
	if requestID == "" {
		return
	}
	s.mu.Lock()
	previous := s.pendingUploads[requestID]
	s.mu.Unlock()
	if previous != nil {
		s.abandonUpload(requestID, previous)
	}
}

// beginUpload registers a transfer and creates its staging file.
func (s *Server) beginUpload(requestID, fileName, mimeType string, size int64, modifiedAt string) (*pendingUpload, error) {
	if strings.TrimSpace(requestID) == "" {
		return nil, fmt.Errorf("upload request id is required")
	}
	parsedModifiedAt, err := parseUploadModifiedAt(modifiedAt)
	if err != nil {
		s.cancelPendingUpload(requestID)
		return nil, err
	}
	safeName := sanitizeUploadFileName(fileName)
	if safeName == "" {
		safeName = "upload.bin"
	}
	var idBytes [8]byte
	_, _ = rand.Read(idBytes[:])
	uploadID := "up_" + hex.EncodeToString(idBytes[:])

	dir := filepath.Join(s.homeDir, "uploads", uploadID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.cancelPendingUpload(requestID)
		return nil, err
	}
	path := filepath.Join(dir, safeName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.cancelPendingUpload(requestID)
		return nil, err
	}

	upload := &pendingUpload{
		requestID: requestID, id: uploadID, fileName: safeName,
		mimeType: mimeType, declared: size, modifiedAt: parsedModifiedAt, path: path, file: file,
	}
	upload.timer = time.AfterFunc(StaleUploadTimeout, func() {
		s.abandonUpload(requestID, upload)
	})

	s.mu.Lock()
	if s.pendingUploads == nil {
		s.pendingUploads = make(map[string]*pendingUpload)
	}
	// Detach first: completion holds upload.mu before consulting s.mu. Never
	// wait for an upload while holding the registry lock in the reverse order.
	previous := s.pendingUploads[requestID]
	s.pendingUploads[requestID] = upload
	s.mu.Unlock()
	if previous != nil {
		discardUpload(previous)
	}
	return upload, nil
}

func (s *Server) abandonUpload(requestID string, upload *pendingUpload) {
	s.mu.Lock()
	current := s.pendingUploads[requestID] == upload
	if current {
		delete(s.pendingUploads, requestID)
	}
	s.mu.Unlock()
	if current {
		discardUpload(upload)
	}
}

func discardUpload(upload *pendingUpload) {
	if upload.timer != nil {
		upload.timer.Stop()
	}
	upload.mu.Lock()
	if upload.file != nil {
		_ = upload.file.Close()
		upload.file = nil
	}
	upload.mu.Unlock()
	_ = os.RemoveAll(filepath.Dir(upload.path))
}

// receiveUploadFrame applies one frame and returns a response message when the transfer
// completes.
func (s *Server) receiveUploadFrame(frame *terminal.FileFrame) map[string]any {
	s.mu.Lock()
	upload, exists := s.pendingUploads[frame.RequestID]
	if exists && upload.timer != nil {
		upload.timer.Reset(StaleUploadTimeout)
	}
	s.mu.Unlock()
	if !exists {
		// A frame for an unknown request arrives after the client gave up; dropping it keeps a
		// stale socket from resurrecting an abandoned upload.
		return nil
	}

	upload.mu.Lock()
	defer upload.mu.Unlock()

	switch frame.Opcode {
	case terminal.OpcodeFileBegin:
		// The metadata frame confirms the transfer is starting; the file is already open.
		return nil
	case terminal.OpcodeFileChunk:
		if upload.file == nil {
			return s.failUpload(frame.RequestID, upload, "upload was already closed")
		}
		n, err := upload.file.Write(frame.Payload)
		if err != nil {
			return s.failUpload(frame.RequestID, upload, err.Error())
		}
		upload.received += int64(n)
		return nil
	default:
		return s.finishUpload(frame.RequestID, upload)
	}
}

// finishUpload closes the staging file and reports the uploaded file.
func (s *Server) finishUpload(requestID string, upload *pendingUpload) map[string]any {
	var finalizeErr error
	if upload.file != nil {
		if err := upload.file.Sync(); err != nil {
			finalizeErr = fmt.Errorf("sync uploaded file: %w", err)
		}
		if err := upload.file.Close(); err != nil && finalizeErr == nil {
			finalizeErr = fmt.Errorf("close uploaded file: %w", err)
		}
		upload.file = nil
	}
	s.mu.Lock()
	if s.pendingUploads[requestID] != upload {
		s.mu.Unlock()
		return nil
	}
	delete(s.pendingUploads, requestID)
	s.mu.Unlock()
	if upload.timer != nil {
		upload.timer.Stop()
	}

	if finalizeErr != nil {
		_ = os.RemoveAll(filepath.Dir(upload.path))
		return map[string]any{"requestId": requestID, "file": nil, "error": finalizeErr.Error()}
	}

	// A short write relative to the declared size means the client died mid-transfer; reporting
	// success would hand the user a truncated file with no indication.
	if upload.declared > 0 && upload.received != upload.declared {
		_ = os.RemoveAll(filepath.Dir(upload.path))
		return map[string]any{
			"requestId": requestID,
			"file":      nil,
			"error":     fmt.Sprintf("upload incomplete: received %d of %d bytes", upload.received, upload.declared),
		}
	}

	if upload.modifiedAt != nil {
		if err := os.Chtimes(upload.path, *upload.modifiedAt, *upload.modifiedAt); err != nil {
			_ = os.RemoveAll(filepath.Dir(upload.path))
			return map[string]any{
				"requestId": requestID,
				"file":      nil,
				"error":     fmt.Sprintf("could not set upload modified time: %v", err),
			}
		}
	}

	return map[string]any{
		"requestId": requestID,
		"file": map[string]any{
			"type":     "uploaded_file",
			"id":       upload.id,
			"fileName": upload.fileName,
			"mimeType": upload.mimeType,
			"size":     upload.received,
			"path":     upload.path,
		},
		"error": nil,
	}
}

// failUpload reports a write failure and cleans up.
func (s *Server) failUpload(requestID string, upload *pendingUpload, message string) map[string]any {
	if upload.file != nil {
		_ = upload.file.Close()
		upload.file = nil
	}
	s.mu.Lock()
	if s.pendingUploads[requestID] != upload {
		s.mu.Unlock()
		return nil
	}
	delete(s.pendingUploads, requestID)
	s.mu.Unlock()
	if upload.timer != nil {
		upload.timer.Stop()
	}
	_ = os.RemoveAll(filepath.Dir(upload.path))
	return map[string]any{"requestId": requestID, "file": nil, "error": message}
}

// sanitizeUploadFileName strips anything that would escape the staging directory.
//
// The name comes from the client and becomes a path component; a value containing separators or
// `..` would write outside `$BYSPACE_HOME/uploads`.
func sanitizeUploadFileName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "." || base == ".." || base == string(filepath.Separator) {
		return ""
	}
	// Control characters are not a filename; they also break the JSON round trip.
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, base)
}
