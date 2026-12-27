package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/daemon"
)

const mcpTunnelExposureID = "mcp-server"
const mcpTunnelRequiresAuthMessage = "Keep Bearer tokens or OAuth on while a tunnel is set."
const mcpUnrequestedCloseMessage = "The tunnel provider closed the tunnel"

type mcpServerRuntime struct {
	s            *Server
	mu           sync.Mutex
	applyMu      sync.Mutex
	oauthMu      sync.Mutex
	stopped      bool
	active       bool
	auth         mcpServerAuth
	credentials  *mcpCredentialStore
	approvals    *mcpApprovals
	oauth        *mcpOAuthServer
	tunnel       map[string]any
	tunnelServer *http.Server
	tunnelLn     net.Listener
	tunnelPort   int
	// tunnelServeDone closes when the internal tunnel listener's Serve goroutine exits.
	tunnelServeDone chan struct{}
	statusSubs      map[int]func(map[string]any)
	accessSubs      map[int]func()
	nextSubID       int
	cleanups        []func()
	streamHandler   http.Handler
	tunnelHandler   http.Handler
}

func newMCPServerRuntime(s *Server) *mcpServerRuntime {
	r := &mcpServerRuntime{
		s: s, credentials: newMCPCredentialStore(s.homeDir), approvals: newMCPApprovals(time.Now),
		statusSubs: map[int]func(map[string]any){}, accessSubs: map[int]func(){},
	}
	stored := s.readMCPServerStoredConfig()
	r.auth = resolveMCPServerAuth(stored.Auth)
	r.streamHandler = newMCPStreamableHandler(r)
	r.tunnelHandler = mcpTunnelHTTPHandler(r)
	return r
}

func (r *mcpServerRuntime) start() {
	r.mu.Lock()
	r.cleanups = append(r.cleanups,
		r.credentials.subscribe(func() { r.emitAccess() }),
		r.approvals.subscribe(func() { r.emitAccess() }),
	)
	if r.s.tunnelManager != nil {
		r.cleanups = append(r.cleanups, r.s.tunnelManager.subscribe(r.onTunnelManagerEvent))
	}
	r.mu.Unlock()
	_ = r.apply()
}

func (r *mcpServerRuntime) stop() {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	r.active = false
	cleanups := append([]func(){}, r.cleanups...)
	r.cleanups = nil
	r.mu.Unlock()
	for _, cleanup := range cleanups {
		cleanup()
	}
	r.applyMu.Lock()
	if r.s.tunnelManager != nil {
		r.s.tunnelManager.closeExposure(context.Background(), mcpTunnelExposureID)
	}
	r.closeTunnelListener()
	r.applyMu.Unlock()
	r.approvals.clear()
}

func (r *mcpServerRuntime) daemonAddress() *mcpServerDaemonAddress {
	listen := mainListenValue(r.s.listenAddr)
	if listen == "" {
		return nil
	}
	target, err := daemon.ParseListenTarget(strings.TrimSpace(listen))
	if err != nil || target.Kind != "tcp" {
		return nil
	}
	if target.Port <= 0 {
		return nil
	}
	return &mcpServerDaemonAddress{Host: target.Host, Port: target.Port}
}

func (r *mcpServerRuntime) oauthAvailability() (server *mcpOAuthServer, unavailable string) {
	r.oauthMu.Lock()
	defer r.oauthMu.Unlock()
	if r.oauth != nil {
		return r.oauth, ""
	}
	key, err := loadMCPOAuthSigningKey(r.s.homeDir, time.Now)
	if err != nil {
		var signingErr *mcpSigningKeyError
		if ok := asMPCSignKeyError(err, &signingErr); ok {
			slog.Error("MCP Server refuses a damaged OAuth signing key", "error", err)
			return nil, err.Error()
		}
		slog.Error("MCP Server could not load its OAuth signing key", "error", err)
		return nil, "Sign-in is unavailable. See the daemon log."
	}
	r.oauth = newMCPOAuthServer(key, time.Now)
	return r.oauth, ""
}

func asMPCSignKeyError(err error, target **mcpSigningKeyError) bool {
	if typed, ok := err.(*mcpSigningKeyError); ok {
		*target = typed
		return true
	}
	return false
}

