package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func mcpTestBoolPtr(value bool) *bool       { return &value }
func mcpTestStringPtr(value string) *string { return &value }

func TestMCPCredentialStorePersistsHashesAndLifecycle(t *testing.T) {
	home := t.TempDir()
	store := newMCPCredentialStore(home)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	store.now = func() time.Time { return now }
	credential, token, err := store.issue("App", "token", []string{"daemon.read", "daemon.read", "workspace.read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !mcpTokenPattern.MatchString(token) {
		t.Fatalf("token format: %q", token)
	}
	if permissions := credential["permissions"].([]string); len(permissions) != 2 {
		t.Fatalf("permissions not deduped: %v", permissions)
	}
	raw, err := os.ReadFile(store.path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token[len("pmcp_"):]) {
		t.Fatal("store persisted the bearer token instead of only its hash")
	}
	if !strings.Contains(string(raw), hashMCPSecret(token[len("pmcp_")+17:])) {
		t.Fatal("store missing sha256 hash")
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(store.path()); err == nil && info.Mode().Perm() != 0o600 {
			t.Fatalf("credentials file mode = %o", info.Mode().Perm())
		}
	}
	reopened := newMCPCredentialStore(home)
	reopened.now = func() time.Time { return now }
	accepted := map[string]struct{}{"token": {}}
	auth := reopened.authenticate(token, accepted)
	if auth == nil || auth.ID != credential["id"] {
		t.Fatalf("reopened auth = %+v", auth)
	}
	// Only accepted kinds authenticate.
	if reopened.authenticate(token, map[string]struct{}{"oauth": {}}) != nil {
		t.Fatal("token must not authenticate when only oauth is accepted")
	}
	// Last use is rewritten at most once a minute.
	now = now.Add(30 * time.Second)
	_ = reopened.authenticate(token, accepted)
	if list := reopened.list(); list[0].LastUsedAt == nil || *list[0].LastUsedAt == now.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("lastUsedAt rewrote too early: %+v", list[0].LastUsedAt)
	}
	now = now.Add(31 * time.Second)
	_ = reopened.authenticate(token, accepted)
	if list := reopened.list(); list[0].LastUsedAt == nil || *list[0].LastUsedAt != now.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("lastUsedAt did not update after interval: %+v", list[0].LastUsedAt)
	}
	expires := now.Add(time.Minute).UTC().Format(time.RFC3339Nano)
	expiring, expiringToken, err := reopened.issue("Expiring", "token", []string{"daemon.read"}, &expires, nil)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.authenticate(expiringToken, accepted) == nil {
		t.Fatal("expiring token should authenticate before expiry")
	}
	now = now.Add(time.Minute)
	if reopened.authenticate(expiringToken, accepted) != nil {
		t.Fatal("expired token must not authenticate")
	}
	if !reopened.revoke(expiring["id"].(string)) || reopened.revoke(expiring["id"].(string)) {
		t.Fatal("revoke should return true then false")
	}
}

