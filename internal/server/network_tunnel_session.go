package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/netguard"
)

const tunnelMaxWindowBytes int64 = 0x7fffffff

type networkTunnelStream struct {
	session *networkTunnelSession
	id      uint32

	// Fields below are guarded by session.mu.
	state            string // "connecting" | "open" | "closed"
	conn             net.Conn
	sendWindow       int64
	recvWindow       int64
	uncreditedRecv   int64
	remoteEnded      bool
	remoteHalfSent   bool
	clientHalfClosed bool

	creditWake  chan struct{}
	inboundCh   chan []byte
	pendingRecv int64
	done        chan struct{}
	cancel      context.CancelFunc
}

type networkTunnelSession struct {
	service     *networkTunnelService
	sink        frameSink
	principalID string
	sessionID   string

	admissionMu sync.Mutex
	admission   *networkTunnelAdmission

	ctx    context.Context
	cancel context.CancelFunc

	mu                    sync.Mutex
	streams               map[uint32]*networkTunnelStream
	connSendWindow        int64
	connRecvWindow        int64
	uncreditedConnRecv    int64
	streamWindowThreshold int64
	connWindowThreshold   int64
	closed                bool

	maxConcurrentStreams int
	maxFramePayloadBytes int
	initialStreamWindow  int64
	initialConnWindow    int64
	connectTimeout       time.Duration
	idleTimeout          time.Duration
	idleCheckInterval    time.Duration
	resolveHost          tunnelHostResolver

	lastInbound atomic.Int64
	onCloseOnce sync.Once
	onClose     func()
}

func newNetworkTunnelSession(service *networkTunnelService, sink frameSink, params struct {
	principalID string
	sessionID   string
	admission   *networkTunnelAdmission
}) *networkTunnelSession {
	opts := service.options
	maxStreams := opts.maxConcurrentStreams
	if maxStreams == 0 {
		maxStreams = networkTunnelMaxConcurrentStreams
	}
	maxPayload := opts.maxFramePayloadBytes
	if maxPayload == 0 {
		maxPayload = networkTunnelMaxDataPayloadBytes
	}
	initialStream := opts.initialStreamWindowBytes
	if initialStream == 0 {
		initialStream = networkTunnelDefaultInitialStreamWindow
	}
	initialConn := opts.initialConnectionWindowBytes
	if initialConn == 0 {
		initialConn = networkTunnelDefaultInitialConnWindow
	}
	connectTimeout := time.Duration(opts.connectTimeoutMs) * time.Millisecond
	if connectTimeout <= 0 {
		connectTimeout = 15 * time.Second
	}
	idleTimeout := time.Duration(opts.idleTimeoutMs) * time.Millisecond
	if idleTimeout == 0 {
		idleTimeout = 45 * time.Second
	}
	idleCheck := time.Duration(opts.idleCheckIntervalMs) * time.Millisecond
	if idleCheck <= 0 {
		idleCheck = 15 * time.Second
		if half := idleTimeout / 3; half < idleCheck {
			idleCheck = half
		}
		if idleCheck < 10*time.Millisecond {
			idleCheck = 10 * time.Millisecond
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var admission *networkTunnelAdmission
	if params.admission != nil {
		copy := *params.admission
		admission = &copy
	}
	var session *networkTunnelSession
	session = &networkTunnelSession{
		service: service, sink: sink, principalID: params.principalID, sessionID: params.sessionID,
		admission: admission, ctx: ctx, cancel: cancel,
		streams:               make(map[uint32]*networkTunnelStream),
		streamWindowThreshold: maxInt64(1, initialStream/4),
		connWindowThreshold:   maxInt64(1, initialConn/4),
		maxConcurrentStreams:  maxStreams,
		maxFramePayloadBytes:  maxPayload,
		initialStreamWindow:   initialStream,
		initialConnWindow:     initialConn,
		connectTimeout:        connectTimeout,
		idleTimeout:           idleTimeout,
		idleCheckInterval:     idleCheck,
		resolveHost:           opts.resolveHost,
		onClose:               func() { service.removeSession(session) },
	}
	session.connSendWindow = initialConn
	session.connRecvWindow = initialConn
	session.lastInbound.Store(time.Now().UnixNano())
	if !session.isClosed() && idleTimeout > 0 {
		go session.idleLoop()
	}
	return session
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (s *networkTunnelSession) currentAdmission() *networkTunnelAdmission {
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	if s.admission == nil {
		return nil
	}
	copy := *s.admission
	return &copy
}

func (s *networkTunnelSession) bindToCredential(credentialID string) {
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	if s.admission != nil && s.admission.Unprotected {
		s.admission = admissionBoundToCredential(s.admission, credentialID)
	}
}

func (s *networkTunnelSession) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *networkTunnelSession) activeStreamCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.streams)
}