func (r *mcpServerRuntime) apply() error {
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	return r.reconcile()
}

func (r *mcpServerRuntime) reconcile() error {
	r.mu.Lock()
	stopped := r.stopped
	r.mu.Unlock()
	if stopped {
		return nil
	}
	stored := r.s.readMCPServerStoredConfig()
	enabled := stored.Enabled != nil && *stored.Enabled
	nextAuth := resolveMCPServerAuth(stored.Auth)
	providerID := ""
	if stored.TunnelProviderID != nil {
		providerID = strings.TrimSpace(*stored.TunnelProviderID)
	}
	if !enabled || !nextAuth.OAuth {
		r.approvals.clear()
	}
	var current map[string]any
	if r.s.tunnelManager != nil {
		current = r.s.tunnelManager.getExposure(mcpTunnelExposureID)
	}
	r.mu.Lock()
	listener := r.tunnelServer
	listenerPort := r.tunnelPort
	tunnelState := ""
	if r.tunnel != nil {
		if value, ok := r.tunnel["state"].(string); ok {
			tunnelState = value
		}
	}
	r.mu.Unlock()
	canOpen := enabled && providerID != "" && !mcpAuthIsOpen(nextAuth)
	keep := false
	if canOpen && current != nil && listener != nil && tunnelState != "error" && current["state"] != "error" {
		if currentProvider, _ := current["providerId"].(string); currentProvider == providerID {
			if target, ok := current["target"].(map[string]any); ok {
				host, _ := target["host"].(string)
				port := anyInt(target["port"])
				if host == "127.0.0.1" && port == listenerPort {
					keep = true
				}
			}
		}
	}
	if !keep {
		if current != nil && r.s.tunnelManager != nil {
			r.s.tunnelManager.closeExposure(context.Background(), mcpTunnelExposureID)
		}
		r.closeTunnelListener()
	}
	r.mu.Lock()
	r.auth = nextAuth
	r.active = enabled && !r.stopped
	r.mu.Unlock()
	if err := r.reconcileTunnel(enabled, providerID, !mcpAuthIsOpen(nextAuth), keep, stopped); err != nil {
		return err
	}
	if stored.PublicURL != nil && mcpServerConfigPublicURL(stored) == nil {
		slog.Warn("MCP Server ignores the saved public URL: it must use https, or http for localhost", "publicUrl", *stored.PublicURL)
	}
	r.emitStatus()
	return nil
}

func anyInt(value any) int {
	switch typed := value.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		n, _ := typed.Int64()
		return int(n)
	}
	return 0
}

func mcpNullableString(value any) any {
	if value == nil {
		return nil
	}
	if text, ok := value.(string); ok {
		return text
	}
	return nil
}

func mcpTunnelStatusFromExposure(exposure map[string]any) map[string]any {
	if exposure == nil {
		return nil
	}
	providerID, _ := exposure["providerId"].(string)
	state, _ := exposure["state"].(string)
	return map[string]any{
		"providerId": providerID,
		"state":      state,
		"url":        mcpNullableString(exposure["url"]),
		"stability":  mcpNullableString(exposure["stability"]),
		"detail":     mcpNullableString(exposure["detail"]),
		"error":      mcpNullableString(exposure["error"]),
	}
}

func (r *mcpServerRuntime) startTunnelListener() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	server := &http.Server{Handler: r.tunnelHandler}
	tcpAddr := ln.Addr().(*net.TCPAddr)
	done := make(chan struct{})
	r.mu.Lock()
	r.tunnelLn = ln
	r.tunnelServer = server
	r.tunnelPort = tcpAddr.Port
	r.tunnelServeDone = done
	r.mu.Unlock()
	go func() {
		defer close(done)
		_ = server.Serve(ln)
	}()
	slog.Info("MCP Server internal tunnel listener started", "host", "127.0.0.1", "port", tcpAddr.Port)
	return tcpAddr.Port, nil
}

func (r *mcpServerRuntime) closeTunnelListener() {
	r.mu.Lock()
	server := r.tunnelServer
	ln := r.tunnelLn
	done := r.tunnelServeDone
	r.tunnelServer = nil
	r.tunnelLn = nil
	r.tunnelPort = 0
	r.tunnelServeDone = nil
	r.mu.Unlock()
	if ln != nil {
		_ = ln.Close()
	}
	if server != nil {
		_ = server.Close()
	}
	if done != nil {
		<-done
	}
}

