package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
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
// JSON message would be a third larger and would have to be assembled in memory first. The required
// modifiedAt string sets the completed file's mtime; an empty string keeps the filesystem default.
//
// Disconnect releases partial files immediately. The timer covers a client that stays
// connected but stops sending bytes.

// StaleUploadTimeout bounds how long an upload may sit without a frame.
const StaleUploadTimeout = 10 * time.Minute

type uploadKey struct {
	sink      frameSink
	requestID string
}

// pendingUpload is one in-flight transfer.
type pendingUpload struct {
	key        uploadKey
	id         string
	fileName   string
	mimeType   string
	declared   int64
	modifiedAt *time.Time
	path       string
	received   int64
	file       *os.File
	timer      *time.Timer
	// ready is guarded by Server.mu. A ready upload's file is finalized but still
	// owned by its connection until the final response is delivered.
	ready bool
	mu    sync.Mutex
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
		return nil, fmt.Errorf("invalid modifiedAt: expected an RFC3339 timestamp")
	}
	if parsed.Before(minUploadModifiedAt) || parsed.After(maxUploadModifiedAt) {
		return nil, fmt.Errorf("modifiedAt is out of range")
	}
	return &parsed, nil
}

// Disconnect, eviction and shutdown all retire the connection before discarding
// its partial files. File operations never run under the connection registry lock.
func (s *Server) discardSinkUploads(sink frameSink) {
	s.mu.Lock()
	var abandoned []*pendingUpload
	for key, upload := range s.pendingUploads {
		if key.sink == sink {
			delete(s.pendingUploads, key)
			abandoned = append(abandoned, upload)
		}
	}
	s.mu.Unlock()
	for _, upload := range abandoned {
		discardUpload(upload)
	}
}

func isFlowControlledHostUpload(sink frameSink) bool {
	channelSink, ok := sink.(*hostChannelSink)
	return ok && channelSink.channel.flow != nil
}

func (s *Server) cancelPendingUpload(key uploadKey) {
	s.mu.Lock()
	previous := s.pendingUploads[key]
	if isFlowControlledHostUpload(key.sink) && previous != nil && previous.ready {
		previous = nil
	} else {
		delete(s.pendingUploads, key)
	}
	s.mu.Unlock()
	if previous != nil {
		discardUpload(previous)
	}
}

// beginUpload registers a transfer and creates its staging file.
func (s *Server) beginUpload(sink frameSink, requestID, fileName, mimeType string, size int64, modifiedAt string) (*pendingUpload, error) {
	if strings.TrimSpace(requestID) == "" {
		return nil, fmt.Errorf("upload request id is required")
	}
	key := uploadKey{sink, requestID}
	parsedModifiedAt, err := parseUploadModifiedAt(modifiedAt)
	if err != nil {
		s.cancelPendingUpload(key)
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
		s.cancelPendingUpload(key)
		slog.Warn("create upload directory", "error", err)
		return nil, fmt.Errorf("could not create upload staging file")
	}
	path := filepath.Join(dir, safeName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.RemoveAll(dir)
		s.cancelPendingUpload(key)
		slog.Warn("open upload staging file", "error", err)
		return nil, fmt.Errorf("could not create upload staging file")
	}

	upload := &pendingUpload{
		key: key, id: uploadID, fileName: safeName,
		mimeType: mimeType, declared: size, modifiedAt: parsedModifiedAt, path: path, file: file,
	}
	expire := func() {
		if !s.registerBackgroundGoroutine() {
			return
		}
		defer s.bgWg.Done()
		s.expireUpload(upload)
	}
	s.mu.Lock()
	if s.closing || !s.connections[sink] {
		s.mu.Unlock()
		discardUpload(upload)
		return nil, fmt.Errorf("upload connection closed")
	}
	if s.pendingUploads == nil {
		s.pendingUploads = make(map[uploadKey]*pendingUpload)
	}
	upload.timer = time.AfterFunc(StaleUploadTimeout, expire)
	// Completion takes upload.mu first. Never wait for the file under s.mu.
	previous := s.pendingUploads[key]
	if isFlowControlledHostUpload(key.sink) && previous != nil && previous.ready {
		s.mu.Unlock()
		discardUpload(upload)
		return nil, fmt.Errorf("upload request is already completing")
	}
	s.pendingUploads[key] = upload
	s.mu.Unlock()
	if previous != nil {
		discardUpload(previous)
	}
	return upload, nil
}

// The current attempt alone can reply to this request or claim its partial file.
func (s *Server) takeUpload(upload *pendingUpload) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingUploads[upload.key] != upload {
		return false
	}
	delete(s.pendingUploads, upload.key)
	return true
}

func (s *Server) abandonUpload(upload *pendingUpload) {
	if s.takeUpload(upload) {
		discardUpload(upload)
	}
}

