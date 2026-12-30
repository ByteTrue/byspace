package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/ByteTrue/byspace/internal/authz"
	protocoldto "github.com/ByteTrue/byspace/internal/protocol/protocoldto"
)

// connectedClientDisconnectGrace keeps a disconnected client session listable as reconnecting
// while its client can resume it with the same session key.
var connectedClientDisconnectGrace = 90 * time.Second

// connectedClientSession is the admitted client metadata for one WebSocket session. Multiple
// sockets of the same client identity share a session; a session with no sockets is retained in
// reconnect grace.
type connectedClientSession struct {
	queuedAgents map[string]bool
	SessionID    string
	SessionKey   clientSessionKey
	ClientID     string

	ClientType  string
	AppVersion  string
	AuthMethod  string
	PrincipalID string
	ConnectedAt string

	Name        string
	Platform    string
	AppKind     string
	OSName      string
	OSVersion   string
	DeviceModel string
	BrowserName string

	AccountID          string
	AccountLabel       string
	CredentialID       string
	ViaSessionID       string
	ServesHostLink     bool
	Routed             bool
	ProvenPublicKeyB64 string

	Permissions []string
	Sinks       map[frameSink]bool
	Scope       *sessionAccessScope

	LastTransport     string
	LastRemoteIP      string
	LastLocalEndpoint string
	LastUserAgent     string
}

// clientSessionKey mirrors the reference session connection key: one client identity resumes
// the session its other sockets hold, while different devices/credentials stay separate.
type clientSessionKey struct {
	PrincipalID        string
	TrustScope         string
	ClientID           string
	CredentialID       string
	ProvenPublicKeyB64 string
}

type daemonClientsSubscription struct {
	subscriptionID  string
	includeInternal bool
}

func newClientSessionID() string {
	return "sess_" + randomHex(12)
}

func newClientSubscriptionID() string {
	return "sub_" + randomHex(12)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

func (s *Server) setSinkTransport(sink frameSink, transport, remoteIP, localEndpoint string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinkTransports == nil {
		s.sinkTransports = make(map[frameSink]string)
	}
	s.sinkTransports[sink] = transport
	if remoteIP != "" {
		if s.sinkRemoteIPs == nil {
			s.sinkRemoteIPs = make(map[frameSink]string)
		}
		s.sinkRemoteIPs[sink] = remoteIP
	}
	if localEndpoint != "" {
		if s.sinkLocalEndpoints == nil {
			s.sinkLocalEndpoints = make(map[frameSink]string)
		}
		s.sinkLocalEndpoints[sink] = localEndpoint
	}
}

func (s *Server) setSinkUserAgent(sink frameSink, userAgent string) {
	if userAgent == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sinkUserAgents == nil {
		s.sinkUserAgents = make(map[frameSink]string)
	}
	s.sinkUserAgents[sink] = userAgent
}

func normalizeClientType(value string) string {
	switch strings.TrimSpace(value) {
	case "mobile", "browser", "cli", "mcp":
		return strings.TrimSpace(value)
	default:
		return "browser"
	}
}

func isBidiControlRune(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069) ||
		r == 0x200E || r == 0x200F || r == 0x061C
}

func sanitizeClientDisplayText(value string, maxLength int) string {
	if value == "" {
		return ""
	}
	var out strings.Builder
	lastSpace := false
	for _, r := range value {
		if isBidiControlRune(r) {
			continue
		}
		if r == '\t' || r == '\n' || r == '\v' || r == '\f' || r == '\r' {
			r = ' '
		}
		if r < 0x20 || r == 0x7f {
			continue
		}
		if unicode.IsSpace(r) {
			if out.Len() == 0 || lastSpace {
				continue
			}
			lastSpace = true
			out.WriteByte(' ')
			continue
		}
		lastSpace = false
		out.WriteRune(r)
	}
	cleaned := strings.TrimSpace(out.String())
	if cleaned == "" {
		return ""
	}
	runes := []rune(cleaned)
	if maxLength > 0 && len(runes) > maxLength {
		runes = runes[:maxLength]
	}
	return strings.TrimSpace(string(runes))
}

func normalizeObservedRemoteIP(raw string) string {
	if raw == "" {
		return ""
	}
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return ""
	}
	if strings.HasPrefix(candidate, "[") && strings.HasSuffix(candidate, "]") {
		candidate = candidate[1 : len(candidate)-1]
	}
	if zoneIndex := strings.Index(candidate, "%"); zoneIndex != -1 {
		candidate = candidate[:zoneIndex]
	}
	if strings.HasPrefix(strings.ToLower(candidate), "::ffff:") {
		ipv4 := candidate[len("::ffff:"):]
		if parsed := net.ParseIP(ipv4); parsed != nil && parsed.To4() != nil && strings.Contains(ipv4, ".") {
			return ipv4
		}
		return ""
	}
	if net.ParseIP(candidate) == nil {
		return ""
	}
	return candidate
}

