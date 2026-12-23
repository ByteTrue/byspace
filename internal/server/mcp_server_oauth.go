package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	mcpOAuthAuthorizationCodeTTL = 60 * time.Second
	mcpOAuthMaxOutstandingCodes  = 100
	mcpOAuthMaxClientNameLength  = 100
	mcpOAuthMaxRedirectURIs      = 10
	mcpOAuthMaxRedirectURILength = 512
	mcpOAuthMaxClientIDLength    = 8192
	mcpOAuthDefaultClientName    = "MCP client"
	mcpOAuthResourceName         = "BySpace"
)

var (
	mcpCodeChallengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	mcpCodeVerifierPattern  = regexp.MustCompile(`^[A-Za-z0-9\-._~]{43,128}$`)
)

type mcpOAuthURLs struct {
	Issuer   string
	Resource string
}

func mcpOAuthURLsForBase(baseURL string) mcpOAuthURLs {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return mcpOAuthURLs{Issuer: baseURL, Resource: strings.TrimRight(baseURL, "/") + "/mcp"}
	}
	path := strings.TrimRight(parsed.Path, "/")
	issuer := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host) + path
	return mcpOAuthURLs{Issuer: issuer, Resource: issuer + "/mcp"}
}

func mcpAuthorizationQuery(request mcpOAuthAuthorizationRequest) string {
	values := url.Values{}
	values.Set("response_type", "code")
	values.Set("client_id", request.Client.ClientID)
	values.Set("redirect_uri", request.RedirectURI)
	values.Set("code_challenge", request.CodeChallenge)
	values.Set("code_challenge_method", "S256")
	values.Set("resource", request.Resource)
	if request.HasState {
		values.Set("state", request.State)
	}
	return values.Encode()
}

func mcpProtectedResourceMetadata(urls mcpOAuthURLs) map[string]any {
	return map[string]any{
		"resource":                 urls.Resource,
		"authorization_servers":    []string{urls.Issuer},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            mcpOAuthResourceName,
	}
}

func mcpAuthorizationServerMetadata(urls mcpOAuthURLs) map[string]any {
	return map[string]any{
		"issuer":                                         urls.Issuer,
		"authorization_endpoint":                         urls.Issuer + "/oauth/authorize",
		"token_endpoint":                                 urls.Issuer + "/oauth/token",
		"registration_endpoint":                          urls.Issuer + "/oauth/register",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"authorization_response_iss_parameter_supported": true,
	}
}

type mcpOAuthAuthorizationCheck struct {
	Kind        string // page_error | redirect_error | valid
	Description string
	RedirectTo  string
	Request     mcpOAuthAuthorizationRequest
}

type mcpOAuthRegistrationResult struct {
	OK          bool
	Client      mcpOAuthClient
	Error       string
	Description string
}

type mcpOAuthGrantedCode struct {
	ClientName  string
	RedirectURI string
	Permissions []string
}

type mcpTokenExchangeResult struct {
	OK          bool
	Grant       mcpOAuthGrantedCode
	Error       string
	Description string
}

type mcpPendingOAuthCode struct {
	ClientID      string
	ClientName    string
	RedirectURI   string
	CodeChallenge string
	Resource      string
	Permissions   []string
	ExpiresAt     time.Time
}

type mcpOAuthServer struct {
	mu         sync.Mutex
	signingKey []byte
	now        func() time.Time
	codes      map[string]mcpPendingOAuthCode
	order      []string
}

func newMCPOAuthServer(signingKey []byte, now func() time.Time) *mcpOAuthServer {
	if now == nil {
		now = time.Now
	}
	return &mcpOAuthServer{signingKey: signingKey, now: now, codes: map[string]mcpPendingOAuthCode{}}
}

func mcpParseRedirect(value string) *url.URL {
	if len(value) > mcpOAuthMaxRedirectURILength || strings.Contains(value, "#") {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil
	}
	if parsed.User != nil {
		return nil
	}
	if !isHTTPSOrLoopbackURL(parsed) {
		return nil
	}
	return parsed
}

func mcpRedirectHref(parsed *url.URL) string {
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	href := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host) + path
	if parsed.RawQuery != "" {
		href += "?" + parsed.RawQuery
	}
	return href
}