func (r *mcpServerRuntime) reconcileTunnel(enabled bool, providerID string, authenticated bool, keepCurrent bool, stopped bool) error {
	if providerID == "" {
		r.setTunnel(nil)
		return nil
	}
	if !authenticated {
		slog.Warn("MCP Server refuses to open a tunnel while Bearer tokens and OAuth are off", "providerId", providerID)
		r.setTunnel(map[string]any{
			"providerId": providerID, "state": "error", "url": nil, "stability": nil,
			"detail": nil, "error": mcpTunnelRequiresAuthMessage,
		})
		return nil
	}
	if !enabled {
		r.setTunnel(map[string]any{
			"providerId": providerID, "state": "closed", "url": nil, "stability": nil,
			"detail": nil, "error": nil,
		})
		return nil
	}
	if keepCurrent || stopped {
		if r.s.tunnelManager != nil {
			if exposure := r.s.tunnelManager.getExposure(mcpTunnelExposureID); exposure != nil {
				r.setTunnel(mcpTunnelStatusFromExposure(exposure))
			}
		}
		return nil
	}
	port, err := r.startTunnelListener()
	if err != nil {
		r.setTunnel(map[string]any{
			"providerId": providerID, "state": "error", "url": nil, "stability": nil,
			"detail": nil, "error": err.Error(),
		})
		return nil
	}
	if r.s.tunnelManager == nil {
		r.closeTunnelListener()
		r.setTunnel(map[string]any{
			"providerId": providerID, "state": "error", "url": nil, "stability": nil,
			"detail": nil, "error": "Tunnels are unavailable",
		})
		return nil
	}
	_, openErr := r.s.tunnelManager.open(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{
		providerID: providerID, host: "127.0.0.1", port: port,
		id: mcpTunnelExposureID, label: "MCP Server", slug: "byspace-mcp",
	})
	if openErr != nil {
		r.closeTunnelListener()
		slog.Warn("MCP Server could not open its tunnel", "error", openErr, "providerId", providerID)
		r.setTunnel(map[string]any{
			"providerId": providerID, "state": "error", "url": nil, "stability": nil,
			"detail": nil, "error": openErr.message,
		})
		return nil
	}
	exposure := r.s.tunnelManager.getExposure(mcpTunnelExposureID)
	if exposure != nil {
		r.setTunnel(mcpTunnelStatusFromExposure(exposure))
	}
	return nil
}

func (r *mcpServerRuntime) setTunnel(tunnel map[string]any) {
	r.mu.Lock()
	r.tunnel = tunnel
	r.mu.Unlock()
}

func (r *mcpServerRuntime) onTunnelManagerEvent(event tunnelManagerEvent) {
	if event.Kind == "providers.changed" {
		_ = r.apply()
		return
	}
	if event.ExposureID != mcpTunnelExposureID {
		return
	}
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	r.handleExposureChangedLocked(event.Error)
}

func (r *mcpServerRuntime) handleExposureChangedLocked(closeError string) {
	stored := r.s.readMCPServerStoredConfig()
	if stored.Enabled == nil || !*stored.Enabled {
		return
	}
	auth := resolveMCPServerAuth(stored.Auth)
	if mcpAuthIsOpen(auth) || stored.TunnelProviderID == nil {
		return
	}
	r.mu.Lock()
	active := r.active
	r.mu.Unlock()
	if !active {
		return
	}
	var exposure map[string]any
	if r.s.tunnelManager != nil {
		exposure = r.s.tunnelManager.getExposure(mcpTunnelExposureID)
	}
	if exposure == nil {
		providerID := strings.TrimSpace(*stored.TunnelProviderID)
		r.mu.Lock()
		current := r.tunnel
		currentProvider := ""
		currentState := ""
		if current != nil {
			currentProvider, _ = current["providerId"].(string)
			currentState, _ = current["state"].(string)
		}
		r.mu.Unlock()
		if currentProvider == providerID && currentState != "error" {
			message := mcpUnrequestedCloseMessage
			if closeError != "" {
				message = closeError
			}
			r.setTunnel(map[string]any{
				"providerId": providerID, "state": "error", "url": nil, "stability": nil,
				"detail": nil, "error": message,
			})
			r.closeTunnelListener()
			r.emitStatus()
		}
		return
	}
	status := mcpTunnelStatusFromExposure(exposure)
	r.setTunnel(status)
	r.emitStatus()
}