// expireUpload discards a transfer that stopped receiving frames while still streaming.
// A ready upload is waiting for its response, not another frame, so the stale timer does not own it.
func (s *Server) expireUpload(upload *pendingUpload) {
	s.mu.Lock()
	if s.pendingUploads[upload.key] != upload || upload.ready {
		s.mu.Unlock()
		return
	}
	delete(s.pendingUploads, upload.key)
	s.mu.Unlock()
	discardUpload(upload)
}

// uploadFrameReply pairs a final response with the upload whose staging directory it describes.
type uploadFrameReply struct {
	upload   *pendingUpload
	response map[string]any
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

// receiveUploadFrame holds the file lock only while processing bytes, never
// during delivery. A second frame may have arrived before FileEnd finished.
func (s *Server) receiveUploadFrame(sink frameSink, frame *terminal.FileFrame) *uploadFrameReply {
	s.mu.Lock()
	upload := s.pendingUploads[uploadKey{sink, frame.RequestID}]
	s.mu.Unlock()
	if upload == nil {
		return nil
	}
	upload.mu.Lock()
	defer upload.mu.Unlock()
	s.mu.Lock()
	if s.pendingUploads[upload.key] != upload || upload.ready {
		s.mu.Unlock()
		return nil
	}
	upload.timer.Reset(StaleUploadTimeout)
	s.mu.Unlock()

	switch frame.Opcode {
	case terminal.OpcodeFileBegin:
		// The metadata frame confirms the transfer is starting; the file is already open.
		return nil
	case terminal.OpcodeFileChunk:
		if upload.file == nil {
			return s.failUpload(upload, "upload was already closed")
		}
		if total := upload.received + int64(len(frame.Payload)); total > upload.declared {
			return s.failUpload(upload, fmt.Sprintf("upload incomplete: received %d of %d bytes", total, upload.declared))
		}
		n, err := upload.file.Write(frame.Payload)
		if err != nil {
			slog.Warn("write upload staging file", "error", err)
			return s.failUpload(upload, "could not write upload staging file")
		}
		upload.received += int64(n)
		return nil
	default:
		return s.finishUpload(upload)
	}
}

// finishUpload closes the staging file and reports the uploaded file.
func (s *Server) finishUpload(upload *pendingUpload) *uploadFrameReply {
	requestID := upload.key.requestID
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
	if finalizeErr != nil {
		slog.Warn("finish upload", "error", finalizeErr)
		return s.failUpload(upload, "could not finish upload")
	}
	if upload.received != upload.declared {
		return s.failUpload(upload, fmt.Sprintf("upload incomplete: received %d of %d bytes", upload.received, upload.declared))
	}
	if upload.modifiedAt != nil {
		if err := os.Chtimes(upload.path, *upload.modifiedAt, *upload.modifiedAt); err != nil {
			slog.Warn("set upload modified time", "error", err)
			return s.failUpload(upload, "could not set upload modified time")
		}
	}
	// Do not publish a file replaced or disconnected during finalization. A ready upload stays
	// registered until its final response is delivered, so disconnect or a failed send can
	// release it and a replacement with the same request id can cancel it.
	s.mu.Lock()
	if upload.ready || s.pendingUploads[upload.key] != upload {
		s.mu.Unlock()
		return nil
	}
	upload.ready = true
	upload.timer.Stop()
	s.mu.Unlock()
	return &uploadFrameReply{upload: upload, response: map[string]any{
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
	}}
}

// failUpload reports a write failure and cleans up.
func (s *Server) failUpload(upload *pendingUpload, message string) *uploadFrameReply {
	if upload.file != nil {
		_ = upload.file.Close()
		upload.file = nil
	}
	if !s.takeUpload(upload) {
		return nil
	}
	upload.timer.Stop()
	_ = os.RemoveAll(filepath.Dir(upload.path))
	return &uploadFrameReply{upload: upload, response: map[string]any{"requestId": upload.key.requestID, "file": nil, "error": message}}
}

func (s *Server) deliverUploadFrameReply(ctx context.Context, sink frameSink, reply *uploadFrameReply) {
	deliver := func(deliveryCtx context.Context) {
		if err := s.sendSessionMsg(deliveryCtx, sink, "file.upload.response", reply.response); err != nil {
			s.abandonUpload(reply.upload)
		} else {
			s.takeUpload(reply.upload) // Delivery transfers ownership to the client.
		}
	}

	if !isFlowControlledHostUpload(sink) {
		deliver(ctx)
		return
	}
	if !s.beginInboundHandler() {
		s.abandonUpload(reply.upload)
		return
	}
	channelSink, _ := sink.(*hostChannelSink)
	channel := channelSink.channel
	channel.mu.Lock()
	deliveryCtx := ctx
	if channel.inbound != nil {
		deliveryCtx = channel.inbound.rpcCtx
	}
	channel.mu.Unlock()
	go func() {
		defer s.inboundHandlers.Done()
		deliver(deliveryCtx)
	}()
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
