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
	s           *Server
	mu          sync.Mutex
	applyMu     sync.Mutex
	oauthMu     sync.Mutex
	stopped     bool
	active      bool
	auth        mcpServerAuth
	credentials *mcpCredentialStore
	approvals   *mcpApprovals
	oauth       *mcpOAuthServer
	tunnel      map[string]any
	// applyMu owns both listeners during a non-blocking provider switch.
	current       *mcpTunnel
	pending       *mcpTunnel
	statusSubs    map[int]func(map[string]any)
	accessSubs    map[int]func()
	nextSubID     int
	cleanups      []func()
	streamHandler http.Handler
	tunnelHandler http.Handler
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
	r.retire(&r.pending)
	r.retire(&r.current)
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
	// Stop serving before applying auth changes that would open the server.
	if !enabled || providerID == "" || mcpAuthIsOpen(nextAuth) {
		r.retire(&r.pending)
		r.retire(&r.current)
	}
	r.mu.Lock()
	r.auth = nextAuth
	r.active = enabled && !r.stopped
	r.mu.Unlock()
	if err := r.reconcileTunnel(enabled, providerID, !mcpAuthIsOpen(nextAuth)); err != nil {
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

type mcpTunnel struct {
	id, provider, owner string
	server              *http.Server
	ln                  net.Listener
	done                chan struct{}
}

func (t *mcpTunnel) stopListener() {
	_ = t.ln.Close()
	_ = t.server.Close()
	<-t.done
}

func (r *mcpServerRuntime) retire(slot **mcpTunnel) {
	t := *slot
	if t == nil {
		return
	}
	*slot = nil
	t.stopListener()
	if _, err := r.s.tunnelManager.closeExposureOwned(context.Background(), t.id, t.owner); err != nil {
		slog.Warn("MCP Server tunnel cleanup failed", "error", err, "id", t.id)
	}
}

func (r *mcpServerRuntime) openTunnel(providerID string) (*mcpTunnel, error) {
	manager := r.s.tunnelManager
	if manager == nil {
		return nil, newMCPServerError("unavailable", "Tunnels are unavailable")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	id := mcpTunnelExposureID
	if r.current != nil {
		id += "-" + randomHex(8)
	}
	t := &mcpTunnel{
		id: id, provider: providerID, owner: randomHex(8),
		server: &http.Server{Handler: r.tunnelHandler}, ln: ln, done: make(chan struct{}),
	}
	go func() {
		defer close(t.done)
		_ = t.server.Serve(ln)
	}()
	_, openErr := manager.openExposure(context.Background(), struct {
		providerID string
		host       string
		port       int
		id         string
		label      string
		slug       string
	}{
		providerID: providerID, host: "127.0.0.1", port: ln.Addr().(*net.TCPAddr).Port,
		id: id, label: "MCP Server", slug: "byspace-mcp",
	}, t.owner)
	if openErr != nil {
		t.stopListener()
		return nil, newMCPServerError(openErr.code, openErr.message)
	}
	return t, nil
}

func (r *mcpServerRuntime) reconcileTunnel(enabled bool, providerID string, authenticated bool) error {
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
	if r.pending != nil {
		if r.pending.provider == providerID {
			return r.refreshTunnel("")
		}
		r.retire(&r.pending)
	}
	if r.current != nil {
		current := r.s.tunnelManager.getExposureOwned(r.current.id, r.current.owner)
		if current != nil && current["state"] != "error" && r.current.provider == providerID {
			return r.refreshTunnel("")
		}
		if current == nil || current["state"] != "ready" {
			r.retire(&r.current)
		}
	}
	next, err := r.openTunnel(providerID)
	if err != nil {
		if r.current != nil {
			if restoreErr := r.restoreTunnel(); restoreErr != nil {
				return restoreErr
			}
			return err
		}
		r.setTunnel(map[string]any{"providerId": providerID, "state": "error", "url": nil, "stability": nil, "detail": nil, "error": err.Error()})
		return nil
	}
	if r.current == nil {
		r.current = next
	} else {
		r.pending = next
	}
	return r.refreshTunnel("")
}

// Roll back only the provider. A simultaneous edit to the manual URL or auth still applies.
func (r *mcpServerRuntime) restoreTunnel() error {
	r.retire(&r.pending)
	provider := r.current.provider
	err := r.s.updateMCPServerStoredConfig(func(stored *mcpServerStoredConfig) error {
		stored.TunnelProviderID = &provider
		return nil
	})
	r.refreshCurrentTunnel("")
	return err
}

// Read live records, never queued snapshots from a retired provider.
func (r *mcpServerRuntime) refreshTunnel(closeError string) error {
	if r.pending != nil {
		next := r.s.tunnelManager.getExposureOwned(r.pending.id, r.pending.owner)
		if next == nil || next["state"] == "error" || next["state"] == "closed" {
			return r.restoreTunnel()
		}
		if next["state"] != "ready" {
			r.setTunnel(mcpTunnelStatusFromExposure(next))
			return nil
		}
		rawURL, _ := next["url"].(string)
		if _, err := normalizeMCPServerPublicURL(rawURL); err != nil {
			return r.restoreTunnel()
		}
		r.retire(&r.current)
		r.current, r.pending = r.pending, nil
	}
	r.refreshCurrentTunnel(closeError)
	return nil
}

func (r *mcpServerRuntime) refreshCurrentTunnel(closeError string) {
	exposure := r.s.tunnelManager.getExposureOwned(r.current.id, r.current.owner)
	if exposure == nil {
		if closeError == "" {
			closeError = mcpUnrequestedCloseMessage
		}
		r.setTunnel(map[string]any{"providerId": r.current.provider, "state": "error", "url": nil, "stability": nil, "detail": nil, "error": closeError})
		r.retire(&r.current)
	} else {
		r.setTunnel(mcpTunnelStatusFromExposure(exposure))
	}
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
	r.applyMu.Lock()
	defer r.applyMu.Unlock()
	if (r.current == nil || event.ExposureID != r.current.id) && (r.pending == nil || event.ExposureID != r.pending.id) {
		return
	}
	if err := r.refreshTunnel(event.Error); err != nil {
		slog.Error("MCP Server could not restore its tunnel", "error", err)
	}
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

func (r *mcpServerRuntime) mcpURLs(stored mcpServerStoredConfig, tunnel map[string]any) []string {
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
	rawURL, _ := tunnel["url"].(string)
	if tunnelOrigin := mcpOriginOf(rawURL); tunnelOrigin != "" {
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
		"mcpUrls":   r.mcpURLs(stored, tunnel),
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
