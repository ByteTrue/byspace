package server

import (
	"context"
	"fmt"
	"sync"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// Managed scripts have their own waiter and deliberately retain their results.
func (s *Server) watchTerminal(sess *terminal.Session) {
	go func() {
		<-sess.Exited()
		s.mu.Lock()
		slot, current := s.terminalSessionLocked(sess.ID)
		if s.closing || current != sess {
			s.mu.Unlock()
			return
		}
		if sess.ManagedByWorker() && sess.ExitCode() == nil {
			s.lostTerminals = append(s.lostTerminals, terminalTab(sess))
		}
		pending := s.detachTerminalLocked(slot, sess)
		s.mu.Unlock()
		_ = s.waitTerminalClose(pending)
	}()
}

func (s *Server) canObserveTerminal(sink frameSink, sess *terminal.Session) bool {
	if !s.authorizationForSink(sink).Has("workspace.read") {
		return false
	}
	checker := s.scopeCheckerForSink(sink)
	return checker == nil || checker.allowsTerminalFields(sess.ID, sess.WorkspaceID, sess.Cwd)
}

// One successful close owns fan-out, including when concurrent killers join it.
// Drain independently so a slow socket cannot hold up another viewer's exit.
func (s *Server) finishTerminal(sess *terminal.Session) {
	s.mu.Lock()
	var viewers sync.WaitGroup
	for sink, byID := range s.terminalUnsubscribers {
		callbacks := byID[sess.ID]
		if len(callbacks) == 0 {
			continue
		}
		delete(byID, sess.ID)
		var access SessionContext
		if record := s.connectionRegistry.record(sink); record != nil {
			for _, address := range record.terminals {
				if b := address.binding; b != nil && b.sess == sess {
					b.drain = true
					access = b.access
					break
				}
			}
		}
		viewers.Go(func() {
			for _, detach := range callbacks {
				detach()
			}
			if s.accessCurrent(access) && s.canObserveTerminal(sink, sess) {
				_ = s.sendSessionMsg(context.Background(), sink, "terminal_stream_exit", map[string]any{"terminalId": sess.ID})
			}
		})
	}
	s.mu.Unlock()
	viewers.Wait()
	terminal.ReleaseDeviceClaims(sess)
	s.mu.Lock()
	for _, delivered := range s.terminalDelivered {
		delete(delivered, sess.ID)
	}
	s.mu.Unlock()
	s.broadcastTerminalsChanged(sess.Cwd, sess.WorkspaceID)
}

// A slot is reserved before spawning. Never run a command whose PTY cannot
// be registered, and never hold the server mutex while starting a process.
func (s *Server) startTerminalSession(opts terminal.StartOptions, fixed *uint8) (*terminal.Session, error) {
	return s.launchTerminal(opts, fixed, terminal.StartSession)
}

func (s *Server) startUserTerminal(opts terminal.StartOptions, fixed *uint8) (*terminal.Session, error) {
	if s.terminalWorkers != nil {
		return s.launchTerminal(opts, fixed, s.terminalWorkers.Start)
	}
	return s.startTerminalSession(opts, fixed)
}

func (s *Server) launchTerminal(opts terminal.StartOptions, fixed *uint8, start func(terminal.StartOptions) (*terminal.Session, error)) (*terminal.Session, error) {
	s.mu.Lock()
	slot, err := s.reserveTerminalSlotLocked(opts.ID, fixed)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	sess, err := start(opts)
	s.mu.Lock()
	s.terminalStarting[slot] = ""
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if s.closing {
		s.mu.Unlock()
		_ = sess.Close()
		return nil, fmt.Errorf("server is closing")
	}
	s.terminals[slot] = sess
	s.terminalSlotsByID[sess.ID] = slot
	s.terminalUsed[slot] = true
	s.mu.Unlock()
	return sess, nil
}

func (s *Server) reserveTerminalSlotLocked(id string, fixed *uint8) (uint8, error) {
	if s.closing {
		return 0, fmt.Errorf("server is closing")
	}
	if _, ok := s.terminalSlotsByID[id]; ok || s.pendingTerminalCloses[id] != nil {
		return 0, fmt.Errorf("terminal %s already registered", id)
	}
	for _, starting := range s.terminalStarting {
		if starting == id {
			return 0, fmt.Errorf("terminal %s already starting", id)
		}
	}
	for i, starting := range s.terminalStarting {
		slot := uint8(i)
		if fixed != nil && (slot != *fixed || s.terminalUsed[slot]) {
			continue
		}
		if _, taken := s.terminals[slot]; taken || starting != "" {
			continue
		}
		s.terminalStarting[slot] = id
		return slot, nil
	}
	return 0, fmt.Errorf("terminal capacity reached")
}