func (r *mcpServerRuntime) publicURL() *string {
	stored := r.s.readMCPServerStoredConfig()
	return mcpServerConfigPublicURL(stored)
}

func (r *mcpServerRuntime) tunnelOrigin() string {
	r.mu.Lock()
	tunnel := r.tunnel
	r.mu.Unlock()
	if tunnel == nil {
		return ""
	}
	rawURL, _ := tunnel["url"].(string)
	if rawURL == "" {
		return ""
	}
	return mcpOriginOf(rawURL)
}

func (r *mcpServerRuntime) mcpURLs(stored mcpServerStoredConfig) []string {
	if stored.Enabled == nil || !*stored.Enabled {
		return []string{}
	}
	urls := make([]string, 0, 4)
	add := func(value string) {
		if value == "" {
			return
		}
		for _, existing := range urls {
			if existing == value {
				return
			}
		}
		urls = append(urls, value)
	}
	if publicURL := mcpServerConfigPublicURL(stored); publicURL != nil {
		add(*publicURL + "/mcp")
	}
	if tunnelOrigin := r.tunnelOrigin(); tunnelOrigin != "" {
		add(tunnelOrigin + "/mcp")
	}
	if address := r.daemonAddress(); address != nil {
		if isUnspecifiedHost(address.Host) {
			for _, lan := range mcpLANAddresses() {
				add("http://" + net.JoinHostPort(lan, intToString(address.Port)) + "/mcp")
			}
		}
		add("http://" + net.JoinHostPort(reachableMCPHost(address.Host), intToString(address.Port)) + "/mcp")
	}
	return urls
}

func (r *mcpServerRuntime) getStatus() map[string]any {
	stored := r.s.readMCPServerStoredConfig()
	enabled := stored.Enabled != nil && *stored.Enabled
	auth := resolveMCPServerAuth(stored.Auth)
	r.mu.Lock()
	var tunnel map[string]any
	if r.tunnel != nil {
		tunnel = make(map[string]any, len(r.tunnel))
		for key, value := range r.tunnel {
			tunnel[key] = value
		}
	}
	r.mu.Unlock()
	defaultPermissions := auth.DefaultPermissions
	if defaultPermissions == nil {
		defaultPermissions = []string{}
	}
	return map[string]any{
		"enabled":   enabled,
		"tunnel":    tunnel,
		"publicUrl": mcpNullableStringOrValue(mcpServerConfigPublicURL(stored)),
		"mcpUrls":   r.mcpURLs(stored),
		"auth": map[string]any{
			"bearerTokens":       auth.BearerTokens,
			"oauth":              auth.OAuth,
			"defaultPermissions": defaultPermissions,
		},
	}
}

func mcpNullableStringOrValue(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func (r *mcpServerRuntime) getAccess() map[string]any {
	return map[string]any{
		"credentials": r.credentials.credentialsPayload(),
		"approvals":   r.approvals.list(),
	}
}

func (r *mcpServerRuntime) subscribeStatus(listener func(map[string]any)) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.nextSubID
	r.nextSubID++
	r.statusSubs[id] = listener
	return func() {
		r.mu.Lock()
		delete(r.statusSubs, id)
		r.mu.Unlock()
	}
}

func (r *mcpServerRuntime) subscribeAccess(listener func()) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.nextSubID
	r.nextSubID++
	r.accessSubs[id] = listener
	return func() {
		r.mu.Lock()
		delete(r.accessSubs, id)
		r.mu.Unlock()
	}
}

func (r *mcpServerRuntime) listenerCounts() (status, access int) {
	if r == nil {
		return 0, 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.statusSubs), len(r.accessSubs)
}

func (r *mcpServerRuntime) emitStatus() {
	status := r.getStatus()
	r.mu.Lock()
	listeners := make([]func(map[string]any), 0, len(r.statusSubs))
	for _, listener := range r.statusSubs {
		listeners = append(listeners, listener)
	}
	r.mu.Unlock()
	for _, listener := range listeners {
		listener(status)
	}
}