func mcpRedirectsMatch(registered, presented string) bool {
	left := mcpParseRedirect(registered)
	right := mcpParseRedirect(presented)
	if left == nil || right == nil {
		return false
	}
	if strings.ToLower(left.Scheme) == "https" || strings.ToLower(right.Scheme) == "https" {
		return mcpRedirectHref(left) == mcpRedirectHref(right)
	}
	return strings.ToLower(mcpURLHostname(left)) == strings.ToLower(mcpURLHostname(right)) &&
		mcpDefaultPath(left.EscapedPath()) == mcpDefaultPath(right.EscapedPath()) &&
		left.RawQuery == right.RawQuery
}

func mcpDefaultPath(path string) string {
	if path == "" {
		return "/"
	}
	return path
}

func mcpSameResource(urls mcpOAuthURLs, presented string, present bool) bool {
	if !present {
		return true
	}
	if strings.Contains(presented, "#") {
		return false
	}
	parsed, err := url.Parse(presented)
	if err != nil {
		return false
	}
	origin := mcpURLOrigin(parsed)
	if origin == "" {
		return false
	}
	return origin+strings.TrimRight(parsed.Path, "/") == urls.Resource
}

func mcpEqualStrings(left, right string) bool {
	if len(left) != len(right) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(left), []byte(right)) == 1
}