func parseUserAgentBrowser(userAgent string) string {
	if userAgent == "" {
		return ""
	}
	if strings.Contains(userAgent, "Edg/") || strings.Contains(userAgent, "EdgA/") || strings.Contains(userAgent, "EdgiOS/") {
		return "Edge"
	}
	if strings.Contains(userAgent, "OPR/") {
		return "Opera"
	}
	if strings.Contains(userAgent, "Firefox/") || strings.Contains(userAgent, "FxiOS/") {
		return "Firefox"
	}
	if strings.Contains(userAgent, "Chrome/") || strings.Contains(userAgent, "CriOS/") {
		return "Chrome"
	}
	if strings.Contains(userAgent, "Safari/") {
		return "Safari"
	}
	return ""
}

func parseUserAgentOS(userAgent string) (string, string, bool) {
	if userAgent == "" {
		return "", "", false
	}
	switch {
	case strings.Contains(userAgent, "iPhone") || strings.Contains(userAgent, "iPad") || strings.Contains(userAgent, "iPod"):
		return "ios", "iOS", true
	case strings.Contains(userAgent, "Android"):
		return "android", "Android", true
	case strings.Contains(userAgent, "CrOS"):
		return "web", "ChromeOS", true
	case strings.Contains(userAgent, "Windows NT") || strings.Contains(userAgent, "Win64") || strings.Contains(userAgent, "WOW64"):
		return "windows", "Windows", true
	case strings.Contains(userAgent, "Macintosh") || strings.Contains(userAgent, "Mac OS X"):
		return "macos", "macOS", true
	case strings.Contains(userAgent, "Linux") || strings.Contains(userAgent, "X11"):
		return "linux", "Linux", true
	default:
		return "", "", false
	}
}

func normalizeClientPlatform(raw string) string {
	cleaned := strings.ToLower(sanitizeClientDisplayText(raw, 32))
	switch cleaned {
	case "darwin":
		return "macos"
	case "win32":
		return "windows"
	default:
		return cleaned
	}
}

type resolvedClientMetadata struct {
	Name        string
	Platform    string
	AppKind     string
	OSName      string
	OSVersion   string
	DeviceModel string
	BrowserName string
	AppVersion  string
}

func resolveClientMetadata(session *connectedClientSession, userAgent string) resolvedClientMetadata {
	meta := resolvedClientMetadata{
		Name:        sanitizeClientDisplayText(session.Name, 128),
		Platform:    normalizeClientPlatform(session.Platform),
		AppKind:     sanitizeClientDisplayText(session.AppKind, 32),
		OSName:      sanitizeClientDisplayText(session.OSName, 48),
		OSVersion:   sanitizeClientDisplayText(session.OSVersion, 48),
		DeviceModel: sanitizeClientDisplayText(session.DeviceModel, 96),
		BrowserName: sanitizeClientDisplayText(session.BrowserName, 48),
		AppVersion:  sanitizeClientDisplayText(session.AppVersion, 64),
	}

	if userAgent != "" {
		parsedPlatform, parsedOSName, hasOS := parseUserAgentOS(userAgent)
		if strings.Contains(userAgent, "Electron/") {
			if meta.AppKind == "" {
				meta.AppKind = "desktop"
			}
			if hasOS {
				if meta.Platform == "" {
					meta.Platform = parsedPlatform
				}
				if meta.OSName == "" {
					meta.OSName = parsedOSName
				}
			}
		} else if session.ClientType == "browser" {
			if meta.AppKind == "" {
				meta.AppKind = "web"
			}
			if meta.BrowserName == "" {
				meta.BrowserName = parseUserAgentBrowser(userAgent)
			}
			if meta.OSName == "" && hasOS {
				meta.OSName = parsedOSName
			}
			if meta.Name == "" && meta.BrowserName != "" {
				if meta.OSName != "" {
					meta.Name = meta.BrowserName + " on " + meta.OSName
				} else {
					meta.Name = meta.BrowserName
				}
			}
		}
	}

	if meta.AppKind == "" {
		switch {
		case session.ServesHostLink:
			meta.AppKind = "daemon"
		case session.ClientType == "cli":
			meta.AppKind = "cli"
		case session.ClientType == "mcp":
			meta.AppKind = "mcp"
		}
	}
	return meta
}

type connectedClientIdentitySnapshot struct {
	transport     string
	remoteIP      string
	localEndpoint string
	userAgent     string
}

func (s *Server) clientSessionIdentityLocked(session *connectedClientSession) connectedClientIdentitySnapshot {
	for sink := range session.Sinks {
		return connectedClientIdentitySnapshot{
			transport:     s.sinkTransports[sink],
			remoteIP:      s.sinkRemoteIPs[sink],
			localEndpoint: s.sinkLocalEndpoints[sink],
			userAgent:     s.sinkUserAgents[sink],
		}
	}
	return connectedClientIdentitySnapshot{
		transport:     session.LastTransport,
		remoteIP:      session.LastRemoteIP,
		localEndpoint: session.LastLocalEndpoint,
		userAgent:     session.LastUserAgent,
	}
}

