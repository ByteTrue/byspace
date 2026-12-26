package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"sort"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/authz"
)

const (
	defaultTunnelTicketTTLMs int64 = 30_000
	defaultMaxTunnelTickets        = 1024
)

type networkTunnelAdmission struct {
	CredentialID string
	Unprotected  bool
	ViaRelay     bool
}

func admissionBoundToCredential(admission *networkTunnelAdmission, credentialID string) *networkTunnelAdmission {
	if admission == nil {
		return nil
	}
	copy := *admission
	copy.CredentialID = credentialID
	copy.Unprotected = false
	return &copy
}

type networkTunnelTicketIdentity struct {
	PrincipalID     string
	AccountID       string
	Permissions     []string
	SessionID       string
	PasswordVersion uint64
	Scope           *sessionAccessScope
	Admission       *networkTunnelAdmission
}

type issuedNetworkTunnelTicket struct {
	Ticket      string
	ExpiresAtMs int64
}

type storedNetworkTunnelTicket struct {
	identity    networkTunnelTicketIdentity
	expiresAtMs int64
	sequence    uint64
}

type networkTunnelTicketStore struct {
	mu            sync.Mutex
	tickets       map[string]*storedNetworkTunnelTicket
	ttlMs         int64
	maxTickets    int
	clock         func() time.Time
	generateToken func() string
	nextSequence  uint64
}

type networkTunnelTicketStoreOptions struct {
	ttlMs         int64
	maxTickets    int
	clock         func() time.Time
	generateToken func() string
}

func newNetworkTunnelTicketStore(options networkTunnelTicketStoreOptions) *networkTunnelTicketStore {
	store := &networkTunnelTicketStore{
		tickets:       make(map[string]*storedNetworkTunnelTicket),
		ttlMs:         options.ttlMs,
		maxTickets:    options.maxTickets,
		clock:         options.clock,
		generateToken: options.generateToken,
	}
	if store.ttlMs == 0 {
		store.ttlMs = defaultTunnelTicketTTLMs
	}
	if store.maxTickets == 0 {
		store.maxTickets = defaultMaxTunnelTickets
	}
	if store.clock == nil {
		store.clock = time.Now
	}
	if store.generateToken == nil {
		store.generateToken = func() string {
			buf := make([]byte, 32)
			if _, err := rand.Read(buf); err != nil {
				return ""
			}
			return base64.RawURLEncoding.EncodeToString(buf)
		}
	}
	return store
}

func (s *networkTunnelTicketStore) nowMs() int64 { return s.clock().UnixMilli() }

func (s *networkTunnelTicketStore) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tickets)
}

func (s *networkTunnelTicketStore) issue(identity networkTunnelTicketIdentity) issuedNetworkTunnelTicket {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowMs()
	s.purgeExpiredLocked(now)
	for len(s.tickets) >= s.maxTickets {
		oldestKey := ""
		oldestSeq := ^uint64(0)
		for key, stored := range s.tickets {
			if stored.sequence < oldestSeq {
				oldestSeq = stored.sequence
				oldestKey = key
			}
		}
		if oldestKey == "" {
			break
		}
		delete(s.tickets, oldestKey)
	}
	ticket := s.generateToken()
	expiresAt := now + s.ttlMs
	s.nextSequence++
	copied := networkTunnelTicketIdentity{
		PrincipalID:     identity.PrincipalID,
		AccountID:       identity.AccountID,
		Permissions:     append([]string(nil), identity.Permissions...),
		SessionID:       identity.SessionID,
		PasswordVersion: identity.PasswordVersion,
		Scope:           cloneSessionAccessScope(identity.Scope),
	}
	if identity.Admission != nil {
		admission := *identity.Admission
		copied.Admission = &admission
	}
	s.tickets[ticket] = &storedNetworkTunnelTicket{
		identity: copied, expiresAtMs: expiresAt, sequence: s.nextSequence,
	}
	return issuedNetworkTunnelTicket{Ticket: ticket, ExpiresAtMs: expiresAt}
}

func (s *networkTunnelTicketStore) redeem(ticket string) *networkTunnelTicketIdentity {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, ok := s.tickets[ticket]
	if !ok {
		return nil
	}
	delete(s.tickets, ticket)
	if s.nowMs() >= stored.expiresAtMs {
		return nil
	}
	identity := stored.identity
	identity.Permissions = append([]string(nil), stored.identity.Permissions...)
	identity.Scope = cloneSessionAccessScope(stored.identity.Scope)
	if stored.identity.Admission != nil {
		admission := *stored.identity.Admission
		identity.Admission = &admission
	}
	return &identity
}

func (s *networkTunnelTicketStore) revokePrincipal(principalID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ticket, stored := range s.tickets {
		if stored.identity.PrincipalID == principalID {
			delete(s.tickets, ticket)
		}
	}
}

func (s *networkTunnelTicketStore) revokeSession(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ticket, stored := range s.tickets {
		if stored.identity.SessionID == sessionID {
			delete(s.tickets, ticket)
		}
	}
}

func (s *networkTunnelTicketStore) bindSessionToCredential(sessionID, credentialID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, stored := range s.tickets {
		if stored.identity.SessionID == sessionID && stored.identity.Admission != nil && stored.identity.Admission.Unprotected {
			stored.identity.Admission = admissionBoundToCredential(stored.identity.Admission, credentialID)
		}
	}
}

func (s *networkTunnelTicketStore) revokeWhere(matches func(sessionID string, admission *networkTunnelAdmission) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ticket, stored := range s.tickets {
		if matches(stored.identity.SessionID, stored.identity.Admission) {
			delete(s.tickets, ticket)
		}
	}
}

