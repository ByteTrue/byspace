package server

import (
	"context"
	"sync"
	"time"
)

// accessControl applies committed access changes to live connections in revision order.
// accessService assigns every successful mutation a monotonic revision and records it; this
// controller drains those records serially, updates session principals and evicts affected
// sessions, and revalidates handshakes against the latest applied revision before registration.
type accessControl struct {
	srv *Server

	// applyMu serializes application of access changes and handshake registration. It is never
	// held across disk persistence or client sends.
	applyMu sync.Mutex
	applied uint64

	// beforeApply and beforeAdmission are controlled synchronization points for tests. They are
	// nil in production.
	beforeApply     func(*accessChange)
	beforeAdmission func()

	notifyMu        sync.Mutex
	pendingAccounts map[frameSink]string
	notifyRunning   map[frameSink]bool
}

func newAccessControl(srv *Server) *accessControl {
	return &accessControl{srv: srv}
}

type accessChange struct {
	version uint64
	effect  accessEffect
	done    chan struct{}
	evicted int
}

type accessEffect interface {
	apply(*accessControl) int
}

func newAccessChange(version uint64, effect accessEffect) *accessChange {
	return &accessChange{version: version, effect: effect, done: make(chan struct{})}
}

func (c *accessControl) apply(change *accessChange) {
	if c == nil || change == nil {
		return
	}
	if c.beforeApply != nil {
		c.beforeApply(change)
	}
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	c.drainPendingLocked()
}

func (c *accessControl) drainPendingLocked() {
	for {
		change := c.srv.access.nextChangeAfter(c.applied)
		if change == nil {
			return
		}
		if change.version <= c.applied {
			c.srv.access.pruneChangesThrough(c.applied)
			continue
		}
		change.evicted = change.effect.apply(c)
		c.applied = change.version
		if change.done != nil {
			close(change.done)
		}
		c.srv.access.pruneChangesThrough(change.version)
	}
}

func (c *accessControl) withApplyLock(run func()) {
	if c == nil {
		run()
		return
	}
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	c.drainPendingLocked()
	run()
}

func (c *accessControl) evictPasswordSessions(exceptSink frameSink, closeReason string) int {
	if c == nil {
		return 0
	}
	evicted := 0
	c.withApplyLock(func() {
		evicted = c.srv.evictPasswordSessions(exceptSink, closeReason)
	})
	return evicted
}

func (s *Server) evictPasswordSessionsSerialized(exceptSink frameSink, closeReason string) int {
	if s.accessControl != nil {
		return s.accessControl.evictPasswordSessions(exceptSink, closeReason)
	}
	return s.evictPasswordSessions(exceptSink, closeReason)
}

type observeAccountsEffect struct{}

func (observeAccountsEffect) apply(c *accessControl) int {
	c.srv.notifyAccessAccountsChanged()
	return 0
}

type noopAccessEffect struct{}

func (noopAccessEffect) apply(*accessControl) int { return 0 }

type accountUpdateEffect struct {
	accountID          string
	label              string
	permissions        []string
	permissionsChanged bool
	alwaysBroadcast    bool
}

