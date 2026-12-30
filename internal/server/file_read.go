package server

import (
	"context"
	"errors"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
	"github.com/ByteTrue/byspace/internal/workspace"
)

const previewWindow = 512 << 10

// The receiver acknowledges a complete window (or the last short window).
// No producer goroutine or unbounded transport queue sits ahead of this wait.
type fileRead struct {
	key        fileRequestKey
	ctx        context.Context
	connection context.Context
	cancel     context.CancelFunc
	ack        chan uint32
	sent, size int64
	allowed    func() bool
	session    SessionContext
	server     *Server
}

func (s *Server) canReadFile(sink frameSink, cwd, path string) bool {
	if !s.authorizationForSink(sink).AllowsInbound("file.explorer.request") {
		return false
	}
	scope := s.scopeCheckerForSink(sink)
	return scope == nil || scope.allowsFile(cwd, path)
}

func (s *Server) fileReadProgress(sink frameSink, id string, offset uint32) {
	s.mu.Lock()
	r := s.fileReads[fileRequestKey{sink, id}]
	s.mu.Unlock()
	if r == nil {
		return
	}
	if offset != 0 {
		select {
		case r.ack <- offset:
			return
		default:
		}
	}
	r.cancel()
}

func (s *Server) readWindowed(ctx context.Context, sink frameSink, id, cwd, path string, limit int, digest string) (*workspace.FileContent, error) {
	session := s.requestSessionContext(ctx, sink)
	if !s.accessCurrent(session) {
		return nil, errors.New("Access denied")
	}
	key := fileRequestKey{sink, id}
	s.mu.Lock()
	if s.fileReads == nil {
		s.fileReads = make(map[fileRequestKey]*fileRead)
	}
	active := 0
	for k := range s.fileReads {
		if k.sink == sink {
			active++
		}
	}
	if active >= 4 || s.fileReads[key] != nil || len(id) == 0 || len(id) > 255 {
		s.mu.Unlock()
		return nil, errors.New("File read unavailable. Please retry.")
	}
	readCtx, cancel := context.WithCancel(ctx)
	r := &fileRead{
		key: key, connection: ctx, ctx: readCtx, cancel: cancel, ack: make(chan uint32, 1),
		server: s, session: session,
		allowed: func() bool { return s.canReadFile(sink, cwd, path) && s.accessCurrent(session) },
	}
	s.fileReads[key] = r
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.fileReads, key)
		s.mu.Unlock()
	}()
	fc, err := workspace.ReadPreview(readCtx, cwd, path, limit, digest, r)
	if err != nil {
		return nil, err
	}
	if !r.allowed() {
		return nil, errors.New("Access denied")
	}
	if fc != nil {
		return fc, readCtx.Err()
	}
	end, err := terminal.EncodeFileEnd(id)
	if err != nil {
		return nil, err
	}
	return nil, r.send(end)
}

func (r *fileRead) send(frame []byte) error {
	// Order each frame against access changes, never holding delivery while
	// waiting for the client to acknowledge a window.
	entry := r.server.connectionRegistry.record(r.key.sink)
	if entry == nil {
		return context.Canceled
	}
	select {
	case entry.delivery <- struct{}{}:
		defer func() { <-entry.delivery }()
	case <-r.session.revoked:
		return errors.New("Access denied")
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
	if !r.server.accessCurrent(r.session) {
		return errors.New("Access denied")
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	// Cancelling an in-progress WebSocket write would close the shared socket.
	return r.key.sink.SendBinary(r.connection, frame)
}

func (r *fileRead) Begin(fc workspace.FileContent) error {
	if !r.allowed() {
		return errors.New("Access denied")
	}
	r.size = fc.Size
	encoding := "utf-8"
	if fc.Kind == "image" {
		encoding = "binary"
	}
	frame, err := terminal.EncodeFileBegin(r.key.id, terminal.FileBeginMetadata{
		Mime: fc.MimeType, Encoding: encoding, Size: fc.Size, ModifiedAt: fc.ModifiedAt, Revision: fc.Revision, FileName: fc.Path,
	})
	if err != nil {
		return err
	}
	return r.send(frame)
}

func (r *fileRead) Chunk(block []byte) error {
	if r.sent%previewWindow == 0 && !r.allowed() {
		return errors.New("Access denied")
	}
	frame, err := terminal.EncodeFileChunk(r.key.id, block)
	if err != nil {
		return err
	}
	if err = r.send(frame); err != nil {
		return err
	}
	r.sent += int64(len(block))
	if r.sent%previewWindow != 0 && r.sent != r.size {
		return nil
	}
	select {
	case <-r.session.revoked:
		return errors.New("Access denied")
	case <-r.ctx.Done():
		return r.ctx.Err()
	case <-time.After(20 * time.Second):
		return errors.New("File read timed out")
	case offset := <-r.ack:
		if int64(offset) != r.sent {
			return errors.New("Invalid file read acknowledgement")
		}
		return nil
	}
}