func TestMCPApprovalsLimitsExpiryAndCodes(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	approvals := newMCPApprovals(func() time.Time { return now })
	request := mcpOAuthAuthorizationRequest{
		Client:      mcpOAuthClient{ClientID: "client", Name: "Test App", RedirectURIs: []string{"https://app.example/cb"}},
		RedirectURI: "https://app.example/cb", CodeChallenge: strings.Repeat("c", 43),
		State: "s", HasState: true, Resource: "http://127.0.0.1:6770/mcp", Issuer: "http://127.0.0.1:6770",
	}
	browserKey, approval, err := approvals.open(request)
	if err != nil {
		t.Fatal(err)
	}
	if approval["clientName"] != "Test App" || approval["redirectHost"] != "app.example" {
		t.Fatalf("approval = %+v", approval)
	}
	if code, _ := approval["verificationCode"].(string); len(code) != 7 || code[3] != '-' {
		t.Fatalf("verification code = %q", code)
	}
	if _, _, err := approvals.open(mcpOAuthAuthorizationRequest{
		Client: request.Client, RedirectURI: request.RedirectURI, CodeChallenge: strings.Repeat("d", 43),
		State: "other", HasState: true, Resource: request.Resource, Issuer: request.Issuer,
	}); err != nil {
		t.Fatal(err)
	}
	// Reopening the same attempt returns the same waiting approval.
	againKey, again, err := approvals.open(mcpOAuthAuthorizationRequest{
		Client: request.Client, RedirectURI: request.RedirectURI, CodeChallenge: strings.Repeat("c", 43),
		State: "reloaded", HasState: true, Resource: request.Resource, Issuer: request.Issuer,
	})
	if err != nil || againKey != browserKey || again["id"] != approval["id"] {
		t.Fatalf("reopen = %s %+v err=%v", againKey, again, err)
	}
	if len(approvals.list()) != 2 {
		t.Fatalf("list len = %d", len(approvals.list()))
	}
	if !approvals.decide(approval["id"].(string), true, []string{"daemon.read"}) {
		t.Fatal("decide approve failed")
	}
	if approvals.decide(approval["id"].(string), false, nil) {
		t.Fatal("decide twice must fail")
	}
	_, _, outcome, found := approvals.find(browserKey)
	if !found || outcome.State != "approved" || len(outcome.Permissions) != 1 {
		t.Fatalf("find outcome = %+v found=%v", outcome, found)
	}
	if len(approvals.list()) != 1 {
		t.Fatalf("decided approval still listed")
	}
	approvals.finish(browserKey)
	if _, _, _, found := approvals.find(browserKey); found {
		t.Fatal("finish did not remove approval")
	}
	// Expiry.
	now = now.Add(3 * time.Minute)
	if _, _, _, found := approvals.find(browserKey); found {
		t.Fatal("browser key should expire")
	}
	// Approval codes are single use and forgive look-alike characters.
	code, expiresAt, err := approvals.createCode([]string{"workspace.read"})
	if err != nil {
		t.Fatal(err)
	}
	if parsed, parseErr := time.Parse(time.RFC3339Nano, expiresAt); parseErr != nil || !parsed.After(now) {
		t.Fatalf("code expiry = %q", expiresAt)
	}
	typed := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(code), "-", " "), "1", "l"), "0", "o")
	if got := approvals.redeemCode(request, typed); len(got) != 1 || got[0] != "workspace.read" {
		t.Fatalf("redeemed = %v", got)
	}
	if approvals.redeemCode(request, code) != nil {
		t.Fatal("code must be single use")
	}
	code2, _, _ := approvals.createCode([]string{"daemon.read"})
	now = now.Add(10 * time.Minute)
	if approvals.redeemCode(request, code2) != nil {
		t.Fatal("expired code must not redeem")
	}
}