func (s *networkTunnelSession) idleLoop() {
	ticker := time.NewTicker(s.idleCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			last := time.Unix(0, s.lastInbound.Load())
			if time.Since(last) >= s.idleTimeout {
				s.close(1001, "Tunnel liveness timeout")
				return
			}
		}
	}
}

func (s *networkTunnelSession) sendReadyHandshake() {
	ready, err := json.Marshal(map[string]any{
		"type":                         "tunnel_ready",
		"maxFramePayloadBytes":         s.maxFramePayloadBytes,
		"initialStreamWindowBytes":     s.initialStreamWindow,
		"initialConnectionWindowBytes": s.initialConnWindow,
	})
	if err != nil {
		s.teardown()
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	if !s.closedNoLock() {
		if err := s.sink.SendText(ctx, string(ready)); err != nil {
			s.teardown()
		}
	}
}

func (s *networkTunnelSession) closedNoLock() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

func (s *networkTunnelSession) sendFrame(frame networkTunnelFrame) bool {
	if s.closedNoLock() {
		return false
	}
	encoded, err := encodeNetworkTunnelFrame(frame)
	if err != nil {
		slog.Warn("failed to encode tunnel frame", "error", err)
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.sink.SendBinary(ctx, encoded); err != nil {
		s.teardown()
		return false
	}
	return true
}

func (s *networkTunnelSession) sendCloseFrame(streamID uint32, reason uint16, message string) {
	s.sendFrame(networkTunnelFrame{Type: "close", StreamID: streamID, Reason: reason, Message: message})
}

func (s *networkTunnelSession) close(code uint16, reason string) {
	s.mu.Lock()
	already := s.closed
	s.mu.Unlock()
	if already {
		return
	}
	s.teardown()
	_ = s.sink.Close(websocket.StatusCode(code), reason)
}

func (s *networkTunnelSession) teardown() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	streams := make([]*networkTunnelStream, 0, len(s.streams))
	for _, stream := range s.streams {
		streams = append(streams, stream)
		stream.state = "closed"
		delete(s.streams, stream.id)
	}
	s.mu.Unlock()
	s.cancel()
	for _, stream := range streams {
		if stream.cancel != nil {
			stream.cancel()
		}
		if stream.conn != nil {
			_ = stream.conn.Close()
		}
	}
	s.onCloseOnce.Do(func() {
		if s.onClose != nil {
			s.onClose()
		}
	})
}

func (s *networkTunnelSession) handlePing(payload []byte) {
	s.sendFrame(networkTunnelFrame{Type: "pong", Payload: payload})
}

func (s *networkTunnelSession) handleBinaryFrame(data []byte) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	s.lastInbound.Store(time.Now().UnixNano())
	frame, err := decodeNetworkTunnelFrame(data)
	if err != nil {
		message := "Invalid tunnel frame"
		if codecErr, ok := err.(*networkTunnelCodecError); ok {
			message = codecErr.message
		}
		slog.Warn("malformed tunnel frame", "error", err)
		s.close(1002, message)
		return
	}
	switch frame.Type {
	case "ping":
		s.handlePing(frame.Payload)
	case "pong":
	case "open":
		go s.handleOpen(frame.StreamID, frame.Host, int(frame.Port))
	case "data":
		s.handleInboundData(frame.StreamID, frame.Data)
	case "window_update":
		s.handleWindowUpdate(frame.StreamID, int64(frame.CreditBytes))
	case "half_close":
		s.handleClientHalfClose(frame.StreamID)
	case "close":
		s.handleClientClose(frame.StreamID)
	case "opened":
		s.close(1002, "Unexpected Opened frame from client")
	}
}

