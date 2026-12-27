package server

import (
	"context"
	"strings"
	"sync"
)

const (
	// A flow-controlled host channel bounds both retained payload bytes and pending frame metadata.
	hostLinkChannelMaxPendingBytes  int64 = 32 * 1024 * 1024
	hostLinkChannelMaxPendingFrames       = 4096
	// All channels multiplexed over one physical host link share this pending-byte window.
	hostLinkSharedMaxPendingBytes int64 = 256 * 1024 * 1024
	// The physical link keeps control-frame headroom below its hard 64 MiB output bound.
	hostLinkParentOutputLimitBytes int64 = 64*1024*1024 - 65_536
)

type hostLinkFlowEntry struct {
	sequence uint64
	bytes    int64
	done     chan struct{}
	ok       bool
	release  func()
}

type hostLinkChannelFlow struct {
	mu            sync.Mutex
	closed        bool
	bytes         int64
	sequence      uint64
	pending       map[uint64]*hostLinkFlowEntry
	reserveShared func(bytes int64) (func(), bool)
}

func newHostLinkChannelFlow(reserveShared func(int64) (func(), bool)) *hostLinkChannelFlow {
	return &hostLinkChannelFlow{
		pending:       make(map[uint64]*hostLinkFlowEntry),
		reserveShared: reserveShared,
	}
}

func (f *hostLinkChannelFlow) reserve(bytes int64) (*hostLinkFlowEntry, *hostError) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil, newHostError("host_offline", "Host channel closed")
	}
	// Bound both payload retention and metadata for a producer of tiny frames.
	if f.bytes+bytes > hostLinkChannelMaxPendingBytes || len(f.pending) >= hostLinkChannelMaxPendingFrames {
		return nil, newHostError("resource_limit", "Host channel output limit reached")
	}
	var release func()
	if f.reserveShared != nil {
		var ok bool
		release, ok = f.reserveShared(bytes)
		if !ok {
			return nil, newHostError("resource_limit", "Host channel output limit reached")
		}
	}
	f.bytes += bytes
	f.sequence++
	entry := &hostLinkFlowEntry{
		sequence: f.sequence,
		bytes:    bytes,
		done:     make(chan struct{}),
		release:  release,
	}
	f.pending[entry.sequence] = entry
	return entry, nil
}

func (f *hostLinkChannelFlow) wait(entry *hostLinkFlowEntry, closed <-chan struct{}, ctx context.Context) error {
	settled := func() error {
		f.mu.Lock()
		ok := entry.ok
		f.mu.Unlock()
		if ok {
			return nil
		}
		return newHostError("host_offline", "Host channel closed")
	}
	select {
	case <-entry.done:
		return settled()
	case <-closed:
		return newHostError("host_offline", "Host channel closed")
	case <-ctx.Done():
		select {
		case <-entry.done:
			return settled()
		default:
		}
		f.cancel(entry)
		return ctx.Err()
	}
}

func (f *hostLinkChannelFlow) acknowledge(sequence uint64) {
	f.mu.Lock()
	entry := f.pending[sequence]
	var release func()
	if entry != nil {
		delete(f.pending, sequence)
		f.bytes -= entry.bytes
		entry.ok = true
		release = entry.release
		entry.release = nil
	}
	f.mu.Unlock()
	if entry == nil {
		return
	}
	if release != nil {
		release()
	}
	close(entry.done)
}

func (f *hostLinkChannelFlow) cancel(entry *hostLinkFlowEntry) {
	if entry == nil {
		return
	}
	f.mu.Lock()
	removed := f.pending[entry.sequence] == entry
	var release func()
	if removed {
		delete(f.pending, entry.sequence)
		f.bytes -= entry.bytes
		entry.ok = false
		release = entry.release
		entry.release = nil
	}
	f.mu.Unlock()
	if !removed {
		return
	}
	if release != nil {
		release()
	}
	close(entry.done)
}

func (f *hostLinkChannelFlow) close() {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return
	}
	f.closed = true
	entries := make([]*hostLinkFlowEntry, 0, len(f.pending))
	for _, entry := range f.pending {
		entry.ok = false
		entries = append(entries, entry)
	}
	f.pending = make(map[uint64]*hostLinkFlowEntry)
	f.bytes = 0
	f.mu.Unlock()
	for _, entry := range entries {
		if entry.release != nil {
			entry.release()
			entry.release = nil
		}
		close(entry.done)
	}
}

func (s *Server) reserveHostLinkShared(parent frameSink, bytes int64) (func(), bool) {
	if bytes > hostLinkSharedMaxPendingBytes {
		return nil, false
	}
	s.hostLinkFlowMu.Lock()
	if s.hostLinkFlowBytes == nil {
		s.hostLinkFlowBytes = make(map[frameSink]int64)
	}
	current := s.hostLinkFlowBytes[parent]
	if current+bytes > hostLinkSharedMaxPendingBytes {
		s.hostLinkFlowMu.Unlock()
		return nil, false
	}
	s.hostLinkFlowBytes[parent] = current + bytes
	s.hostLinkFlowMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.hostLinkFlowMu.Lock()
			remaining := s.hostLinkFlowBytes[parent] - bytes
			if remaining <= 0 {
				delete(s.hostLinkFlowBytes, parent)
			} else {
				s.hostLinkFlowBytes[parent] = remaining
			}
			s.hostLinkFlowMu.Unlock()
		})
	}, true
}

func (s *Server) reserveHostLinkOutput(parent frameSink, bytes int64) (func(), bool) {
	buffered, known := sinkBuffered(parent)
	s.hostLinkOutputMu.Lock()
	if s.hostLinkOutputBytes == nil {
		s.hostLinkOutputBytes = make(map[frameSink]int64)
	}
	reserved := s.hostLinkOutputBytes[parent]
	outstanding := reserved
	if known && buffered > outstanding {
		outstanding = buffered
	}
	if outstanding+bytes > hostLinkParentOutputLimitBytes {
		s.hostLinkOutputMu.Unlock()
		return nil, false
	}
	s.hostLinkOutputBytes[parent] = reserved + bytes
	s.hostLinkOutputMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.hostLinkOutputMu.Lock()
			remaining := s.hostLinkOutputBytes[parent] - bytes
			if remaining <= 0 {
				delete(s.hostLinkOutputBytes, parent)
			} else {
				s.hostLinkOutputBytes[parent] = remaining
			}
			s.hostLinkOutputMu.Unlock()
		})
	}, true
}

// encodeURIComponent matches JavaScript's encodeURIComponent for source identity segments.
func encodeURIComponent(value string) string {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '!', c == '~', c == '*', c == '\'', c == '(', c == ')':
			b.WriteByte(c)
		default:
			const hexDigits = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0x0f])
		}
	}
	return b.String()
}

func computeHostSourceID(principal string, routed bool, producer *producerIdentity) string {
	if routed && producer != nil && producer.ServerID != "" && producer.SourceID != "" {
		return "route:" + encodeURIComponent(principal) + ":" + encodeURIComponent(producer.ServerID) + ":" + encodeURIComponent(producer.SourceID)
	}
	return principal
}
