package server

import (
	"context"
	"sync"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// A binary frame carries only one byte of identity. A connection may resume
// the same terminal at its old address, but a different terminal must get a
// fresh address even if the daemon has recycled its internal slot. Keep only
// the ID after detach, never the old PTY. Server.mu protects the table.
type terminalAddress struct {
	id      string
	binding *terminalBinding
}

type terminalBinding struct {
	claimMu sync.Mutex
	sess    *terminal.Session
	sink    frameSink
	slot    uint8
	access  SessionContext
	ready   chan struct{}
	done    chan struct{}
	stop    func()
	drain   bool // set only by finishTerminal before it runs the detached callbacks
}

// Recheck the admission generation before each frame, including the initial
// attach. Retirement may drain output after the live ID has disappeared.
func (s *Server) sendTerminalFrame(ctx context.Context, b *terminalBinding, frame []byte) error {
	if !s.accessCurrent(b.access) || !s.canObserveTerminal(b.sink, b.sess) {
		return context.Canceled
	}
	return b.sink.SendBinary(ctx, frame)
}

func (s *Server) boundTerminal(sink frameSink, slot uint8) *terminal.Session {
	s.mu.Lock()
	record := s.connectionRegistry.record(sink)
	if record == nil {
		s.mu.Unlock()
		return nil
	}
	b := record.terminals[slot].binding
	if b == nil {
		s.mu.Unlock()
		return nil
	}
	_, live := s.terminalSessionLocked(b.sess.ID)
	active := live == b.sess && len(s.terminalUnsubscribers[sink][b.sess.ID]) != 0
	s.mu.Unlock()
	if !active || !s.accessCurrent(b.access) || !b.access.principal.Authorization().Has("workspace.write") || !s.canObserveTerminal(sink, b.sess) {
		return nil
	}
	return live
}

func (s *Server) bindTerminal(ctx context.Context, sink frameSink, sess *terminal.Session) *terminalBinding {
	access := s.requestSessionContext(ctx, sink)
	if sess == nil || !s.accessCurrent(access) || !s.canObserveTerminal(sink, sess) {
		return nil
	}
	s.releaseTerminalSubscriptions(sink, sess.ID)
	s.mu.Lock()
	defer s.mu.Unlock()
	preferred, live := s.terminalSessionLocked(sess.ID)
	record := s.connectionRegistry.record(sink)
	if live != sess || record == nil || !s.connections[sink] || len(s.terminalUnsubscribers[sink][sess.ID]) != 0 {
		return nil
	}
	if record.terminals == nil {
		record.terminals = make(map[uint8]terminalAddress)
	}
	slot := preferred
	for wire, address := range record.terminals {
		if address.id == sess.ID {
			slot = wire
			break
		}
	}
	if addr, used := record.terminals[slot]; used && addr.id != sess.ID {
		if len(record.terminals) == 256 {
			return nil
		}
		for record.terminals[slot].id != "" {
			slot++
		}
	}
	b := &terminalBinding{sess: sess, sink: sink, slot: slot, access: access, ready: make(chan struct{}), done: make(chan struct{})}
	record.terminals[slot] = terminalAddress{id: sess.ID, binding: b}
	if access.principal.Authorization().Has("workspace.write") {
		terminal.ResumeSizeClaim(sess, sinkOwnerToken(sink), access.revoked)
	}
	s.registerTerminalSubscriptionLocked(sink, sess.ID, func() {
		close(b.done)
		<-b.ready
		if b.stop != nil {
			b.stop()
		}
		b.claimMu.Lock()
		defer b.claimMu.Unlock()
		s.mu.Lock()
		if record.terminals[slot].binding == b {
			record.terminals[slot] = terminalAddress{id: sess.ID}
			s.releaseTerminalBinding(b)
		}
		s.mu.Unlock()
	})
	go func() {
		select {
		case <-access.revoked:
			s.mu.Lock()
			var callbacks []func()
			if record.terminals[slot].binding == b && s.connectionRegistry.record(sink) == record {
				callbacks = s.terminalUnsubscribers[sink][sess.ID]
				delete(s.terminalUnsubscribers[sink], sess.ID)
			}
			s.mu.Unlock()
			for _, stop := range callbacks {
				stop()
			}
		case <-b.done:
		}
	}()
	return b
}

// Called under Server.mu only for the displaced binding. Device claims must
// match both the exact PTY and the connection that acquired them.
func (s *Server) releaseTerminalBinding(b *terminalBinding) {
	terminal.ReleaseDeviceClaimsFor(b.sess, sinkOwnerToken(b.sink), b.access.revoked)
}

// All device controls require a live binding, even when addressed by ID.
// Serialize the check and claim against teardown without holding Server.mu
// across PTY operations.
func (s *Server) applyTerminalControl(b *terminalBinding, message terminalInput) {
	if b == nil {
		return
	}
	b.claimMu.Lock()
	defer b.claimMu.Unlock()
	select {
	case <-b.done:
		return
	default:
	}
	if s.boundTerminal(b.sink, b.slot) != b.sess {
		return
	}
	owner := sinkOwnerToken(b.sink)
	intent := terminal.SizeIntent(message.Intent)
	if message.Type == "palette" {
		b.sess.ApplyPalette(owner, message.DefaultColors, intent)
	} else if message.Type == "resize" && terminal.ValidSize(message.Rows, message.Cols) {
		terminal.ApplySize(b.sess, owner, uint16(message.Rows), uint16(message.Cols), intent)
	}
}

func (s *Server) terminalBindingForID(sink frameSink, id string) *terminalBinding {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record := s.connectionRegistry.record(sink); record != nil {
		for _, address := range record.terminals {
			if address.id == id {
				return address.binding
			}
		}
	}
	return nil
}