func (s *Server) resolveClientTransport(viaSessionID string, identity connectedClientIdentitySnapshot) string {
	if viaSessionID != "" {
		return "via"
	}
	switch identity.transport {
	case "local_ipc", "local", "tailscale", "relay", "via":
		if identity.transport == "via" {
			return "via"
		}
		return identity.transport
	default:
		if s.isTailscaleEndpoint(identity.localEndpoint) {
			return "tailscale"
		}
		return "direct"
	}
}

func resolveObservedRemoteIP(transport, rawRemoteIP string) (string, string) {
	switch transport {
	case "direct", "tailscale", "local":
	default:
		return "", ""
	}
	remoteIP := normalizeObservedRemoteIP(rawRemoteIP)
	if remoteIP == "" {
		return "", ""
	}
	return remoteIP, "direct"
}

func isInternalClientSession(session *connectedClientSession) bool {
	return session.ClientType == "cli" || session.ClientType == "mcp"
}

type connectedClientSummaryEntry struct {
	session     connectedClientSession
	isCurrent   bool
	socketCount int
	permissions []string
	identity    connectedClientIdentitySnapshot
}

// connectedClientSummaries returns the live and reconnect-grace sessions visible to caller. The
// current session is computed per recipient because each client sees itself as the current
// session.
func (s *Server) connectedClientSummaries(caller frameSink, includeInternal bool) []map[string]any {
	s.mu.Lock()
	callerSession := s.sinkClients[caller]
	entries := make([]connectedClientSummaryEntry, 0, len(s.clientSessions))
	for _, session := range s.clientSessions {
		isCurrent := callerSession != nil && session == callerSession
		if !includeInternal && !isCurrent && !session.ServesHostLink && isInternalClientSession(session) {
			continue
		}
		permissions := session.Permissions
		if permissions == nil {
			permissions = authz.OwnerPermissions()
		}
		entries = append(entries, connectedClientSummaryEntry{
			session:     *session,
			isCurrent:   isCurrent,
			socketCount: len(session.Sinks),
			permissions: append([]string(nil), permissions...),
			identity:    s.clientSessionIdentityLocked(session),
		})
	}
	s.mu.Unlock()

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].isCurrent != entries[j].isCurrent {
			return entries[i].isCurrent
		}
		iLive := entries[i].socketCount > 0
		jLive := entries[j].socketCount > 0
		if iLive != jLive {
			return iLive
		}
		if entries[i].session.ConnectedAt != entries[j].session.ConnectedAt {
			return entries[i].session.ConnectedAt < entries[j].session.ConnectedAt
		}
		return entries[i].session.SessionID < entries[j].session.SessionID
	})

	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		session := &entry.session
		transport := s.resolveClientTransport(session.ViaSessionID, entry.identity)
		metadata := resolveClientMetadata(session, entry.identity.userAgent)
		remoteIP, ipSource := resolveObservedRemoteIP(transport, entry.identity.remoteIP)
		stringValue := func(value string) any {
			if value == "" {
				return nil
			}
			return value
		}
		row := map[string]any{
			"sessionId":        session.SessionID,
			"principalId":      session.PrincipalID,
			"isCurrentSession": entry.isCurrent,
			"name":             stringValue(metadata.Name),
			"platform":         stringValue(metadata.Platform),
			"clientType":       session.ClientType,
			"appKind":          stringValue(metadata.AppKind),
			"osName":           stringValue(metadata.OSName),
			"osVersion":        stringValue(metadata.OSVersion),
			"deviceModel":      stringValue(metadata.DeviceModel),
			"browserName":      stringValue(metadata.BrowserName),
			"appVersion":       stringValue(metadata.AppVersion),
			"transport":        transport,
			"remoteIp":         stringValue(remoteIP),
			"ipSource":         stringValue(ipSource),
			"authMethod":       stringValue(session.AuthMethod),
			"permissions":      entry.permissions,
			"connectedAt":      session.ConnectedAt,
			"socketCount":      entry.socketCount,
		}
		if session.ClientID != "" {
			row["deviceKey"] = "client:" + session.PrincipalID + ":" + session.ClientID
		}
		if session.AccountID != "" {
			row["accountId"] = session.AccountID
		}
		if session.AccountLabel != "" {
			row["accountLabel"] = session.AccountLabel
		}
		if session.CredentialID != "" {
			row["credentialId"] = session.CredentialID
		}
		if session.ViaSessionID != "" {
			row["viaSessionId"] = session.ViaSessionID
		}
		if session.ServesHostLink {
			row["servesHostLink"] = true
		}
		out = append(out, row)
	}
	return out
}

