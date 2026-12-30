package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/terminal"
)

// startRuntimeServices starts every runtime service the Server owns. New calls it once after
// constructing the Server; closeRuntimeServices pairs each phase with its shutdown below.
func (s *Server) startRuntimeServices(opts Options) {
	s.bgCtx, s.bgCancel = context.WithCancel(context.Background())
	s.terminalWorkers = opts.TerminalWorkers
	s.restorePersistedTerminals()
	s.connectedHosts.startAll()
	s.skillsQueue.start()
	// Build the catalog before anyone asks for it. Proving which providers are installed and
	// discovering their models runs each CLI, and a client that asks first must not wait for that
	// probe - it reads the spec-only catalog until this lands.
	if !opts.SkipProviderCatalogWarmup {
		s.startProviderCatalogBuild("")
		s.startProviderCatalogRefreshScheduler()
	}

	// Nothing else drives file and git-diff subscriptions. Without this loop they are
	// registered and then never fire, so an open editor never sees a file change made by an
	// agent, and the diff panel never refreshes.
	s.startFilePoller()
	s.startWorkspacePlacementPoller()
	// A relay configured in settings must connect at boot, not only when a CLI flag is passed.
	s.ApplyRelayConfig(s.backgroundContext())
	// Skill auto-update deliberately does not run here. Constructing a server is also how tests and
	// the offline pairing command build one, and this maintenance writes under the real user home
	// (~/.agents/skills, ~/.claude/skills) - running the suite installed the reference skill into the
	// developer's machine. The daemon entry points call AutoUpdateInstalledSkills after New instead.

	s.startRuntimeMetrics()
	s.startIdleRuntimeCleanup()
	s.startBackgroundGitFetch()
	s.startObservation()
	s.startCheckoutObservation()
	s.chief = newChiefBridge(s)
	if opts.ChiefIdleSweepInterval > 0 {
		s.chief.idleSweepInterval = opts.ChiefIdleSweepInterval
	}
	s.chief.Start()
	s.startChiefIdleSweep()
	// Last: recovering an interrupted run archives its workspace, which needs the rest of the
	// server. Then the clock fires due schedules every second.
	s.mcpServer = newMCPServerRuntime(s)
	s.mcpServer.start()
	s.schedules.Start()
}

// startBackgroundLoop starts one server-owned periodic task. Close closes pollStop and waits on
// bgWg, so a tick already in progress returns before shutdown finishes. The tick function owns
// its own panic recovery so one bad pass cannot stop the loop silently.
func (s *Server) startBackgroundLoop(interval time.Duration, tick func(time.Time)) bool {
	if interval <= 0 || tick == nil {
		return false
	}
	if !s.registerBackgroundGoroutine() {
		return false
	}
	go func() {
		defer s.bgWg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-s.pollStop:
				return
			case at := <-ticker.C:
				tick(at)
			}
		}
	}()
	return true
}

// startBackgroundTask runs fn on a goroutine owned by bgWg and refuses work once Close closed the
// spawn gate. Callers that need cancellation use a context derived from backgroundContext, which
// Close cancels before waiting on bgWg.
func (s *Server) startBackgroundTask(fn func()) bool {
	if !s.registerBackgroundGoroutine() {
		return false
	}
	go func() {
		defer s.bgWg.Done()
		fn()
	}()
	return true
}

// afterBackground runs fn after delay unless the server closes first. The waiter and any callback
// already running are owned by bgWg, so Close cancels the wait and joins the callback instead of
// returning while a delayed task can still mutate server state.
func (s *Server) afterBackground(delay time.Duration, fn func()) bool {
	if !s.registerBackgroundGoroutine() {
		return false
	}
	ctx := s.backgroundContext()
	go func() {
		defer s.bgWg.Done()
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-timer.C:
			if ctx.Err() == nil {
				fn()
			}
		case <-ctx.Done():
		}
	}()
	return true
}

// Close stops every server-owned service, agent, terminal and background task and waits for
// accepted work to finish. Concurrent or repeated callers join the first shutdown and receive the
// same result.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.closeErr = s.closeRuntimeServices()
	})
	return s.closeErr
}

// StopRequested includes a Stop queued behind a restart during shutdown.
func (s *Server) StopRequested() bool { return s.stopRequested.Load() }