func (s *networkTunnelSession) handleOpen(streamID uint32, host string, port int) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	if _, exists := s.streams[streamID]; exists {
		s.mu.Unlock()
		s.sendCloseFrame(streamID, tunnelCloseProtocolError, fmt.Sprintf("Duplicate streamId %d", streamID))
		return
	}
	if len(s.streams) >= s.maxConcurrentStreams {
		s.mu.Unlock()
		s.sendCloseFrame(streamID, tunnelCloseStreamLimitExceeded, fmt.Sprintf("Max concurrent streams (%d) exceeded", s.maxConcurrentStreams))
		return
	}
	streamCtx, streamCancel := context.WithCancel(s.ctx)
	stream := &networkTunnelStream{
		session: s, id: streamID, state: "connecting",
		sendWindow: s.initialStreamWindow, recvWindow: s.initialStreamWindow,
		creditWake: make(chan struct{}, 1), inboundCh: make(chan []byte, 128),
		done: make(chan struct{}), cancel: streamCancel,
	}
	_ = streamCtx
	s.streams[streamID] = stream
	s.mu.Unlock()

	resolution := resolveAndValidateTunnelDestination(s.ctx, host, port, s.resolveHost)
	if !s.streamActive(stream) {
		return
	}
	if !resolution.OK {
		s.cleanupStream(stream)
		s.sendCloseFrame(streamID, tunnelPolicyReason(resolution.Code), resolution.Message)
		return
	}
	conn, dialErr := s.dialValidatedAddresses(stream, resolution.Addresses, resolution.Port)
	if !s.streamActive(stream) {
		if conn != nil {
			_ = conn.Close()
		}
		return
	}
	if dialErr != nil {
		s.cleanupStream(stream)
		s.sendCloseFrame(streamID, tunnelErrnoReason(dialErr), dialErr.Error())
		return
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetNoDelay(true)
	}
	s.mu.Lock()
	if stream.state != "connecting" || s.closed {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	stream.state = "open"
	stream.conn = conn
	s.mu.Unlock()
	if !s.sendFrame(networkTunnelFrame{Type: "opened", StreamID: streamID, InitialWindowBytes: uint32(s.initialStreamWindow)}) {
		s.cleanupStream(stream)
		return
	}
	go s.tcpReadLoop(stream)
	go s.tcpWriteLoop(stream)
}

func tunnelPolicyReason(code string) uint16 {
	if code == "policy_denied" {
		return tunnelClosePolicyDenied
	}
	if code == "dns_failed" {
		return tunnelCloseDNSFailed
	}
	return tunnelCloseProtocolError
}

func tunnelErrnoReason(err error) uint16 {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return tunnelCloseConnectRefused
	}
	if errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EADDRNOTAVAIL) {
		return tunnelCloseHostUnreachable
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ETIMEDOUT) {
		return tunnelCloseTimeout
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return tunnelCloseReset
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return tunnelCloseDNSFailed
	}
	return tunnelCloseInternalError
}

func (s *networkTunnelSession) streamActive(stream *networkTunnelStream) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && stream.state != "closed" && s.streams[stream.id] == stream
}