func (s *Server) notifyConnectedClientsChanged() {
	s.mu.Lock()
	observers := make(map[frameSink]daemonClientsSubscription, len(s.clientSubscriptions))
	for sink, subscription := range s.clientSubscriptions {
		if s.connections[sink] && subscription.subscriptionID != "" {
			observers[sink] = subscription
		}
	}
	s.mu.Unlock()
	if len(observers) == 0 {
		return
	}
	for sink, subscription := range observers {
		if !s.registerBackgroundGoroutine() {
			return
		}
		go func() {
			defer s.bgWg.Done()
			s.mu.Lock()
			current := s.connections[sink] && s.clientSubscriptions[sink] == subscription
			s.mu.Unlock()
			if !current {
				return
			}
			sendCtx, cancel := context.WithTimeout(s.backgroundContext(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "daemon.clients.changed", map[string]any{
				"subscriptionId": subscription.subscriptionID,
				"sessions":       s.connectedClientSummaries(sink, subscription.includeInternal),
			})
		}()
	}
}

func clientSessionKeyFor(principalID, clientID, authMethod, credentialID, provenPublicKeyB64 string) clientSessionKey {
	trustScope := "remote"
	if authMethod == "owner_ipc" {
		trustScope = authMethod
	}
	return clientSessionKey{
		PrincipalID:        strings.TrimSpace(principalID),
		TrustScope:         trustScope,
		ClientID:           strings.TrimSpace(clientID),
		CredentialID:       strings.TrimSpace(credentialID),
		ProvenPublicKeyB64: strings.TrimSpace(provenPublicKeyB64),
	}
}

type clientSessionAttachInput struct {
	ClientID           string
	ClientType         string
	AppVersion         string
	ClientInfo         *helloClientInfo
	AuthMethod         string
	PrincipalID        string
	AccountID          string
	AccountLabel       string
	CredentialID       string
	ProvenPublicKeyB64 string
	Permissions        []string
	ServesHostLink     bool
	Routed             bool
	ViaSessionID       string
	Transport          string
	RemoteIP           string
	LocalEndpoint      string
	UserAgent          string
}

func clonePermissionList(permissions []string) []string {
	out := make([]string, len(permissions))
	copy(out, permissions)
	return out
}

func applyHelloClientInfoToSession(session *connectedClientSession, clientInfo *helloClientInfo) {
	if clientInfo == nil {
		return
	}
	session.Name = clientInfo.Name
	session.Platform = clientInfo.Platform
	session.AppKind = clientInfo.AppKind
	session.OSName = clientInfo.OSName
	session.OSVersion = clientInfo.OSVersion
	session.DeviceModel = clientInfo.DeviceModel
	session.BrowserName = clientInfo.BrowserName
}

// attachClientSessionLocked joins sink to an existing reconnectable session under the same
// session key or creates a fresh one. s.mu must be held.
func (s *Server) attachClientSessionLocked(sink frameSink, input clientSessionAttachInput) *connectedClientSession {
	if s.sinkClients == nil {
		s.sinkClients = make(map[frameSink]*connectedClientSession)
	}
	if s.clientSessions == nil {
		s.clientSessions = make(map[string]*connectedClientSession)
	}
	if s.clientSessionsByKey == nil {
		s.clientSessionsByKey = make(map[clientSessionKey]*connectedClientSession)
	}
	if s.clientDisconnectTimers == nil {
		s.clientDisconnectTimers = make(map[string]*time.Timer)
	}
	if s.sinkScopes == nil {
		s.sinkScopes = make(map[frameSink]*sessionAccessScope)
	}
	transport := input.Transport
	if transport == "" {
		transport = "direct"
	}
	key := clientSessionKeyFor(input.PrincipalID, input.ClientID, input.AuthMethod, input.CredentialID, input.ProvenPublicKeyB64)
	if existing := s.clientSessionsByKey[key]; existing != nil {
		if timer := s.clientDisconnectTimers[existing.SessionID]; timer != nil {
			timer.Stop()
			delete(s.clientDisconnectTimers, existing.SessionID)
		}
		existing.ClientID = strings.TrimSpace(input.ClientID)
		existing.ClientType = input.ClientType
		existing.AuthMethod = input.AuthMethod
		existing.PrincipalID = input.PrincipalID
		existing.CredentialID = input.CredentialID
		existing.ProvenPublicKeyB64 = input.ProvenPublicKeyB64
		existing.AccountID = input.AccountID
		if input.AccountLabel != "" {
			existing.AccountLabel = input.AccountLabel
		}
		if input.AppVersion != "" {
			existing.AppVersion = input.AppVersion
		}
		if input.ClientInfo != nil {
			applyHelloClientInfoToSession(existing, input.ClientInfo)
		}
		if input.ServesHostLink {
			existing.ServesHostLink = true
		}
		existing.Routed = input.Routed
		existing.ViaSessionID = input.ViaSessionID
		existing.LastTransport = transport
		existing.LastRemoteIP = input.RemoteIP
		existing.LastLocalEndpoint = input.LocalEndpoint
		existing.LastUserAgent = input.UserAgent
		if existing.Sinks == nil {
			existing.Sinks = make(map[frameSink]bool)
		}
		if s.sinkPermissions == nil {
			s.sinkPermissions = make(map[frameSink][]string)
		}
		if _, ok := s.sinkPermissions[sink]; !ok {
			s.sinkPermissions[sink] = clonePermissionList(input.Permissions)
		}
		existing.Sinks[sink] = true
		if existing.Scope != nil {
			s.sinkScopes[sink] = existing.Scope
		}
		s.sinkClients[sink] = existing
		s.syncClientSessionPermissionsLocked(existing)
		return existing
	}

	session := &connectedClientSession{
		SessionID:          newClientSessionID(),
		SessionKey:         key,
		ClientID:           strings.TrimSpace(input.ClientID),
		ClientType:         input.ClientType,
		AppVersion:         input.AppVersion,
		AuthMethod:         input.AuthMethod,
		PrincipalID:        input.PrincipalID,
		ConnectedAt:        time.Now().UTC().Format(time.RFC3339Nano),
		AccountID:          input.AccountID,
		AccountLabel:       input.AccountLabel,
		CredentialID:       input.CredentialID,
		ViaSessionID:       input.ViaSessionID,
		ServesHostLink:     input.ServesHostLink,
		Routed:             input.Routed,
		ProvenPublicKeyB64: input.ProvenPublicKeyB64,
		Permissions:        clonePermissionList(input.Permissions),
		Sinks:              map[frameSink]bool{sink: true},
		LastTransport:      transport,
		LastRemoteIP:       input.RemoteIP,
		LastLocalEndpoint:  input.LocalEndpoint,
		LastUserAgent:      input.UserAgent,
	}
	applyHelloClientInfoToSession(session, input.ClientInfo)
	s.clientSessions[session.SessionID] = session
	s.clientSessionsByKey[key] = session
	s.sinkClients[sink] = session
	if s.sinkPermissions == nil {
		s.sinkPermissions = make(map[frameSink][]string)
	}
	if _, ok := s.sinkPermissions[sink]; !ok {
		s.sinkPermissions[sink] = clonePermissionList(input.Permissions)
	}
	s.syncClientSessionPermissionsLocked(session)
	return session
}

// syncClientSessionPermissionsLocked derives the logical session's advertised permissions from
// its active sockets. Each socket keeps its own ceiling for authorization; the shared summary
// uses their intersection so it never widens above any attached socket.
func (s *Server) syncClientSessionPermissionsLocked(session *connectedClientSession) {
	if session == nil {
		return
	}
	var next []string
	found := false
	for sink := range session.Sinks {
		permissions, ok := s.sinkPermissions[sink]
		if !ok {
			continue
		}
		if !found {
			next = clonePermissionList(permissions)
			found = true
			continue
		}
		next = intersectHostPermissions(next, permissions)
	}
	if found {
		session.Permissions = clonePermissionList(next)
	}
}

func (s *Server) deleteClientSessionLocked(session *connectedClientSession) {
	if session == nil {
		return
	}
	if s.clientSessions[session.SessionID] == session {
		delete(s.clientSessions, session.SessionID)
	}
	if s.clientSessionsByKey[session.SessionKey] == session {
		delete(s.clientSessionsByKey, session.SessionKey)
	}
	if timer := s.clientDisconnectTimers[session.SessionID]; timer != nil {
		timer.Stop()
		delete(s.clientDisconnectTimers, session.SessionID)
	}
}

func (s *Server) scheduleClientSessionCleanupLocked(session *connectedClientSession) {
	if s.clientDisconnectTimers == nil {
		s.clientDisconnectTimers = make(map[string]*time.Timer)
	}
	if timer := s.clientDisconnectTimers[session.SessionID]; timer != nil {
		timer.Stop()
	}
	sessionID := session.SessionID
	timer := time.AfterFunc(connectedClientDisconnectGrace, func() {
		if !s.registerBackgroundGoroutine() {
			return
		}
		defer s.bgWg.Done()
		s.mu.Lock()
		current := s.clientSessions[sessionID]
		remove := current == session && len(session.Sinks) == 0
		if remove {
			s.deleteClientSessionLocked(session)
		}
		s.mu.Unlock()
		if remove {
			s.notifyConnectedClientsChanged()
		}
	})
	s.clientDisconnectTimers[sessionID] = timer
}

func (s *Server) detachClientSinkLocked(sink frameSink) {
	session := s.sinkClients[sink]
	delete(s.sinkClients, sink)
	if session == nil {
		return
	}
	delete(session.Sinks, sink)
	if len(session.Sinks) > 0 {
		s.syncClientSessionPermissionsLocked(session)
	}
	if len(session.Sinks) == 0 {
		if transport, ok := s.sinkTransports[sink]; ok {
			session.LastTransport = transport
		}
		session.LastRemoteIP = s.sinkRemoteIPs[sink]
		session.LastLocalEndpoint = s.sinkLocalEndpoints[sink]
		session.LastUserAgent = s.sinkUserAgents[sink]
		if s.clientSessions[session.SessionID] != session {
			return
		}
		if session.Routed {
			s.deleteClientSessionLocked(session)
		} else {
			s.scheduleClientSessionCleanupLocked(session)
		}
	}
}

func (s *Server) rekeyClientSessionLocked(session *connectedClientSession) {
	if session == nil {
		return
	}
	if s.clientSessionsByKey == nil {
		s.clientSessionsByKey = make(map[clientSessionKey]*connectedClientSession)
	}
	if s.clientSessionsByKey[session.SessionKey] == session {
		delete(s.clientSessionsByKey, session.SessionKey)
	}
	key := clientSessionKeyFor(session.PrincipalID, session.ClientID, session.AuthMethod, session.CredentialID, session.ProvenPublicKeyB64)
	session.SessionKey = key
	if s.clientSessionsByKey[key] == nil {
		s.clientSessionsByKey[key] = session
	}
}

func (s *Server) sessionCurrentTransportLocked(session *connectedClientSession) string {
	for sink := range session.Sinks {
		if transport := s.sinkTransports[sink]; transport != "" {
			return transport
		}
	}
	return session.LastTransport
}

func (s *Server) dropSinkStateLocked(sink frameSink) {
	delete(s.connections, sink)
	delete(s.sinkClients, sink)
	delete(s.clientSubscriptions, sink)
	delete(s.accessSubscriptions, sink)
	delete(s.sinkScopes, sink)
	delete(s.sinkPermissions, sink)
	delete(s.sinkAuthMethods, sink)
	delete(s.sinkAgentIDs, sink)
	delete(s.sinkAccountIDs, sink)
	delete(s.sinkCredentialIDs, sink)
	delete(s.sinkProvenDevices, sink)
	delete(s.sinkProducers, sink)
	delete(s.sinkSourceIDs, sink)
	delete(s.sinkPermissionCeilings, sink)
	delete(s.timelineViews, sink)
	delete(s.connectionPresence, sink)
	delete(s.sinkTransports, sink)
	delete(s.sinkRemoteIPs, sink)
	delete(s.sinkLocalEndpoints, sink)
	delete(s.sinkUserAgents, sink)
	delete(s.sinkRouted, sink)
	delete(s.sinkServesHostLink, sink)
	delete(s.ownerSinks, sink)
	delete(s.directorySyncSinks, sink)
	delete(s.directorySubscribers, sink)
	delete(s.terminalDirectorySubscribers, sink)
	delete(s.labelSubscribers, sink)
	delete(s.terminalDelivered, sink)
	delete(s.pendingChallenges, sink)
	delete(s.hostsSubscriptions, sink)
	delete(s.tunnelExposureSubscriptions, sink)
	delete(s.relayAuthPending_, sink)
	delete(s.relayPasswordAuthed, sink)
}

// cleanupConnection releases every resource a connection owns on every disconnect path: direct,
// relay and tunnel sockets as well as virtual host-channel sinks. Callback-backed resources are
// detached under s.mu and invoked after the lock is released. Safe to call more than once or
// concurrently; callback teardown runs only once because the owning map entries are removed
// atomically.
func (s *Server) cleanupConnection(sink frameSink) {
	if s == nil || sink == nil {
		return
	}
	s.mu.Lock()
	_, wasConnected := s.connections[sink]
	sessionID := ""
	if meta := s.sinkClients[sink]; meta != nil {
		sessionID = meta.SessionID
	}
	// Detach before deleting transport state: the session records the last transport for Devices.
	s.detachClientSinkLocked(sink)
	sessionEnded := false
	if sessionID != "" {
		session, active := s.clientSessions[sessionID]
		sessionEnded = !active || session == nil || len(session.Sinks) == 0
	}
	s.dropSinkStateLocked(sink)

	var callbacks []func()
	if s.connectionRegistry != nil {
		callbacks = append(callbacks, s.connectionRegistry.detach(sink)...)
	}
	if byTerminal := s.terminalUnsubscribers[sink]; byTerminal != nil {
		for _, fns := range byTerminal {
			callbacks = append(callbacks, fns...)
		}
		delete(s.terminalUnsubscribers, sink)
	}
	if sub, ok := s.mcpStatusSubscriptions[sink]; ok {
		delete(s.mcpStatusSubscriptions, sink)
		if sub.Stop != nil {
			callbacks = append(callbacks, sub.Stop)
		}
	}
	if sub, ok := s.mcpAccessSubscriptions[sink]; ok {
		delete(s.mcpAccessSubscriptions, sink)
		if sub.Stop != nil {
			callbacks = append(callbacks, sub.Stop)
		}
	}
	for id, sub := range s.fileSubs {
		if sub.sink == sink {
			delete(s.fileSubs, id)
		}
	}
	tunnelSession := s.tunnelSessions[sink]
	delete(s.tunnelSessions, sink)
	var routes []*serverHostRoute
	for id, route := range s.hostRoutes {
		if route.sink == sink {
			delete(s.hostRoutes, id)
			routes = append(routes, route)
		}
	}
	s.mu.Unlock()
	s.discardSinkUploads(sink)
	s.workspaceLabels.detachSink(sink)
	if s.checkoutTracker != nil {
		callbacks = append(callbacks, s.checkoutTracker.releaseSinkSubscriptions(sink)...)
	}

	for _, callback := range callbacks {
		callback()
	}
	if tunnelSession != nil {
		tunnelSession.teardown()
	}
	for _, route := range routes {
		route.close()
	}
	// Virtual sinks multiplexed over this socket close with their parent.
	s.closeHostLinkChannelsForSink(sink)
	if sessionEnded && sessionID != "" && s.networkTunnel != nil {
		s.networkTunnel.revokeSession(sessionID)
	}
	s.relayAuthForget(sink)
	if wasConnected {
		s.notifyConnectedClientsChanged()
		s.notePRStatusConnectionsChanged()
	}
}

func (s *Server) evictClientSessionsMatching(
	exceptSink frameSink,
	closeReason string,
	shouldEvict func(session *connectedClientSession) bool,
) int {
	s.mu.Lock()
	var targets []frameSink
	var revokedSessionIDs []string
	for _, session := range s.clientSessions {
		if s.clientSessions[session.SessionID] != session {
			continue
		}
		if exceptSink != nil && session.Sinks[exceptSink] {
			continue
		}
		if !shouldEvict(session) {
			continue
		}
		for sink := range session.Sinks {
			targets = append(targets, sink)
		}
		revokedSessionIDs = append(revokedSessionIDs, session.SessionID)
		s.deleteClientSessionLocked(session)
	}
	s.mu.Unlock()
	for _, sink := range targets {
		s.revokeHostRoutesForSink(sink, "permission_denied", callerAuthorityChangedMessage)
		s.revokeHostLinkChannelsForSink(sink, "Physical link authority or connection changed")
	}
	for _, sink := range targets {
		s.cleanupConnection(sink)
	}
	if s.networkTunnel != nil {
		for _, sessionID := range revokedSessionIDs {
			s.networkTunnel.revokeSession(sessionID)
		}
	}
	for _, sink := range targets {
		closeSink := func() {
			if err := sink.Close(wsCloseAuthFailed, closeReason); err != nil {
				slog.Debug("close revoked connection", "error", err)
			}
		}
		if !s.startBackgroundTask(closeSink) {
			closeSink()
		}
	}
	return len(revokedSessionIDs)
}

func (s *Server) handleDaemonClientsList(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req protocoldto.DaemonClientsListRequest
	_ = json.Unmarshal(raw, &req)
	if req.Type != "" && req.Type != "daemon.clients.list.request" {
		return
	}
	observe := derefBool(req.Observe)
	includeInternal := derefBool(req.IncludeInternal)
	payload := map[string]any{
		"requestId": req.RequestId,
		"sessions":  s.connectedClientSummaries(sink, includeInternal),
	}
	if observe {
		subscriptionID := newClientSubscriptionID()
		s.mu.Lock()
		if s.connections[sink] {
			if s.clientSubscriptions == nil {
				s.clientSubscriptions = make(map[frameSink]daemonClientsSubscription)
			}
			s.clientSubscriptions[sink] = daemonClientsSubscription{
				subscriptionID:  subscriptionID,
				includeInternal: includeInternal,
			}
		} else {
			subscriptionID = ""
		}
		s.mu.Unlock()
		if subscriptionID != "" {
			payload["subscriptionId"] = subscriptionID
		}
	} else {
		s.mu.Lock()
		delete(s.clientSubscriptions, sink)
		s.mu.Unlock()
	}
	_ = s.sendSessionMsg(ctx, sink, "daemon.clients.list.response", payload)
}

func (s *Server) sendDaemonPasswordRPCError(ctx context.Context, sink frameSink, requestID, message, code string) {
	_ = s.sendSessionMsg(ctx, sink, "rpc_error", map[string]any{
		"requestId":   requestID,
		"requestType": "daemon.auth.password.set.request",
		"error":       message,
		"code":        code,
	})
}

func (s *Server) handleDaemonAuthPasswordSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID       string  `json:"requestId"`
		Password        *string `json:"password"`
		CurrentPassword string  `json:"currentPassword"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Invalid password request", "handler_error")
		return
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Invalid password request", "handler_error")
		return
	}
	if _, present := fields["password"]; !present {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "password is required", daemonPasswordErrInvalidPassword)
		return
	}
	authorization := s.authorizationForRequest(ctx, sink)
	if !authorization.Has("daemon.manage") || !authorization.Has("access.manage") {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Permission denied", "access_denied")
		return
	}
	if s.passwords == nil {
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "Daemon password management is unavailable", "handler_error")
		return
	}
	if s.passwords.managedByEnv {
		s.sendDaemonPasswordRPCError(
			ctx, sink, req.RequestID,
			"Daemon password is controlled by BYSPACE_PASSWORD",
			daemonPasswordErrManagedByEnv,
		)
		return
	}
	if req.Password == nil {
		if lanOpen(s.listenIntent(s.store.PersistedListenAddr())) {
			s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, "turn LAN access off before clearing the password", "handler_error")
			return
		}
	}

	result, err := s.passwords.setPassword(setDaemonPasswordInput{
		source:            s.sinkPasswordSource(sink),
		Password:          req.Password,
		CurrentPassword:   req.CurrentPassword,
		IsLocalCredential: s.sinkAuthMethodOf(sink) == "owner_ipc",
	})
	if err != nil {
		if passwordErr, ok := err.(*daemonPasswordError); ok {
			s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, passwordErr.Error(), passwordErr.Code())
			return
		}
		slog.Error("daemon password update failed", "errorName", "PasswordPersistError")
		s.sendDaemonPasswordRPCError(ctx, sink, req.RequestID, err.Error(), "handler_error")
		return
	}

	disconnectedCount := 0
	if result.Changed && result.PasswordConfigured {
		closeReason := "Password required"
		if result.PreviousConfigured {
			closeReason = "Incorrect password"
		}
		disconnectedCount = s.evictPasswordSessionsSerialized(sink, closeReason)
	}
	if result.Changed {
		if result.PasswordConfigured && s.networkTunnel != nil {
			sessionID := s.clientSessionID(sink)
			s.networkTunnel.revokeUnprotected(struct {
				relayOnly       bool
				exceptSessionID string
			}{relayOnly: false, exceptSessionID: sessionID})
		}
		s.recordPasswordConfigSnapshot()
		if s.access != nil {
			changed, change := s.access.recordPasswordLoginChange()
			if change != nil {
				s.accessControl.apply(change)
			}
			if changed {
				s.notifyAccessAccountsChanged()
			}
		}
		if result.PasswordConfigured && s.access != nil {
			if device, ok := s.sinkProvenDeviceOf(sink); ok {
				if summary, change, err := s.access.enrollPasswordDeviceChange("ed25519", device.PublicKeyB64, device.Label, device.ClientType); err == nil {
					if change != nil {
						s.accessControl.apply(change)
					}
					if credentialID, _ := summary["id"].(string); credentialID != "" {
						s.adoptSinkCredential(sink, credentialID)
					}
				}
			}
		}
		s.ApplyRelayConfig(context.Background())
		s.broadcastServerInfoToAdmitted()
	}
	s.notifyConnectedClientsChanged()
	_ = s.sendSessionMsg(ctx, sink, "daemon.auth.password.set.response", map[string]any{
		"requestId":                req.RequestID,
		"passwordConfigured":       result.PasswordConfigured,
		"disconnectedSessionCount": disconnectedCount,
	})
}

// evictPasswordSessions closes every admitted session whose credential the new password
// invalidates. The caller, local-machine credentials and agent credentials stay connected.
func (s *Server) evictPasswordSessions(exceptSink frameSink, closeReason string) int {
	return s.evictClientSessionsMatching(exceptSink, closeReason, func(session *connectedClientSession) bool {
		switch session.AuthMethod {
		case "owner_ipc", "agent_credential":
			return false
		default:
			return true
		}
	})
}

func (s *Server) recordPasswordConfigSnapshot() {
	if s.store == nil {
		return
	}
	snapshot := s.daemonConfigSnapshot()
	s.mu.Lock()
	s.lastConfigSnapshot = snapshot
	s.mu.Unlock()
}

func (s *Server) broadcastServerInfoToAdmitted() {
	s.mu.Lock()
	sinks := make([]frameSink, 0, len(s.connections))
	for sink, admitted := range s.connections {
		if admitted {
			sinks = append(sinks, sink)
		}
	}
	s.mu.Unlock()
	for _, sink := range sinks {
		s.startBackgroundTask(func() {
			s.mu.Lock()
			admitted := s.connections[sink]
			s.mu.Unlock()
			if !admitted {
				return
			}
			sendCtx, cancel := context.WithTimeout(s.backgroundContext(), 2*time.Second)
			defer cancel()
			_ = s.sendSessionMsg(sendCtx, sink, "status", s.buildServerInfoPayloadForSink(sink))
		})
	}
}