func mcpWithQuery(redirectURI string, params map[string]string) string {
	parsed, err := url.Parse(redirectURI)
	if err != nil {
		return redirectURI
	}
	query := parsed.Query()
	for name, value := range params {
		query.Set(name, value)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func mcpSingleValue(params url.Values, name string) (string, bool) {
	values := params[name]
	if len(values) != 1 {
		return "", false
	}
	return values[0], true
}

func (s *mcpOAuthServer) sign(domain, payload string) string {
	mac := hmac.New(sha256.New, s.signingKey)
	mac.Write([]byte(domain + "." + payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *mcpOAuthServer) parseClientID(clientID string) *mcpOAuthClient {
	if len(clientID) > mcpOAuthMaxClientIDLength {
		return nil
	}
	parts := strings.Split(clientID, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil
	}
	if !mcpEqualStrings(parts[1], s.sign("client-id", parts[0])) {
		return nil
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil
	}
	var payload struct {
		V         int      `json:"v"`
		Name      string   `json:"n"`
		Redirects []string `json:"r"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.V != 1 || payload.Name == "" || payload.Redirects == nil {
		return nil
	}
	return &mcpOAuthClient{ClientID: clientID, Name: payload.Name, RedirectURIs: payload.Redirects}
}

func (s *mcpOAuthServer) register(body map[string]any) mcpOAuthRegistrationResult {
	rawName, hasName := body["client_name"]
	name := mcpOAuthDefaultClientName
	if hasName && rawName != nil {
		text, ok := rawName.(string)
		if !ok {
			return mcpOAuthRegistrationResult{Error: "invalid_client_metadata", Description: "Client metadata must be a JSON object."}
		}
		trimmed := strings.TrimSpace(text)
		if trimmed != "" {
			name = trimmed
		}
	}
	if len(name) > mcpOAuthMaxClientNameLength {
		name = name[:mcpOAuthMaxClientNameLength]
	}
	var redirectURIs []string
	if raw, ok := body["redirect_uris"]; ok && raw != nil {
		values, ok := raw.([]any)
		if !ok {
			return mcpOAuthRegistrationResult{Error: "invalid_client_metadata", Description: "Client metadata must be a JSON object."}
		}
		for _, value := range values {
			text, ok := value.(string)
			if !ok {
				return mcpOAuthRegistrationResult{Error: "invalid_client_metadata", Description: "Client metadata must be a JSON object."}
			}
			redirectURIs = append(redirectURIs, text)
		}
	} else if !hasName {
		// A valid JSON object without client_name or redirect_uris still fails the redirect check below.
	}
	if len(redirectURIs) == 0 || len(redirectURIs) > mcpOAuthMaxRedirectURIs {
		return mcpOAuthRegistrationResult{Error: "invalid_redirect_uri", Description: "Register between 1 and 10 redirect URIs."}
	}
	for _, uri := range redirectURIs {
		if mcpParseRedirect(uri) == nil {
			return mcpOAuthRegistrationResult{Error: "invalid_redirect_uri", Description: "Redirect URIs must be https, or http on localhost, 127.0.0.1 or [::1]."}
		}
	}
	payload := struct {
		V int      `json:"v"`
		N string   `json:"n"`
		R []string `json:"r"`
	}{V: 1, N: name, R: redirectURIs}
	encodedJSON, _ := json.Marshal(payload)
	body64 := base64.RawURLEncoding.EncodeToString(encodedJSON)
	clientID := body64 + "." + s.sign("client-id", body64)
	if len(clientID) > mcpOAuthMaxClientIDLength {
		return mcpOAuthRegistrationResult{Error: "invalid_redirect_uri", Description: "Redirect URIs are too long to fit in an authorization request."}
	}
	return mcpOAuthRegistrationResult{OK: true, Client: mcpOAuthClient{ClientID: clientID, Name: name, RedirectURIs: redirectURIs}}
}

func (s *mcpOAuthServer) checkAuthorization(params url.Values, urls mcpOAuthURLs) mcpOAuthAuthorizationCheck {
	clientID, _ := mcpSingleValue(params, "client_id")
	client := s.parseClientID(clientID)
	if client == nil {
		return mcpOAuthAuthorizationCheck{Kind: "page_error", Description: "This sign-in link names an unknown app. Start the sign-in again from it."}
	}
	redirectURI, hasRedirect := mcpSingleValue(params, "redirect_uri")
	matched := false
	if hasRedirect {
		for _, registered := range client.RedirectURIs {
			if mcpRedirectsMatch(registered, redirectURI) {
				matched = true
				break
			}
		}
	}
	if !hasRedirect || !matched {
		return mcpOAuthAuthorizationCheck{Kind: "page_error", Description: "This sign-in link sends you to an address the app did not register."}
	}
	state, hasState := mcpSingleValue(params, "state")
	fail := func(code, description string) mcpOAuthAuthorizationCheck {
		query := map[string]string{"error": code, "error_description": description, "iss": urls.Issuer}
		if hasState {
			query["state"] = state
		}
		return mcpOAuthAuthorizationCheck{Kind: "redirect_error", RedirectTo: mcpWithQuery(redirectURI, query)}
	}
	if responseType, _ := mcpSingleValue(params, "response_type"); responseType != "code" {
		return fail("unsupported_response_type", "Only response_type=code is supported.")
	}
	challenge, hasChallenge := mcpSingleValue(params, "code_challenge")
	method, _ := mcpSingleValue(params, "code_challenge_method")
	if method != "S256" || !hasChallenge || !mcpCodeChallengePattern.MatchString(challenge) {
		return fail("invalid_request", "PKCE with code_challenge_method=S256 is required.")
	}
	if len(params["resource"]) > 1 {
		return fail("invalid_target", "Send one resource parameter.")
	}
	resource, hasResource := mcpSingleValue(params, "resource")
	if !mcpSameResource(urls, resource, hasResource) {
		return fail("invalid_target", "This server only issues tokens for "+urls.Resource+".")
	}
	return mcpOAuthAuthorizationCheck{
		Kind: "valid",
		Request: mcpOAuthAuthorizationRequest{
			Client: *client, RedirectURI: redirectURI, CodeChallenge: challenge,
			State: state, HasState: hasState, Resource: urls.Resource, Issuer: urls.Issuer,
		},
	}
}

func (s *mcpOAuthServer) approve(request mcpOAuthAuthorizationRequest, permissions []string) string {
	s.mu.Lock()
	now := s.now()
	for code, pending := range s.codes {
		if !pending.ExpiresAt.After(now) {
			delete(s.codes, code)
		}
	}
	if len(s.codes) >= mcpOAuthMaxOutstandingCodes && len(s.order) > 0 {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.codes, oldest)
	}
	code := randomBase64URL(32)
	s.codes[code] = mcpPendingOAuthCode{
		ClientID: request.Client.ClientID, ClientName: request.Client.Name,
		RedirectURI: request.RedirectURI, CodeChallenge: request.CodeChallenge,
		Resource: request.Resource, Permissions: append([]string(nil), permissions...),
		ExpiresAt: now.Add(mcpOAuthAuthorizationCodeTTL),
	}
	s.order = append(s.order, code)
	s.mu.Unlock()
	params := map[string]string{"code": code, "iss": request.Issuer}
	if request.HasState {
		params["state"] = request.State
	}
	return mcpWithQuery(request.RedirectURI, params)
}

func (s *mcpOAuthServer) deny(request mcpOAuthAuthorizationRequest, description string) string {
	params := map[string]string{"error": "access_denied", "iss": request.Issuer}
	if description != "" {
		params["error_description"] = description
	}
	if request.HasState {
		params["state"] = request.State
	}
	return mcpWithQuery(request.RedirectURI, params)
}

func (s *mcpOAuthServer) pkceVerifies(verifier, challenge string) bool {
	if !mcpCodeVerifierPattern.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	digest := base64.RawURLEncoding.EncodeToString(sum[:])
	return mcpEqualStrings(digest, challenge)
}

func (s *mcpOAuthServer) exchange(form url.Values, urls mcpOAuthURLs) mcpTokenExchangeResult {
	if grantType, _ := mcpSingleValue(form, "grant_type"); grantType != "authorization_code" {
		return mcpTokenExchangeResult{Error: "unsupported_grant_type", Description: "Only authorization_code is supported."}
	}
	code, hasCode := mcpSingleValue(form, "code")
	redirectURI, hasRedirect := mcpSingleValue(form, "redirect_uri")
	clientID, hasClient := mcpSingleValue(form, "client_id")
	verifier, hasVerifier := mcpSingleValue(form, "code_verifier")
	if !hasCode || !hasRedirect || !hasClient || !hasVerifier || code == "" || redirectURI == "" || clientID == "" || verifier == "" {
		return mcpTokenExchangeResult{Error: "invalid_request", Description: "code, redirect_uri, client_id and code_verifier are required."}
	}
	if s.parseClientID(clientID) == nil {
		return mcpTokenExchangeResult{Error: "invalid_client", Description: "The client is unknown."}
	}
	s.mu.Lock()
	pending, ok := s.codes[code]
	if ok {
		delete(s.codes, code)
		for i, existing := range s.order {
			if existing == code {
				s.order = append(s.order[:i], s.order[i+1:]...)
				break
			}
		}
	}
	s.mu.Unlock()
	now := s.now()
	resource, hasResource := mcpSingleValue(form, "resource")
	if !ok || !pending.ExpiresAt.After(now) ||
		!mcpEqualStrings(pending.ClientID, clientID) ||
		pending.RedirectURI != redirectURI ||
		pending.Resource != urls.Resource ||
		!mcpSameResource(urls, resource, hasResource) ||
		!s.pkceVerifies(verifier, pending.CodeChallenge) {
		return mcpTokenExchangeResult{Error: "invalid_grant", Description: "The authorization code is invalid or expired."}
	}
	return mcpTokenExchangeResult{
		OK: true,
		Grant: mcpOAuthGrantedCode{
			ClientName: pending.ClientName, RedirectURI: pending.RedirectURI,
			Permissions: append([]string(nil), pending.Permissions...),
		},
	}
}

// --- Signing key ---

type mcpSigningKeyError struct{ Message string }

func (e *mcpSigningKeyError) Error() string { return e.Message }

func loadMCPOAuthSigningKey(homeDir string, now func() time.Time) ([]byte, error) {
	path := mcpOAuthSigningKeyPath(homeDir)
	data, err := osReadFile(path)
	if err == nil {
		var stored struct {
			SigningKey string `json:"signingKey"`
		}
		if jsonErr := json.Unmarshal(data, &stored); jsonErr != nil || stored.SigningKey == "" {
			return nil, &mcpSigningKeyError{Message: "The stored OAuth signing key is damaged. Delete mcp-server-oauth-key.json in your BySpace home to create a new one; apps then sign in again."}
		}
		decoded, decodeErr := base64.RawURLEncoding.DecodeString(stored.SigningKey)
		if decodeErr != nil || len(decoded) != 32 || base64.RawURLEncoding.EncodeToString(decoded) != stored.SigningKey {
			return nil, &mcpSigningKeyError{Message: "The stored OAuth signing key is damaged. Delete mcp-server-oauth-key.json in your BySpace home to create a new one; apps then sign in again."}
		}
		return decoded, nil
	}
	if !osIsNotExist(err) {
		return nil, err
	}
	key := make([]byte, 32)
	if _, randErr := rand.Read(key); randErr != nil {
		return nil, randErr
	}
	if now == nil {
		now = time.Now
	}
	encoded, _ := json.Marshal(map[string]any{
		"version": 1, "signingKey": base64.RawURLEncoding.EncodeToString(key),
		"createdAt": now().UTC().Format(time.RFC3339Nano),
	})
	if writeErr := writeMCPFile(path, append(encoded, '\n')); writeErr != nil {
		return nil, writeErr
	}
	return key, nil
}