func (e accountUpdateEffect) apply(c *accessControl) int {
	s := c.srv
	s.applyAccountDirectoryUpdate(e.accountID, e.label, e.permissions)
	if e.permissionsChanged {
		s.revokeHostAuthorityForAccount(e.accountID)
		if s.networkTunnel != nil {
			s.networkTunnel.revokePrincipal(e.accountID)
		}
	}
	if e.alwaysBroadcast || e.permissionsChanged {
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	s.notifyAccessAccountsChanged()
	return 0
}

type accountRevokeEffect struct {
	accountID string
}

func (e accountRevokeEffect) apply(c *accessControl) int {
	s := c.srv
	if s.networkTunnel != nil {
		s.networkTunnel.revokePrincipal(e.accountID)
	}
	evicted := s.evictAccessSessionsByAccount(e.accountID)
	s.broadcastServerInfoToAdmitted()
	s.notifyConnectedClientsChanged()
	s.notifyAccessAccountsChanged()
	return evicted
}

type credentialRevokeEffect struct {
	credentialID string
}

func (e credentialRevokeEffect) apply(c *accessControl) int {
	s := c.srv
	if s.networkTunnel != nil {
		s.networkTunnel.revokeCredential(e.credentialID)
	}
	evicted := s.evictAccessSessionsByCredential(e.credentialID)
	s.broadcastServerInfoToAdmitted()
	s.notifyConnectedClientsChanged()
	s.notifyAccessAccountsChanged()
	return evicted
}

type policySetEffect struct {
	previous      accessPolicy
	after         accessPolicy
	exceptSink    frameSink
	exceptSession string
}

func (e policySetEffect) apply(c *accessControl) int {
	s := c.srv
	turnsOnProtected := e.after.Mode == "protected" && e.previous.Mode != "protected"
	turnsOnRelay := e.after.RelayRequiresAuth && !e.previous.RelayRequiresAuth
	if s.networkTunnel != nil {
		if turnsOnProtected {
			s.networkTunnel.revokeUnprotected(struct {
				relayOnly       bool
				exceptSessionID string
			}{relayOnly: false, exceptSessionID: e.exceptSession})
		} else if turnsOnRelay {
			s.networkTunnel.revokeUnprotected(struct {
				relayOnly       bool
				exceptSessionID string
			}{relayOnly: true, exceptSessionID: e.exceptSession})
		}
	}
	evicted := 0
	if turnsOnProtected {
		evicted = s.evictAccessSessions(e.exceptSink, "Authentication required", func(authMethod, _ string, _, _, _ string) bool {
			return authMethod == "unprotected"
		})
	} else if turnsOnRelay {
		evicted = s.evictAccessSessions(e.exceptSink, "Authentication required", func(authMethod, transport, _, _, _ string) bool {
			return authMethod == "unprotected" && transport == "relay"
		})
	}
	if evicted > 0 || e.previous.Mode != e.after.Mode || e.previous.RelayRequiresAuth != e.after.RelayRequiresAuth {
		s.broadcastServerInfoToAdmitted()
		s.notifyConnectedClientsChanged()
	}
	s.notifyAccessAccountsChanged()
	return evicted
}

type admissionRegistration struct {
	createdSession bool
	sessionID      string
}

type admissionVersion struct {
	access           uint64
	agentCredentials uint64
}

func (c *accessControl) finalizeAdmission(
	sink frameSink,
	validate func() (helloAdmission, admissionVersion, *helloRefusal),
	register func(helloAdmission) admissionRegistration,
) (helloAdmission, *helloRefusal, bool) {
	if c == nil {
		admission, _, refusal := validate()
		if refusal != nil {
			return helloAdmission{}, refusal, false
		}
		register(admission)
		return admission, nil, true
	}
	if c.beforeAdmission != nil {
		c.beforeAdmission()
	}
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	var registered admissionRegistration
	hasRegistered := false
	for {
		c.drainPendingLocked()
		admission, version, refusal := validate()
		if refusal != nil {
			if hasRegistered {
				c.srv.undoHelloAdmission(sink, registered)
			}
			return helloAdmission{}, refusal, false
		}
		nextRegistration := register(admission)
		if !hasRegistered {
			registered = nextRegistration
			hasRegistered = true
		} else {
			registered.createdSession = registered.createdSession || nextRegistration.createdSession
			registered.sessionID = nextRegistration.sessionID
		}
		c.drainPendingLocked()
		if !c.srv.sinkAdmitted(sink) {
			return helloAdmission{}, nil, false
		}
		passwordChanged := false
		if admission.method != "agent_credential" && admission.method != "owner_ipc" {
			passwordChanged = c.srv.daemonPasswordHash() != "" &&
				passwordVersionOf(c.srv) != admission.passwordVersion
		}
		credentialsChanged := admission.method == "agent_credential" &&
			c.srv.agentCredentialRevision() != version.agentCredentials
		agentStateChanged := false
		if admission.method == "agent_credential" && !credentialsChanged {
			agentID, ok := c.srv.agentIDForCredentialHash(admission.agentCredentialHash)
			agentStateChanged = !ok || agentID != admission.agentID
		}
		if !passwordChanged && !credentialsChanged && !agentStateChanged &&
			(admission.method != "agent_credential" ||
				c.srv.agentCredentialRevision() == version.agentCredentials) &&
			c.srv.access.currentRevision() == version.access && c.applied == version.access {
			return admission, nil, true
		}
	}
}

func (s *Server) undoHelloAdmission(sink frameSink, registration admissionRegistration) {
	s.cleanupConnection(sink)
	if !registration.createdSession || registration.sessionID == "" {
		return
	}
	s.mu.Lock()
	session := s.clientSessions[registration.sessionID]
	if session != nil && len(session.Sinks) == 0 {
		s.deleteClientSessionLocked(session)
	}
	s.mu.Unlock()
}

func (c *accessControl) notifyAccountsChanged() {
	if c == nil {
		return
	}
	s := c.srv
	s.mu.Lock()
	observers := make(map[frameSink]string, len(s.accessSubscriptions))
	for sink, subID := range s.accessSubscriptions {
		if s.connections[sink] && subID != "" {
			observers[sink] = subID
		}
	}
	s.mu.Unlock()

	c.notifyMu.Lock()
	if c.pendingAccounts == nil {
		c.pendingAccounts = make(map[frameSink]string)
	}
	if c.notifyRunning == nil {
		c.notifyRunning = make(map[frameSink]bool)
	}
	for sink, subID := range observers {
		c.pendingAccounts[sink] = subID
		if c.notifyRunning[sink] {
			continue
		}
		c.notifyRunning[sink] = true
		if !s.startBackgroundTask(func() {
			c.drainAccountsNotification(sink)
		}) {
			delete(c.notifyRunning, sink)
			delete(c.pendingAccounts, sink)
		}
	}
	c.notifyMu.Unlock()
}

func (c *accessControl) drainAccountsNotification(sink frameSink) {
	for {
		c.notifyMu.Lock()
		subID, ok := c.pendingAccounts[sink]
		if !ok {
			delete(c.notifyRunning, sink)
			c.notifyMu.Unlock()
			return
		}
		delete(c.pendingAccounts, sink)
		c.notifyMu.Unlock()

		s := c.srv
		s.mu.Lock()
		active := s.connections[sink] && s.accessSubscriptions[sink] == subID
		s.mu.Unlock()
		if !active {
			continue
		}
		caller := s.callerForSink(sink)
		snapshot, err := s.access.listAccounts(caller)
		if err != nil {
			continue
		}
		sendCtx, cancel := context.WithTimeout(s.backgroundContext(), 2*time.Second)
		payload := map[string]any{
			"subscriptionId": subID, "accounts": snapshot["accounts"],
		}
		if invitations, ok := snapshot["invitations"]; ok {
			payload["invitations"] = invitations
		}
		_ = s.sendSessionMsg(sendCtx, sink, "access.accounts.changed", payload)
		cancel()
	}
}