func (s *networkTunnelSession) dialValidatedAddresses(stream *networkTunnelStream, addresses []resolvedTunnelAddress, port int) (net.Conn, error) {
	var lastErr error = errors.New("No addresses to dial")
	deadline := time.Now().Add(s.connectTimeout)
	for _, entry := range addresses {
		if !s.streamActive(stream) {
			return nil, errors.New("Stream closed during connect")
		}
		remaining := time.Until(deadline)
		if remaining < 100*time.Millisecond {
			remaining = 100 * time.Millisecond
		}
		dialer := &net.Dialer{Timeout: remaining}
		address := net.JoinHostPort(entry.Address, fmt.Sprintf("%d", port))
		conn, err := netguard.Wrap(dialer.DialContext)(s.ctx, "tcp", address)
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (s *networkTunnelSession) wakeStream(stream *networkTunnelStream) {
	if stream == nil {
		return
	}
	select {
	case stream.creditWake <- struct{}{}:
	default:
	}
}

func (s *networkTunnelSession) tcpReadLoop(stream *networkTunnelStream) {
	buf := make([]byte, s.maxFramePayloadBytes)
	for {
		if !s.streamActive(stream) {
			return
		}
		s.mu.Lock()
		if stream.state != "open" || s.closed {
			s.mu.Unlock()
			return
		}
		budget := int64(s.maxFramePayloadBytes)
		if stream.sendWindow < budget {
			budget = stream.sendWindow
		}
		if s.connSendWindow < budget {
			budget = s.connSendWindow
		}
		s.mu.Unlock()
		if budget <= 0 {
			select {
			case <-stream.creditWake:
				continue
			case <-stream.done:
				return
			case <-s.ctx.Done():
				return
			}
		}
		n, err := stream.conn.Read(buf[:int(budget)])
		if n > 0 {
			s.mu.Lock()
			if stream.state != "open" || s.closed {
				s.mu.Unlock()
				return
			}
			chunk := n
			if int64(chunk) > stream.sendWindow {
				chunk = int(stream.sendWindow)
			}
			if int64(chunk) > s.connSendWindow {
				chunk = int(s.connSendWindow)
			}
			stream.sendWindow -= int64(chunk)
			s.connSendWindow -= int64(chunk)
			s.mu.Unlock()
			payload := append([]byte(nil), buf[:chunk]...)
			if !s.sendFrame(networkTunnelFrame{Type: "data", StreamID: stream.id, Data: payload}) {
				return
			}
			if chunk < n {
				// This read exceeded the connection window as another stream spent credit first.
				// The remainder cannot be dropped on TCP, so fail only this stream.
				s.cleanupStream(stream)
				s.sendCloseFrame(stream.id, tunnelCloseFlowControlError, fmt.Sprintf("Stream %d send window exceeded", stream.id))
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				s.maybeSendRemoteHalfClose(stream)
				return
			}
			if s.ctx.Err() != nil || !s.streamActive(stream) {
				return
			}
			reason := tunnelErrnoReason(err)
			s.cleanupStream(stream)
			s.sendCloseFrame(stream.id, reason, err.Error())
			return
		}
	}
}

func (s *networkTunnelSession) tcpWriteLoop(stream *networkTunnelStream) {
	for {
		select {
		case <-stream.done:
			return
		case <-s.ctx.Done():
			return
		case chunk := <-stream.inboundCh:
			if len(chunk) == 0 {
				continue
			}
			s.mu.Lock()
			conn := stream.conn
			open := stream.state == "open" && !s.closed
			s.mu.Unlock()
			if !open || conn == nil {
				return
			}
			written := 0
			for written < len(chunk) {
				n, err := conn.Write(chunk[written:])
				written += n
				if err != nil {
					if s.ctx.Err() != nil || !s.streamActive(stream) {
						return
					}
					reason := tunnelErrnoReason(err)
					s.cleanupStream(stream)
					s.sendCloseFrame(stream.id, reason, err.Error())
					return
				}
			}
			s.mu.Lock()
			if stream.pendingRecv >= int64(len(chunk)) {
				stream.pendingRecv -= int64(len(chunk))
			} else {
				stream.pendingRecv = 0
			}
			s.mu.Unlock()
			s.creditInboundConsumed(stream, int64(len(chunk)))
		}
	}
}

func (s *networkTunnelSession) creditInboundConsumed(stream *networkTunnelStream, bytes int64) {
	var streamGrant int64
	var connGrant int64
	s.mu.Lock()
	if stream.state == "open" && !s.closed {
		stream.uncreditedRecv += bytes
		if stream.uncreditedRecv >= s.streamWindowThreshold {
			streamGrant = stream.uncreditedRecv
			stream.uncreditedRecv = 0
			stream.recvWindow += streamGrant
		}
	}
	s.uncreditedConnRecv += bytes
	if s.uncreditedConnRecv >= s.connWindowThreshold && !s.closed {
		connGrant = s.uncreditedConnRecv
		s.uncreditedConnRecv = 0
		s.connRecvWindow += connGrant
	}
	s.mu.Unlock()
	if streamGrant > 0 {
		s.sendFrame(networkTunnelFrame{Type: "window_update", StreamID: stream.id, CreditBytes: uint32(streamGrant)})
	}
	if connGrant > 0 {
		s.sendFrame(networkTunnelFrame{Type: "window_update", StreamID: 0, CreditBytes: uint32(connGrant)})
	}
}

func (s *networkTunnelSession) maybeSendRemoteHalfClose(stream *networkTunnelStream) {
	s.mu.Lock()
	if stream.state != "open" || s.closed || stream.remoteHalfSent {
		s.mu.Unlock()
		return
	}
	stream.remoteHalfSent = true
	credit := int64(0)
	if stream.clientHalfClosed {
		credit = s.cleanupStreamLocked(stream)
	}
	s.mu.Unlock()
	s.sendConnectionWindowUpdate(credit)
	s.sendFrame(networkTunnelFrame{Type: "half_close", StreamID: stream.id})
}

func (s *networkTunnelSession) handleInboundData(streamID uint32, data []byte) {
	s.mu.Lock()
	stream, ok := s.streams[streamID]
	if !ok || stream.state != "open" || stream.conn == nil {
		s.mu.Unlock()
		s.sendCloseFrame(streamID, tunnelCloseProtocolError, fmt.Sprintf("Data for unknown or unopened stream %d", streamID))
		return
	}
	if stream.clientHalfClosed {
		credit := s.cleanupStreamLocked(stream)
		s.mu.Unlock()
		s.sendConnectionWindowUpdate(credit)
		s.sendCloseFrame(streamID, tunnelCloseProtocolError, fmt.Sprintf("Data received after HalfClose on stream %d", streamID))
		return
	}
	length := int64(len(data))
	if length > s.connRecvWindow {
		s.mu.Unlock()
		s.close(1008, "Connection receive window exceeded")
		return
	}
	if length > stream.recvWindow {
		credit := s.cleanupStreamLocked(stream)
		s.mu.Unlock()
		s.sendConnectionWindowUpdate(credit)
		s.sendCloseFrame(streamID, tunnelCloseFlowControlError, fmt.Sprintf("Stream %d receive window exceeded", streamID))
		return
	}
	if length == 0 {
		s.mu.Unlock()
		return
	}
	stream.recvWindow -= length
	s.connRecvWindow -= length
	stream.pendingRecv += length
	inboundCh := stream.inboundCh
	done := stream.done
	s.mu.Unlock()
	chunk := append([]byte(nil), data...)
	select {
	case inboundCh <- chunk:
	case <-done:
		// cleanupStreamLocked already returned connection credit for every pending byte,
		// including this chunk, before closing done.
	case <-s.ctx.Done():
	default:
		s.mu.Lock()
		if stream.pendingRecv >= length {
			stream.pendingRecv -= length
		} else {
			stream.pendingRecv = 0
		}
		s.connRecvWindow += length
		s.mu.Unlock()
		s.sendConnectionWindowUpdate(length)
		s.sendCloseFrame(streamID, tunnelCloseFlowControlError, fmt.Sprintf("Stream %d inbound queue full", streamID))
	}
}

func (s *networkTunnelSession) handleWindowUpdate(streamID uint32, credit int64) {
	if streamID == 0 {
		s.mu.Lock()
		if s.connSendWindow+credit > tunnelMaxWindowBytes {
			s.mu.Unlock()
			s.close(1008, "Connection send window overflow")
			return
		}
		s.connSendWindow += credit
		streams := make([]*networkTunnelStream, 0, len(s.streams))
		for _, stream := range s.streams {
			streams = append(streams, stream)
		}
		s.mu.Unlock()
		for _, stream := range streams {
			s.wakeStream(stream)
		}
		return
	}
	s.mu.Lock()
	stream, ok := s.streams[streamID]
	if !ok || stream.state != "open" {
		s.mu.Unlock()
		return
	}
	if stream.sendWindow+credit > tunnelMaxWindowBytes {
		returned := s.cleanupStreamLocked(stream)
		s.mu.Unlock()
		s.sendConnectionWindowUpdate(returned)
		s.sendCloseFrame(streamID, tunnelCloseFlowControlError, fmt.Sprintf("Stream %d send window overflow", streamID))
		return
	}
	stream.sendWindow += credit
	s.mu.Unlock()
	s.wakeStream(stream)
}

func (s *networkTunnelSession) handleClientHalfClose(streamID uint32) {
	s.mu.Lock()
	stream, ok := s.streams[streamID]
	if !ok || stream.state != "open" || stream.conn == nil {
		s.mu.Unlock()
		return
	}
	if stream.clientHalfClosed {
		s.mu.Unlock()
		return
	}
	stream.clientHalfClosed = true
	conn := stream.conn
	credit := int64(0)
	if stream.remoteHalfSent {
		credit = s.cleanupStreamLocked(stream)
	}
	s.mu.Unlock()
	s.sendConnectionWindowUpdate(credit)
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.CloseWrite()
	}
}

func (s *networkTunnelSession) handleClientClose(streamID uint32) {
	s.mu.Lock()
	stream, ok := s.streams[streamID]
	credit := int64(0)
	if ok {
		credit = s.cleanupStreamLocked(stream)
	}
	s.mu.Unlock()
	s.sendConnectionWindowUpdate(credit)
}

func (s *networkTunnelSession) cleanupStream(stream *networkTunnelStream) {
	s.mu.Lock()
	credit := s.cleanupStreamLocked(stream)
	s.mu.Unlock()
	s.sendConnectionWindowUpdate(credit)
}

func (s *networkTunnelSession) sendConnectionWindowUpdate(credit int64) {
	if credit <= 0 {
		return
	}
	s.sendFrame(networkTunnelFrame{Type: "window_update", StreamID: 0, CreditBytes: uint32(credit)})
}

// cleanupStreamLocked closes a stream and returns the connection receive-window credit that had
// been reserved for its queued inbound bytes. Callers must send the returned credit to the peer
// with sendConnectionWindowUpdate after unlocking so a closed stream does not shrink the shared
// connection window.
func (s *networkTunnelSession) cleanupStreamLocked(stream *networkTunnelStream) int64 {
	if stream.state == "closed" {
		return 0
	}
	stream.state = "closed"
	returned := stream.pendingRecv
	if returned > 0 {
		s.connRecvWindow += returned
		stream.pendingRecv = 0
	}
	delete(s.streams, stream.id)
	if stream.done != nil {
		select {
		case <-stream.done:
		default:
			close(stream.done)
		}
	}
	if stream.cancel != nil {
		stream.cancel()
	}
	if stream.conn != nil {
		_ = stream.conn.Close()
		stream.conn = nil
	}
	return returned
}

func (s *networkTunnelSession) status() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return map[string]any{
		"principalId":   s.principalID,
		"sessionId":     s.sessionID,
		"activeStreams": len(s.streams),
		"closed":        s.closed,
	}
}