// PrepareTerminalHandoff is called only for an admitted, unsupervised restart.
func (s *Server) PrepareTerminalHandoff() { s.handoffTerminals = true }

// closeRuntimeServices is the single shutdown order. A service stops before the state it reads is
// torn down, and work that can still arrive while a step drains is refused first.
func (s *Server) closeRuntimeServices() error {
	var closeErrors []error
	// A diff registration may be waiting for a replay from the tracker.
	// Cancel both owners before waiting for either to drain.
	s.cancelInboundHandlers()
	s.checkoutTracker.stop()
	s.skillsQueue.stop()
	// A manual run stays alive across client disconnect and belongs to the scheduler.
	if s.schedules != nil {
		s.schedules.Stop()
	}
	s.inboundHandlers.Wait()
	s.workspaceLabels.close()
	s.closeProviderAvailability()
	if s.installations != nil {
		s.installations.Close()
	}
	if s.mcpServer != nil {
		s.mcpServer.stop()
	}
	s.agentMCPMu.Lock()
	mcpTokens := s.agentMCPTokens
	s.agentMCPLaunching = nil
	s.agentMCPMu.Unlock()
	if mcpTokens != nil {
		if err := mcpTokens.clear(); err != nil {
			slog.Warn("could not clear agent MCP capability tokens", "error", err)
		}
	}
	s.clearAgentCredentials()
	if s.networkTunnel != nil {
		s.networkTunnel.close()
	}
	if s.tunnelManager != nil {
		if err := s.tunnelManager.close(); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("close tunnel exposures: %w", err))
		}
	}
	if s.connectedHosts != nil {
		s.connectedHosts.close()
	}
	s.closeProviderCatalogCache()
	if s.relay != nil {
		s.relay.Stop()
	}
	if s.bgCancel != nil {
		s.bgCancel()
	}
	if s.providerCatalogSchedule != nil {
		s.providerCatalogSchedule.wait()
	}
	s.checkoutTracker.Close()
	// Provider catalog discovery can start an OpenCode server after shutdown begins. Closing the
	// cache and cancelling background work prevents new discovery commits and stops scheduled probes.
	// Wait for started builds after agent persistence drains, before shutting down shared OpenCode pools.
	providers.ShutdownClaudeModelDiscoveries()
	if s.chief != nil {
		s.chief.Close()
	}

	// Tunnels hold local listeners and a reconnect loop per peer. Closing the server has to stop
	// both, or the daemon leaves ports bound and keeps dialling the relay after shutdown - and every
	// test that enables tunnels inherits a goroutine that outlives the test.
	s.mu.Lock()
	listeners := s.listeners
	s.mu.Unlock()
	if listeners != nil {
		listeners.Stop()
	}

	// Stop the subscription poller before tearing down state it reads.
	select {
	case <-s.pollStop:
	default:
		close(s.pollStop)
	}
	s.mu.Lock()
	idleCleanup := s.idleCleanup
	s.mu.Unlock()
	if idleCleanup != nil {
		idleCleanup.Close()
	}
	// A handler that is not tracked by bgWg can still be finishing and spawn background work.
	// Closing the gate first keeps its Add from racing the Wait below.
	s.bgSpawnMu.Lock()
	s.bgSpawnClosing = true
	s.bgSpawnMu.Unlock()
	s.bgWg.Wait()
	s.mu.Lock()
	s.closing = true
	for id, timer := range s.clientDisconnectTimers {
		timer.Stop()
		delete(s.clientDisconnectTimers, id)
	}
	agents := make([]*managedAgent, 0, len(s.agents))
	for _, a := range s.agents {
		agents = append(agents, a)
	}
	archived := maps.Clone(s.pendingArchiveCloses)
	pendingTerminals := maps.Clone(s.pendingTerminalCloses)
	terms := make([]*terminal.Session, 0, len(s.terminals))
	for _, t := range s.terminals {
		terms = append(terms, t)
	}
	sinks := make([]frameSink, 0, len(s.connections))
	for sink := range s.connections {
		sinks = append(sinks, sink)
	}
	s.mu.Unlock()

	// Tell connected clients why the socket is going away before the process exits, so the
	// app shows "host shut down" instead of a silent disconnect it retries forever.
	// Close handshakes have their own transport deadlines. Run them in parallel
	// with provider teardown and join them before the daemon exits.
	var closingSinks sync.WaitGroup
	for _, sink := range sinks {
		s.discardSinkUploads(sink)
		closingSinks.Go(func() {
			if err := sink.Close(wsCloseServerShutdown, "Server shutting down"); err != nil {
				slog.Debug("close connection during shutdown", "error", err)
			}
		})
	}

	// A timed-out archive still owns the provider close. Join that attempt
	// with the same deadline; report a timeout instead of starting a second
	// close or telling the restart path that it is safe to replace us.
	for id, a := range archived {
		if err := a.closeForArchive(); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("close archived agent %s: %w", id, err))
			continue
		}
		s.finishArchiveClose(id, a)
	}
	for _, a := range agents {
		if a.session == nil {
			continue
		}
		// Shutting down is a deliberate close: the provider's process_exit must not mark every
		// loaded agent failed and raise an attention badge on the way out.
		a.closing.Store(true)
		// ACP and Codex Close is deliberately nonblocking inside an event callback. Drain that
		// callback before closing the launch gate so its valid completion persistence is counted.
		if err := closeProviderAndWait(a.session); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	s.agentPersistenceMu.Lock()
	s.agentPersistenceClosing = true
	s.agentPersistenceMu.Unlock()
	// No Add can race this Wait now. No server mutex is held: persistence needs it for its
	// liveness check, and already-registered writes are still allowed to finish.
	s.agentPersistence.Wait()
	s.providerCatalogBuildWg.Wait()
	// The shared `opencode serve` process outlives individual agents, so it is stopped here rather
	// than in an agent's Close. Without this the daemon exits and leaves an orphaned server holding a
	// port until the machine restarts.
	providers.ShutdownOpenCodePool()
	for _, p := range pendingTerminals {
		if err := s.waitTerminalClose(p); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	if s.StopRequested() {
		s.handoffTerminals = false
	}
	var transferring []*terminal.Session
	var lost []terminal.PersistedTerminalSession
	transfer := false
	if s.handoffTerminals && s.terminalWorkers != nil {
		var err error
		transfer, err = s.terminalWorkers.PrepareSuccessor(s.update.installedImage())
		if err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	for _, t := range terms {
		if transfer && t.ManagedByWorker() {
			transferring = append(transferring, t)
			if err := s.terminalWorkers.Seal(t); err != nil {
				closeErrors = append(closeErrors, err)
			}
			continue
		}
		if s.handoffTerminals && t.ManagedByWorker() {
			// Retain only the tab identity for the successor's loss notice.
			lost = append(lost, terminalTab(t))
		}
		if err := t.Close(); err != nil {
			closeErrors = append(closeErrors, err)
		}
	}
	if err := s.closeEmbeddedSkills(); err != nil {
		closeErrors = append(closeErrors, fmt.Errorf("release embedded skills: %w", err))
	}
	closingSinks.Wait()
	if s.terminalWorkers != nil {
		if err := s.terminalWorkers.RetryCleanup(); err != nil {
			closeErrors = append(closeErrors, err)
		}
		if len(transferring) > 0 && len(closeErrors) == 0 {
			s.terminalDirectoryMu.Lock()
			tabs := make([]terminal.PersistedTerminalSession, 0, len(transferring))
			for _, t := range transferring {
				tabs = append(tabs, terminalTab(t))
			}
			err := terminal.SavePersistedTerminals(s.homeDir, tabs)
			s.terminalDirectoryMu.Unlock()
			if err == nil && !s.StopRequested() {
				err = s.terminalWorkers.Commit(transferring)
			}
			if s.StopRequested() {
				err = errors.Join(err, errors.New("terminal handoff cancelled by Stop"))
			}
			if err != nil {
				closeErrors = append(closeErrors, err)
			}
		}
		if len(closeErrors) != 0 {
			for _, t := range transferring {
				_ = t.Close()
			}
			return errors.Join(errors.Join(closeErrors...), s.terminalWorkers.Abort())
		}
		if !transfer {
			return terminal.SavePersistedTerminals(s.homeDir, lost)
		}
	}
	return errors.Join(closeErrors...)
}