func (s *networkTunnelTicketStore) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tickets = map[string]*storedNetworkTunnelTicket{}
}

func (s *networkTunnelTicketStore) purgeExpiredLocked(now int64) {
	for ticket, stored := range s.tickets {
		if now >= stored.expiresAtMs {
			delete(s.tickets, ticket)
		}
	}
}

// --- Service ---

type networkTunnelServiceOptions struct {
	ticketStore                  *networkTunnelTicketStore
	maxConcurrentStreams         int
	maxFramePayloadBytes         int
	initialStreamWindowBytes     int64
	initialConnectionWindowBytes int64
	connectTimeoutMs             int64
	idleTimeoutMs                int64
	idleCheckIntervalMs          int64
	resolveHost                  tunnelHostResolver
}

type networkTunnelService struct {
	tickets        *networkTunnelTicketStore
	options        networkTunnelServiceOptions
	mu             sync.Mutex
	activeSessions map[*networkTunnelSession]bool
}

func newNetworkTunnelService(options networkTunnelServiceOptions) *networkTunnelService {
	if options.ticketStore == nil {
		options.ticketStore = newNetworkTunnelTicketStore(networkTunnelTicketStoreOptions{})
	}
	return &networkTunnelService{
		tickets:        options.ticketStore,
		options:        options,
		activeSessions: make(map[*networkTunnelSession]bool),
	}
}

func (s *networkTunnelService) createTicket(identity networkTunnelTicketIdentity) issuedNetworkTunnelTicket {
	return s.tickets.issue(identity)
}

func (s *networkTunnelService) redeemTicket(ticket string) *networkTunnelTicketIdentity {
	return s.tickets.redeem(ticket)
}

func (s *networkTunnelService) attachTunnelSocket(sink frameSink, params struct {
	principalID string
	sessionID   string
	admission   *networkTunnelAdmission
}) *networkTunnelSession {
	session := newNetworkTunnelSession(s, sink, params)
	s.mu.Lock()
	if !session.isClosed() {
		s.activeSessions[session] = true
	}
	s.mu.Unlock()
	return session
}

func (s *networkTunnelService) removeSession(session *networkTunnelSession) {
	s.mu.Lock()
	delete(s.activeSessions, session)
	s.mu.Unlock()
}

func (s *networkTunnelService) revokePrincipal(principalID string) {
	s.tickets.revokePrincipal(principalID)
	s.closeMatching(func(session *networkTunnelSession) bool { return session.principalID == principalID })
}

func (s *networkTunnelService) revokeSession(sessionID string) {
	s.tickets.revokeSession(sessionID)
	s.closeMatching(func(session *networkTunnelSession) bool { return session.sessionID == sessionID })
}

func (s *networkTunnelService) bindSessionToCredential(sessionID, credentialID string) {
	s.tickets.bindSessionToCredential(sessionID, credentialID)
	s.mu.Lock()
	sessions := make([]*networkTunnelSession, 0, len(s.activeSessions))
	for session := range s.activeSessions {
		sessions = append(sessions, session)
	}
	s.mu.Unlock()
	for _, session := range sessions {
		if session.sessionID == sessionID {
			session.bindToCredential(credentialID)
		}
	}
}

func (s *networkTunnelService) revokeCredential(credentialID string) {
	matches := func(sessionID string, admission *networkTunnelAdmission) bool {
		return admission != nil && admission.CredentialID == credentialID
	}
	s.tickets.revokeWhere(matches)
	s.closeMatching(func(session *networkTunnelSession) bool {
		return session.admission != nil && session.admission.CredentialID == credentialID
	})
}

func (s *networkTunnelService) revokeUnprotected(options struct {
	relayOnly       bool
	exceptSessionID string
}) {
	matches := func(sessionID string, admission *networkTunnelAdmission) bool {
		if admission == nil || !admission.Unprotected {
			return false
		}
		if options.relayOnly && !admission.ViaRelay {
			return false
		}
		if options.exceptSessionID != "" && sessionID == options.exceptSessionID {
			return false
		}
		return true
	}
	s.tickets.revokeWhere(matches)
	s.closeMatching(func(session *networkTunnelSession) bool {
		if session.admission == nil || !session.admission.Unprotected {
			return false
		}
		if options.relayOnly && !session.admission.ViaRelay {
			return false
		}
		if options.exceptSessionID != "" && session.sessionID == options.exceptSessionID {
			return false
		}
		return true
	})
}

func (s *networkTunnelService) closeMatching(matches func(*networkTunnelSession) bool) {
	s.mu.Lock()
	sessions := make([]*networkTunnelSession, 0)
	for session := range s.activeSessions {
		if matches(session) {
			sessions = append(sessions, session)
		}
	}
	s.mu.Unlock()
	for _, session := range sessions {
		session.close(4401, "Tunnel permission revoked")
	}
}

func (s *networkTunnelService) close() {
	s.tickets.clear()
	s.mu.Lock()
	sessions := make([]*networkTunnelSession, 0, len(s.activeSessions))
	for session := range s.activeSessions {
		sessions = append(sessions, session)
	}
	s.mu.Unlock()
	for _, session := range sessions {
		session.close(1001, "Server shutting down")
	}
	s.mu.Lock()
	s.activeSessions = map[*networkTunnelSession]bool{}
	s.mu.Unlock()
}

func (s *networkTunnelService) activeSessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.activeSessions)
}

var _ = sort.Strings
var _ = authz.DaemonPermissions
var _ = context.Background
var _ = websocket.StatusNormalClosure