func TestMCPOAuthRegistrationChecksAndExchange(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	server := newMCPOAuthServer([]byte("01234567890123456789012345678901"), func() time.Time { return now })
	registered := server.register(map[string]any{
		"client_name":   "Claude",
		"redirect_uris": []any{"https://app.example/cb", "http://127.0.0.1/cb"},
	})
	if !registered.OK || registered.Client.Name != "Claude" {
		t.Fatalf("register = %+v", registered)
	}
	urls := mcpOAuthURLsForBase("https://abc.tunnel.example")
	verifier := randomBase64URL(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	query := url.Values{
		"response_type": {"code"}, "client_id": {registered.Client.ClientID},
		"redirect_uri": {"https://app.example/cb"}, "code_challenge": {challenge},
		"code_challenge_method": {"S256"}, "state": {"xyz"}, "resource": {urls.Resource},
	}
	check := server.checkAuthorization(query, urls)
	if check.Kind != "valid" || check.Request.Issuer != urls.Issuer {
		t.Fatalf("check = %+v", check)
	}
	// Loopback redirects match regardless of port; HTTPS redirects match exactly.
	if !mcpRedirectsMatch("http://127.0.0.1/cb", "http://127.0.0.1:1234/cb") {
		t.Fatal("loopback port should be ignored")
	}
	if mcpRedirectsMatch("https://app.example/cb", "https://app.example:443/cb") {
		t.Fatal("https redirect should match exactly")
	}
	// Wrong resource is a redirect error naming only our resource.
	badResource := url.Values{}
	for key, values := range query {
		badResource[key] = values
	}
	badResource.Set("resource", "https://other.example/mcp")
	if check := server.checkAuthorization(badResource, urls); check.Kind != "redirect_error" || !strings.Contains(check.RedirectTo, "invalid_target") {
		t.Fatalf("bad resource check = %+v", check)
	}
	redirect := server.approve(check.Request, []string{"daemon.read"})
	parsed, err := url.Parse(redirect)
	if err != nil {
		t.Fatal(err)
	}
	redirectCode := parsed.Query().Get("code")
	if redirectCode == "" || parsed.Query().Get("state") != "xyz" || parsed.Query().Get("iss") != urls.Issuer {
		t.Fatalf("redirect = %s", redirect)
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {redirectCode},
		"redirect_uri": {"https://app.example/cb"}, "client_id": {registered.Client.ClientID},
		"code_verifier": {verifier},
	}
	exchanged := server.exchange(form, urls)
	if !exchanged.OK || exchanged.Grant.ClientName != "Claude" || len(exchanged.Grant.Permissions) != 1 {
		t.Fatalf("exchange = %+v", exchanged)
	}
	if again := server.exchange(form, urls); again.OK || again.Error != "invalid_grant" {
		t.Fatalf("replay = %+v", again)
	}
}

type mcpHeaderRoundTripper struct {
	base   http.RoundTripper
	header http.Header
}

func (rt mcpHeaderRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for key, values := range rt.header {
		clone.Header[key] = append([]string(nil), values...)
	}
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(clone)
}

func listMCPToolsAt(t *testing.T, endpoint, token string) ([]string, error) {
	t.Helper()
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0.0.0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: endpoint, HTTPClient: &http.Client{Transport: mcpHeaderRoundTripper{header: header}},
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	result, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names, nil
}

func TestMCPHTTPServerAuthToolPermissionsAndOAuth(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	parsed, _ := url.Parse(ts.URL)
	srv.mu.Lock()
	srv.listenAddr = parsed.Host
	srv.mu.Unlock()
	allPerms := authz.OwnerPermissions()
	ctx := context.Background()

	if status := srv.mcpServer.getStatus(); status["enabled"] != false {
		t.Fatalf("initial status = %+v", status)
	}
	if resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader("{}")); err != nil || resp.StatusCode != 404 {
		t.Fatalf("disabled /mcp status = %v err=%v", resp, err)
	}
	_, err := srv.configureMCPServer(mcpServerConfigPatch{Enabled: mcpTestBoolPtr(true)}, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	// Bearer tokens are required by default: no token is refused.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 401 || resp.Header.Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("missing token = %d header=%q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
	resp.Body.Close()
	// Invalid token gets an invalid_token challenge.
	invalidReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader("{}"))
	invalidReq.Header.Set("Authorization", "Bearer pmcp_nonsense")
	invalidResp, err := http.DefaultClient.Do(invalidReq)
	if err != nil {
		t.Fatal(err)
	}
	if invalidResp.StatusCode != 401 || invalidResp.Header.Get("WWW-Authenticate") != `Bearer error="invalid_token"` {
		t.Fatalf("invalid token = %d header=%q", invalidResp.StatusCode, invalidResp.Header.Get("WWW-Authenticate"))
	}
	invalidResp.Body.Close()
	// Browser Origin is refused before auth.
	originReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader("{}"))
	originReq.Header.Set("Origin", "https://evil.example")
	originResp, _ := http.DefaultClient.Do(originReq)
	if originResp.StatusCode != 403 {
		t.Fatalf("origin response = %d", originResp.StatusCode)
	}
	originResp.Body.Close()

	credential, token, err := srv.mcpServer.createToken("Reader", []string{"daemon.read"}, nil, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := credential["id"]; !ok {
		t.Fatalf("credential = %+v", credential)
	}
	tools, err := listMCPToolsAt(t, ts.URL+"/mcp", token)
	if err != nil {
		t.Fatal(err)
	}
	hasHosts := false
	for _, name := range tools {
		if name == "list_hosts" {
			hasHosts = true
		}
		if name == "create_agent" || name == "list_agents" {
			t.Fatalf("daemon.read token exposed tool %s (tools=%v)", name, tools)
		}
	}
	if !hasHosts {
		t.Fatalf("daemon.read tools missing list_hosts: %v", tools)
	}
	// Wrong token is refused; revoke refuses immediately.
	if _, err := listMCPToolsAt(t, ts.URL+"/mcp", token+"x"); err == nil {
		t.Fatal("tampered token must be refused")
	}
	if !srv.mcpServer.credentials.revoke(credential["id"].(string)) {
		t.Fatal("revoke failed")
	}
	if _, err := listMCPToolsAt(t, ts.URL+"/mcp", token); err == nil {
		t.Fatal("revoked token must be refused")
	}

	// Open mode grants default permissions when both auth methods are off.
	_, err = srv.configureMCPServer(mcpServerConfigPatch{
		Auth: &mcpServerAuthPatch{
			BearerTokens: mcpTestBoolPtr(false), DefaultPermissions: []string{"workspace.read"}, DefaultPermissionsSet: true,
		},
	}, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	openTools, err := listMCPToolsAt(t, ts.URL+"/mcp", "")
	if err != nil {
		t.Fatal(err)
	}
	hasWorkspaces := false
	for _, name := range openTools {
		if name == "list_workspaces" {
			hasWorkspaces = true
		}
		if name == "create_agent" {
			t.Fatal("default workspace.read must not expose write tools")
		}
	}
	if !hasWorkspaces {
		t.Fatalf("open mode tools = %v", openTools)
	}
	// GET with open auth is 405 with Allow: POST.
	getResp, _ := http.Get(ts.URL + "/mcp")
	if getResp.StatusCode != 405 || getResp.Header.Get("Allow") != "POST" {
		t.Fatalf("GET /mcp = %d allow=%q", getResp.StatusCode, getResp.Header.Get("Allow"))
	}
	getResp.Body.Close()

	// Turn on OAuth alongside tokens and complete the approval + token exchange flow.
	_, err = srv.configureMCPServer(mcpServerConfigPatch{
		Auth: &mcpServerAuthPatch{BearerTokens: mcpTestBoolPtr(true), OAuth: mcpTestBoolPtr(true)},
	}, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	registerBody := `{"client_name":"Claude","redirect_uris":["https://app.example/callback"]}`
	registerResp, err := client.Post(ts.URL+"/oauth/register", "application/json", strings.NewReader(registerBody))
	if err != nil || registerResp.StatusCode != 201 {
		t.Fatalf("register status = %v err=%v", registerResp, err)
	}
	var registration struct {
		ClientID string `json:"client_id"`
	}
	_ = json.NewDecoder(registerResp.Body).Decode(&registration)
	registerResp.Body.Close()
	verifier := randomBase64URL(32)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	query := url.Values{
		"response_type": {"code"}, "client_id": {registration.ClientID},
		"redirect_uri": {"https://app.example/callback"}, "code_challenge": {challenge},
		"code_challenge_method": {"S256"}, "state": {"xyz"}, "resource": {ts.URL + "/mcp"},
	}
	authorizeResp, err := client.Get(ts.URL + "/oauth/authorize?" + query.Encode())
	if err != nil || authorizeResp.StatusCode != 303 {
		t.Fatalf("authorize status = %v err=%v", authorizeResp, err)
	}
	pending := authorizeResp.Header.Get("Location")
	authorizeResp.Body.Close()
	if !strings.HasPrefix(pending, "/oauth/authorize/pending/") {
		t.Fatalf("pending location = %q", pending)
	}
	waitingResp, err := http.Get(ts.URL + pending)
	if err != nil || waitingResp.StatusCode != 200 {
		t.Fatalf("waiting page = %v err=%v", waitingResp, err)
	}
	pendingList := srv.mcpServer.approvals.list()
	if len(pendingList) != 1 {
		t.Fatalf("approvals = %+v", pendingList)
	}
	decided := pendingList[0]
	if err := srv.mcpServer.decideApproval(decided["id"].(string), true, []string{"workspace.read"}, allPerms); err != nil {
		t.Fatal(err)
	}
	approvedResp, err := client.Get(ts.URL + pending)
	if err != nil || approvedResp.StatusCode != 303 {
		t.Fatalf("approved redirect = %v err=%v", approvedResp, err)
	}
	returned, _ := url.Parse(approvedResp.Header.Get("Location"))
	approvedResp.Body.Close()
	if returned.Query().Get("state") != "xyz" || returned.Query().Get("iss") != ts.URL {
		t.Fatalf("returned redirect = %s", returned)
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {returned.Query().Get("code")},
		"redirect_uri": {"https://app.example/callback"}, "client_id": {registration.ClientID},
		"code_verifier": {verifier},
	}
	tokenResp, err := http.PostForm(ts.URL+"/oauth/token", form)
	if err != nil || tokenResp.StatusCode != 200 {
		t.Fatalf("token exchange = %v err=%v", tokenResp, err)
	}
	var tokenPayload struct {
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
	}
	_ = json.NewDecoder(tokenResp.Body).Decode(&tokenPayload)
	tokenResp.Body.Close()
	if tokenPayload.TokenType != "Bearer" || tokenPayload.AccessToken == "" {
		t.Fatalf("token payload = %+v", tokenPayload)
	}
	oauthTools, err := listMCPToolsAt(t, ts.URL+"/mcp", tokenPayload.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	foundAgentList := false
	for _, name := range oauthTools {
		if name == "list_agents" {
			foundAgentList = true
		}
		if name == "create_agent" {
			t.Fatal("oauth token must not expose write tools")
		}
	}
	if !foundAgentList {
		t.Fatalf("oauth tools = %v", oauthTools)
	}
	access := srv.mcpServer.getAccess()
	credentials := access["credentials"].([]map[string]any)
	if len(credentials) != 1 || credentials[0]["authKind"] != "oauth" || credentials[0]["redirectHost"] != "app.example" {
		t.Fatalf("oauth credential = %+v", credentials)
	}
	// Approval codes approve a sign-in without an in-app decision and settle waiting entries.
	code, _, err := srv.mcpServer.createApprovalCode([]string{"daemon.read"}, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	codeAuthResp, err := client.Get(ts.URL + "/oauth/authorize?" + query.Encode())
	if err != nil || codeAuthResp.StatusCode != 303 {
		t.Fatalf("second authorize = %v err=%v", codeAuthResp, err)
	}
	codePending := codeAuthResp.Header.Get("Location")
	codeAuthResp.Body.Close()
	if len(srv.mcpServer.approvals.list()) != 1 {
		t.Fatalf("expected waiting sign-in")
	}
	codeForm, _ := client.PostForm(ts.URL+"/oauth/authorize/code?"+query.Encode(), url.Values{"code": {code}})
	if codeForm.StatusCode != 303 {
		t.Fatalf("code post status = %d", codeForm.StatusCode)
	}
	codeReturned, _ := url.Parse(codeForm.Header.Get("Location"))
	codeForm.Body.Close()
	codeGrant := srv.mcpServer.oauth.exchange(url.Values{
		"grant_type": {"authorization_code"}, "code": {codeReturned.Query().Get("code")},
		"redirect_uri": {"https://app.example/callback"}, "client_id": {registration.ClientID},
		"code_verifier": {verifier},
	}, mcpOAuthURLsForBase(ts.URL))
	if !codeGrant.OK || len(codeGrant.Grant.Permissions) != 1 || codeGrant.Grant.Permissions[0] != "daemon.read" {
		t.Fatalf("code grant = %+v", codeGrant)
	}
	_ = codePending
	if len(srv.mcpServer.approvals.list()) != 0 {
		t.Fatal("code redemption did not settle waiting approval")
	}
	_ = ctx
}

type mcpFakeTunnelHandle struct{ closed bool }

func (h *mcpFakeTunnelHandle) Close() error { h.closed = true; return nil }

type mcpFakeTunnelProvider struct {
	id     string
	url    string
	opened []map[string]any
	handle *mcpFakeTunnelHandle
	events *tunnelExposureProviderEvents
}

func (p *mcpFakeTunnelProvider) ID() string {
	if p.id != "" {
		return p.id
	}
	return "fake"
}
func (p *mcpFakeTunnelProvider) PluginID() string    { return "fake-plugin" }
func (p *mcpFakeTunnelProvider) Label() string       { return "Fake" }
func (p *mcpFakeTunnelProvider) Description() string { return "" }
func (p *mcpFakeTunnelProvider) DocsURL() string     { return "" }
func (p *mcpFakeTunnelProvider) Status(context.Context) map[string]any {
	return map[string]any{"status": "available"}
}
func (p *mcpFakeTunnelProvider) Open(_ context.Context, _ string, target map[string]any, events tunnelExposureProviderEvents) (tunnelExposureHandle, error) {
	p.opened = append(p.opened, target)
	p.events = &events
	go events.OnEvent("ready", p.url, "ephemeral", "", "")
	return p.handle, nil
}

func TestMCPHTTPServerTunnelRulesAndAuth(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	parsed, _ := url.Parse(ts.URL)
	srv.mu.Lock()
	srv.listenAddr = parsed.Host
	srv.mu.Unlock()
	allPerms := authz.OwnerPermissions()
	provider := &mcpFakeTunnelProvider{url: "https://saved.tunnel.example", handle: &mcpFakeTunnelHandle{}}
	if err := srv.tunnelManager.registerProvider(provider); err != nil {
		t.Fatal(err)
	}
	// A tunnel cannot be configured while both auth methods are off.
	_, err := srv.configureMCPServer(mcpServerConfigPatch{
		Enabled: mcpTestBoolPtr(true), TunnelProviderID: mcpTestStringPtr("fake"), TunnelProviderIDSet: true,
		Auth: &mcpServerAuthPatch{BearerTokens: mcpTestBoolPtr(false)},
	}, allPerms)
	if err == nil || !strings.Contains(err.Error(), "Keep Bearer tokens or OAuth on") {
		t.Fatalf("open tunnel config err = %v", err)
	}
	// Disabled with a saved tunnel reports closed and does not open the provider.
	status, err := srv.configureMCPServer(mcpServerConfigPatch{
		Enabled: mcpTestBoolPtr(false), TunnelProviderID: mcpTestStringPtr("fake"), TunnelProviderIDSet: true,
	}, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	tunnel := status["tunnel"].(map[string]any)
	if tunnel["providerId"] != "fake" || tunnel["state"] != "closed" || len(provider.opened) != 0 {
		t.Fatalf("disabled tunnel status = %+v opened=%v", tunnel, provider.opened)
	}
	// Enabling opens an ephemeral loopback listener and exposes it through the provider.
	if _, err := srv.configureMCPServer(mcpServerConfigPatch{Enabled: mcpTestBoolPtr(true)}, allPerms); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		status = srv.mcpServer.getStatus()
		tunnel = status["tunnel"].(map[string]any)
		if tunnel["state"] == "ready" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tunnel did not become ready: %+v", tunnel)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if tunnel["url"] != "https://saved.tunnel.example" || tunnel["stability"] != "ephemeral" {
		t.Fatalf("ready tunnel = %+v", tunnel)
	}
	if len(provider.opened) != 1 || provider.opened[0]["host"] != "127.0.0.1" {
		t.Fatalf("provider opened = %+v", provider.opened)
	}
	port := anyInt(provider.opened[0]["port"])
	if port == 0 {
		t.Fatalf("invalid tunnel port: %+v", provider.opened[0])
	}
	ephemeralBase := "http://127.0.0.1:" + intToString(port)
	// Tunnel listener serves MCP only and requires auth.
	resp, err := http.Post(ephemeralBase+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 401 {
		t.Fatalf("ephemeral /mcp without auth = %d", resp.StatusCode)
	}
	resp.Body.Close()
	healthResp, err := http.Get(ephemeralBase + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	if healthResp.StatusCode != 404 {
		t.Fatalf("ephemeral /api/health = %d", healthResp.StatusCode)
	}
	healthResp.Body.Close()
	_, token, err := srv.mcpServer.createToken("Tunnel client", []string{"daemon.read"}, nil, allPerms)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := listMCPToolsAt(t, ephemeralBase+"/mcp", token)
	if err != nil {
		t.Fatal(err)
	}
	foundHosts := false
	for _, name := range tools {
		if name == "list_hosts" {
			foundHosts = true
		}
	}
	if !foundHosts {
		t.Fatalf("tunnel tools = %v", tools)
	}
	if _, err := listMCPToolsAt(t, ephemeralBase+"/mcp/agents", token); err == nil {
		t.Fatal("/mcp/agents must not be served on the tunnel listener")
	}
	// Turning the server off closes the ephemeral listener and exposure.
	if _, err := srv.configureMCPServer(mcpServerConfigPatch{Enabled: mcpTestBoolPtr(false)}, allPerms); err != nil {
		t.Fatal(err)
	}
	if srv.tunnelManager.getExposure(mcpTunnelExposureID) != nil {
		t.Fatal("exposure should be closed when disabled")
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		_, err := http.Post(ephemeralBase+"/mcp", "application/json", strings.NewReader("{}"))
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("ephemeral listener stayed open")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// A tunnel attached before its provider exists reports an error and opens when it registers.
	if _, err := srv.configureMCPServer(mcpServerConfigPatch{
		Enabled: mcpTestBoolPtr(true), TunnelProviderID: mcpTestStringPtr("late"), TunnelProviderIDSet: true,
	}, allPerms); err != nil {
		t.Fatal(err)
	}
	status = srv.mcpServer.getStatus()
	if tunnel := status["tunnel"].(map[string]any); tunnel["state"] != "error" {
		t.Fatalf("missing provider tunnel = %+v", tunnel)
	}
	late := &mcpFakeTunnelProvider{id: "late", url: "https://late.tunnel.example", handle: &mcpFakeTunnelHandle{}}
	if err := srv.tunnelManager.registerProvider(late); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		status = srv.mcpServer.getStatus()
		tunnel = status["tunnel"].(map[string]any)
		if tunnel["state"] == "ready" && tunnel["url"] == "https://late.tunnel.example" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("late provider did not open: %+v", tunnel)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Stop the server runtime cleanly (Close runs in cleanup).
	_ = os.Getenv
}

func TestMCPOAuthSigningKeyPersistsAndRefusesDamage(t *testing.T) {
	home := t.TempDir()
	now := func() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }
	first, err := loadMCPOAuthSigningKey(home, now)
	if err != nil || len(first) != 32 {
		t.Fatalf("first key = %v err=%v", first, err)
	}
	second, err := loadMCPOAuthSigningKey(home, now)
	if err != nil || string(second) != string(first) {
		t.Fatalf("key did not persist: %v err=%v", second, err)
	}
	if err := os.WriteFile(mcpOAuthSigningKeyPath(home), []byte(`{"version":1,"signingKey":"bad"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadMCPOAuthSigningKey(home, now); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("damaged key err = %v", err)
	}
}

func TestMCPServerRPCsStatusAccessAndConfigure(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws := dialOpenSession(t, ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", "owner-app")

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.get_status.request", "requestId": "status_1", "observe": true,
	})
	statusPayload := readUntilSessionType(t, ctx, ws, "mcp_server.get_status.response", "")
	subscriptionID, _ := statusPayload["subscriptionId"].(string)
	if subscriptionID == "" || statusPayload["status"].(map[string]any)["enabled"] != false {
		t.Fatalf("initial status = %+v", statusPayload)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.configure.request", "requestId": "config_1", "enabled": true,
		"auth": map[string]any{"oauth": true, "defaultPermissions": []string{"daemon.read"}},
	})
	configured := readUntilSessionType(t, ctx, ws, "mcp_server.configure.response", "")
	status := configured["status"].(map[string]any)
	if status["enabled"] != true || status["auth"].(map[string]any)["oauth"] != true {
		t.Fatalf("configured status = %+v", status)
	}
	srv.mcpServer.emitStatus()
	changed := readUntilSessionType(t, ctx, ws, "mcp_server.status.changed", "")
	if changed["subscriptionId"] != subscriptionID {
		t.Fatalf("status changed = %+v", changed)
	}

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.tokens.create.request", "requestId": "token_1",
		"label": "Script", "permissions": []string{"daemon.read", "workspace.read"},
	})
	created := readUntilSessionType(t, ctx, ws, "mcp_server.tokens.create.response", "")
	token, _ := created["token"].(string)
	credential := created["credential"].(map[string]any)
	if !mcpTokenPattern.MatchString(token) || credential["authKind"] != "token" {
		t.Fatalf("created token = %+v", created)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.access.list.request", "requestId": "access_1", "observe": true,
	})
	access := readUntilSessionType(t, ctx, ws, "mcp_server.access.list.response", "")
	if access["subscriptionId"] == nil || len(access["credentials"].([]any)) != 1 {
		t.Fatalf("access list = %+v", access)
	}
	if _, ok := access["approvals"].([]any); !ok {
		t.Fatalf("access list missing approvals: %+v", access)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.approval_codes.create.request", "requestId": "code_1",
		"permissions": []string{"daemon.read"},
	})
	codePayload := readUntilSessionType(t, ctx, ws, "mcp_server.approval_codes.create.response", "")
	if code, _ := codePayload["code"].(string); len(code) != 11 {
		t.Fatalf("approval code = %+v", codePayload)
	}
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.credentials.revoke.request", "requestId": "revoke_1",
		"credentialId": credential["id"],
	})
	revoked := readUntilSessionType(t, ctx, ws, "mcp_server.credentials.revoke.response", "")
	if revoked["revoked"] != true {
		t.Fatalf("revoke = %+v", revoked)
	}
	srv.mcpServer.emitAccess()
	accessChanged := readUntilSessionType(t, ctx, ws, "mcp_server.access.changed", "")
	if accessChanged["subscriptionId"] == nil || len(accessChanged["credentials"].([]any)) != 0 {
		t.Fatalf("access changed = %+v", accessChanged)
	}
	// Approval decisions require permissions when approving.
	sendSessionFrame(t, ctx, ws, map[string]any{
		"type": "mcp_server.approvals.decide.request", "requestId": "decide_1",
		"approvalId": "missing", "decision": "approve",
	})
	decideErr := readUntilSessionType(t, ctx, ws, "rpc_error", "")
	if decideErr["requestId"] != "decide_1" || decideErr["code"] != "invalid_config" {
		t.Fatalf("approve without permissions = %+v", decideErr)
	}
}

func TestMCPServerPublicURLNormalization(t *testing.T) {
	valid := map[string]string{
		"HTTPS://MCP.Example.COM/":     "https://mcp.example.com",
		"https://MCP.Example.COM":      "https://mcp.example.com",
		"  https://mcp.example.com/  ": "https://mcp.example.com",
		"http://LOCALHOST:8080/":       "http://localhost:8080",
	}
	for input, want := range valid {
		got, err := normalizeMCPServerPublicURL(input)
		if err != nil || got != want {
			t.Fatalf("normalize(%q) = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{
		"", "not a url", "http://mcp.example.com", "ftp://mcp.example.com",
		"https://mcp.example.com/path", "https://mcp.example.com/?x=1",
		"https://user:secret@mcp.example.com", "https://mcp.example.com/#frag",
	} {
		if got, err := normalizeMCPServerPublicURL(input); err == nil {
			t.Fatalf("normalize(%q) = %q, want invalid_config", input, got)
		}
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	raw := "HTTPS://MCP.Example.COM/"
	status, err := srv.configureMCPServer(mcpServerConfigPatch{
		Enabled: mcpTestBoolPtr(true), PublicURLSet: true, PublicURL: &raw,
	}, authz.OwnerPermissions())
	if err != nil {
		t.Fatal(err)
	}
	if status["publicUrl"] != "https://mcp.example.com" {
		t.Fatalf("configured publicUrl = %v", status["publicUrl"])
	}
	bad := "http://mcp.example.com"
	if _, err := srv.configureMCPServer(mcpServerConfigPatch{PublicURLSet: true, PublicURL: &bad}, authz.OwnerPermissions()); err == nil {
		t.Fatal("insecure non-loopback public URL must be rejected")
	}
}

func TestMCPApprovalExpiryPushesAccessChange(t *testing.T) {
	approvals := newMCPApprovals(time.Now)
	approvals.approvalTTL = 20 * time.Millisecond
	notified := make(chan struct{}, 4)
	unsubscribe := approvals.subscribe(func() { notified <- struct{}{} })
	defer unsubscribe()
	request := mcpOAuthAuthorizationRequest{
		Client:      mcpOAuthClient{ClientID: "client", Name: "Expiring App", RedirectURIs: []string{"https://app.example/cb"}},
		RedirectURI: "https://app.example/cb", CodeChallenge: strings.Repeat("c", 43),
		State: "s", HasState: true, Resource: "http://127.0.0.1:6770/mcp", Issuer: "http://127.0.0.1:6770",
	}
	if _, _, err := approvals.open(request); err != nil {
		t.Fatal(err)
	}
	// Drain the open notification, then wait for the expiry timer's push.
	select {
	case <-notified:
	case <-time.After(time.Second):
		t.Fatal("open did not notify subscribers")
	}
	select {
	case <-notified:
	case <-time.After(2 * time.Second):
		t.Fatal("approval expiry did not notify subscribers")
	}
	if got := approvals.list(); len(got) != 0 {
		t.Fatalf("expired approval still listed: %+v", got)
	}
}