func (r *mcpServerRuntime) emitAccess() {
	r.mu.Lock()
	listeners := make([]func(), 0, len(r.accessSubs))
	for _, listener := range r.accessSubs {
		listeners = append(listeners, listener)
	}
	r.mu.Unlock()
	for _, listener := range listeners {
		listener()
	}
}

func (r *mcpServerRuntime) createToken(label string, permissions []string, expiresAt *string, grantor []string) (map[string]any, string, error) {
	granted := map[string]struct{}{}
	for _, permission := range grantor {
		granted[permission] = struct{}{}
	}
	if err := assertMCPPermissionSubset(permissions, granted); err != nil {
		return nil, "", err
	}
	cleanLabel, err := cleanMCPLabel(label)
	if err != nil {
		return nil, "", err
	}
	if expiresAt != nil {
		parsed, parseErr := time.Parse(time.RFC3339Nano, *expiresAt)
		if parseErr != nil || !parsed.After(time.Now()) {
			return nil, "", newMCPServerError("invalid_config", "The expiry must be a future date.")
		}
		canonical, ok := canonicalMCPTimestamp(*expiresAt)
		if !ok {
			return nil, "", newMCPServerError("invalid_config", "The expiry must be a future date.")
		}
		expiresAt = &canonical
	}
	credential, token, issueErr := r.credentials.issue(cleanLabel, "token", permissions, expiresAt, nil)
	if issueErr != nil {
		if _, ok := issueErr.(*mcpCredentialLimitError); ok {
			return nil, "", newMCPServerError("limit_reached", issueErr.Error())
		}
		return nil, "", issueErr
	}
	return credential, token, nil
}

func (r *mcpServerRuntime) decideApproval(approvalID string, approve bool, permissions []string, grantor []string) error {
	if approve {
		granted := map[string]struct{}{}
		for _, permission := range grantor {
			granted[permission] = struct{}{}
		}
		if err := assertMCPPermissionSubset(permissions, granted); err != nil {
			return err
		}
	}
	if !r.approvals.decide(approvalID, approve, permissions) {
		return newMCPServerError("approval_not_found", "This sign-in is no longer waiting. Ask the app to start again.")
	}
	return nil
}

func (r *mcpServerRuntime) createApprovalCode(permissions []string, grantor []string) (string, string, error) {
	granted := map[string]struct{}{}
	for _, permission := range grantor {
		granted[permission] = struct{}{}
	}
	if err := assertMCPPermissionSubset(permissions, granted); err != nil {
		return "", "", err
	}
	auth := resolveMCPServerAuth(r.s.readMCPServerStoredConfig().Auth)
	if !auth.OAuth {
		return "", "", newMCPServerError("unavailable", "Turn on OAuth before creating an approval code.")
	}
	if _, unavailable := r.oauthAvailability(); unavailable != "" {
		return "", "", newMCPServerError("unavailable", unavailable)
	}
	code, expiresAt, err := r.approvals.createCode(permissions)
	if err != nil {
		if _, ok := err.(*mcpApprovalLimitError); ok {
			return "", "", newMCPServerError("limit_reached", err.Error())
		}
		return "", "", err
	}
	return code, expiresAt, nil
}

func (s *Server) mcpServerStatusPayload() map[string]any {
	if s.mcpServer == nil {
		return map[string]any{
			"enabled": false, "tunnel": nil, "publicUrl": nil, "mcpUrls": []string{},
			"auth": map[string]any{"bearerTokens": true, "oauth": false, "defaultPermissions": []string{}},
		}
	}
	return s.mcpServer.getStatus()
}

func (r *mcpServerRuntime) resolveOrigin(req *http.Request, tunnelMode bool) string {
	if tunnelMode {
		return r.tunnelOrigin()
	}
	host := req.Host
	forwarded := req.Header.Get("X-Forwarded-Host")
	origins := mcpKnownOrigins(r.daemonAddress(), r.publicURL())
	return mcpResolveRequestOrigin(origins, host, forwarded)
}

func mcpRequestBaseURL(req *http.Request) string {
	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + req.Host
}

func mcpParseURLHost(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Host
}
