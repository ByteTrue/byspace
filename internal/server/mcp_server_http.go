package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const mcpOAuthBodyLimit = 16 * 1024
const mcpFormBodyLimit = 16 * 1024

var mcpBearerTokenPattern = regexp.MustCompile(`(?i)^Bearer\s+(\S+)\s*$`)

type mcpServerHTTPHandler struct {
	r          *mcpServerRuntime
	tunnelMode bool
}

func (h *mcpServerHTTPHandler) ServeHTTP(w http.ResponseWriter, rq *http.Request) {
	path := rq.URL.Path
	if isMCPPath(path, h.tunnelMode) {
		h.serveMCP(w, rq)
		return
	}
	if h.tunnelMode {
		if h.isOAuthPath(path) {
			h.serveOAuth(w, rq)
			return
		}
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	if h.isOAuthPath(path) {
		h.serveOAuth(w, rq)
	}
}

func (r *mcpServerRuntime) ServeHTTP(w http.ResponseWriter, rq *http.Request) bool {
	h := &mcpServerHTTPHandler{r: r, tunnelMode: false}
	path := rq.URL.Path
	if isMCPPath(path, false) || h.isOAuthPath(path) {
		h.ServeHTTP(w, rq)
		return true
	}
	return false
}

func isMCPPath(path string, tunnelOnly bool) bool {
	trimmed := strings.TrimSuffix(path, "/")
	if trimmed == "/mcp" {
		return true
	}
	return !tunnelOnly && trimmed == "/mcp/agents"
}

func (h *mcpServerHTTPHandler) isOAuthPath(path string) bool {
	switch path {
	case "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server", "/oauth/register", "/oauth/authorize",
		"/oauth/authorize/code", "/oauth/token":
		return true
	}
	if strings.HasPrefix(path, "/oauth/authorize/pending/") || strings.HasPrefix(path, "/oauth/") || strings.HasPrefix(path, "/.well-known/oauth-") {
		return true
	}
	return false
}

func writeMCPJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func redirectMCPPage(w http.ResponseWriter, location string) {
	setMCPPageSecurityHeaders(w)
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusSeeOther)
}

func mcpBearerToken(rq *http.Request) (string, bool) {
	match := mcpBearerTokenPattern.FindStringSubmatch(rq.Header.Get("Authorization"))
	if match == nil {
		return "", false
	}
	return match[1], true
}

func mcpAcceptedKinds(auth mcpServerAuth) map[string]struct{} {
	kinds := map[string]struct{}{}
	if auth.BearerTokens {
		kinds["token"] = struct{}{}
	}
	if auth.OAuth {
		kinds["oauth"] = struct{}{}
	}
	return kinds
}

func mcpDeniedDescription(auth mcpServerAuth) string {
	if !auth.OAuth {
		return "Provide a valid MCP Server token from BySpace Settings."
	}
	if !auth.BearerTokens {
		return "Sign in to BySpace first."
	}
	return "Sign in to BySpace, or provide a valid MCP Server token from BySpace Settings."
}

func mcpChallenge(token string, hasToken bool, auth mcpServerAuth, origin string) string {
	params := []string{}
	if hasToken {
		params = append(params, `error="invalid_token"`)
	}
	if auth.OAuth && origin != "" {
		params = append(params, `resource_metadata="`+origin+`/.well-known/oauth-protected-resource"`)
	}
	if len(params) == 0 {
		return "Bearer"
	}
	return "Bearer " + strings.Join(params, ", ")
}

func (h *mcpServerHTTPHandler) serveMCP(w http.ResponseWriter, rq *http.Request) {
	r := h.r
	r.mu.Lock()
	active := r.active
	auth := r.auth
	r.mu.Unlock()
	if !active {
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	if _, hasOrigin := rq.Header["Origin"]; hasOrigin {
		writeMCPJSON(w, http.StatusForbidden, map[string]any{
			"error": "forbidden", "error_description": "Browser requests are refused.",
		})
		return
	}
	kinds := mcpAcceptedKinds(auth)
	var permissions []string
	if len(kinds) == 0 {
		permissions = append([]string(nil), auth.DefaultPermissions...)
	} else {
		token, hasToken := mcpBearerToken(rq)
		var credential *mcpStoredCredential
		if hasToken {
			credential = r.credentials.authenticate(token, kinds)
		}
		if credential == nil {
			origin := r.resolveOrigin(rq, h.tunnelMode)
			w.Header().Set("WWW-Authenticate", mcpChallenge(token, hasToken, auth, origin))
			errCode := "unauthorized"
			if hasToken {
				errCode = "invalid_token"
			}
			writeMCPJSON(w, http.StatusUnauthorized, map[string]any{
				"error": errCode, "error_description": mcpDeniedDescription(auth),
			})
			return
		}
		permissions = append([]string(nil), credential.Permissions...)
	}
	if rq.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeMCPJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"jsonrpc": "2.0", "error": map[string]any{"code": -32000, "message": "Method not allowed"}, "id": nil,
		})
		return
	}
	ctx := withMCPPermissions(rq.Context(), permissions)
	r.serveStreamableMCP(w, rq.WithContext(ctx))
}

func (r *mcpServerRuntime) serveStreamableMCP(w http.ResponseWriter, rq *http.Request) {
	r.mu.Lock()
	handler := r.streamHandler
	r.mu.Unlock()
	if handler == nil {
		writeMCPJSON(w, http.StatusInternalServerError, map[string]any{
			"jsonrpc": "2.0", "error": map[string]any{"code": -32603, "message": "Internal MCP server error"}, "id": nil,
		})
		return
	}
	handler.ServeHTTP(w, rq)
}

func (h *mcpServerHTTPHandler) requireOAuth(w http.ResponseWriter, rq *http.Request) (*mcpOAuthServer, mcpOAuthURLs, bool) {
	r := h.r
	r.mu.Lock()
	active := r.active
	auth := r.auth
	r.mu.Unlock()
	if !active || !auth.OAuth {
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return nil, mcpOAuthURLs{}, false
	}
	origin := r.resolveOrigin(rq, h.tunnelMode)
	if origin == "" {
		writeMCPJSON(w, http.StatusMisdirectedRequest, map[string]any{
			"error":             "misdirected_request",
			"error_description": "This address is not one BySpace knows. Add it as a custom URL in BySpace's MCP Server settings.",
		})
		return nil, mcpOAuthURLs{}, false
	}
	oauth, unavailable := r.oauthAvailability()
	if unavailable != "" {
		writeMCPJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "temporarily_unavailable", "error_description": unavailable,
		})
		return nil, mcpOAuthURLs{}, false
	}
	return oauth, mcpOAuthURLsForBase(origin), true
}

func readMCPBody(rq *http.Request, limit int64) ([]byte, int) {
	body, err := io.ReadAll(io.LimitReader(rq.Body, limit+1))
	if err != nil {
		return nil, http.StatusBadRequest
	}
	if int64(len(body)) > limit {
		return nil, http.StatusRequestEntityTooLarge
	}
	return body, 0
}

func mcpIsFormContentType(rq *http.Request) bool {
	contentType := strings.ToLower(rq.Header.Get("Content-Type"))
	return strings.HasPrefix(contentType, "application/x-www-form-urlencoded")
}

func parseMCPForm(rq *http.Request) (url.Values, int) {
	body, status := readMCPBody(rq, mcpFormBodyLimit)
	if status != 0 {
		return nil, status
	}
	if !mcpIsFormContentType(rq) {
		return url.Values{}, 0
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		return url.Values{}, 0
	}
	return values, 0
}

func (h *mcpServerHTTPHandler) serveOAuth(w http.ResponseWriter, rq *http.Request) {
	path := rq.URL.Path
	switch {
	case (path == "/.well-known/oauth-protected-resource" || path == "/.well-known/oauth-protected-resource/mcp") && rq.Method == http.MethodGet:
		_, urls, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		writeMCPJSON(w, http.StatusOK, mcpProtectedResourceMetadata(urls))
	case path == "/.well-known/oauth-authorization-server" && rq.Method == http.MethodGet:
		_, urls, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		writeMCPJSON(w, http.StatusOK, mcpAuthorizationServerMetadata(urls))
	case path == "/oauth/register" && rq.Method == http.MethodPost:
		oauth, _, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		body, status := readMCPBody(rq, mcpOAuthBodyLimit)
		if status != 0 {
			writeMCPJSON(w, status, map[string]any{"error": "invalid_request"})
			return
		}
		var decoded any
		if err := json.Unmarshal(body, &decoded); err != nil {
			writeMCPJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
			return
		}
		metadata, ok := decoded.(map[string]any)
		if !ok {
			writeMCPJSON(w, http.StatusBadRequest, map[string]any{
				"error": "invalid_client_metadata", "error_description": "Client metadata must be a JSON object.",
			})
			return
		}
		result := oauth.register(metadata)
		if !result.OK {
			writeMCPJSON(w, http.StatusBadRequest, map[string]any{
				"error": result.Error, "error_description": result.Description,
			})
			return
		}
		writeMCPJSON(w, http.StatusCreated, map[string]any{
			"client_id": result.Client.ClientID, "client_name": result.Client.Name,
			"redirect_uris": result.Client.RedirectURIs, "token_endpoint_auth_method": "none",
			"grant_types": []string{"authorization_code"}, "response_types": []string{"code"},
		})
	case path == "/oauth/authorize" && rq.Method == http.MethodGet:
		oauth, urls, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		check := oauth.checkAuthorization(rq.URL.Query(), urls)
		h.handleAuthorizationCheck(w, oauth, rq, check, urls)
	case strings.HasPrefix(path, "/oauth/authorize/pending/") && rq.Method == http.MethodGet:
		oauth, _, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		browserKey := strings.TrimPrefix(path, "/oauth/authorize/pending/")
		if browserKey == "" || strings.Contains(browserKey, "/") {
			sendMCPPage(w, http.StatusNotFound, mcpErrorPage("Sign-in expired", "This sign-in is no longer waiting. Start again from the app."))
			return
		}
		request, approval, outcome, found := h.r.approvals.find(browserKey)
		if !found {
			sendMCPPage(w, http.StatusGone, mcpErrorPage("Sign-in expired", "This sign-in is no longer waiting. Start again from the app."))
			return
		}
		if outcome.State == "pending" {
			codePath := "/oauth/authorize/code?" + mcpAuthorizationQuery(request)
			waiting := mcpWaitingPageHTML(
				approval["clientName"].(string), approval["redirectHost"].(string),
				approval["verificationCode"].(string), codePath,
			)
			sendMCPPage(w, http.StatusOK, waiting)
			return
		}
		h.r.approvals.finish(browserKey)
		if outcome.State == "approved" {
			redirectMCPPage(w, oauth.approve(request, outcome.Permissions))
		} else {
			redirectMCPPage(w, oauth.deny(request, "The owner denied this sign-in."))
		}
	case path == "/oauth/authorize/code" && rq.Method == http.MethodGet:
		oauth, urls, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		check := oauth.checkAuthorization(rq.URL.Query(), urls)
		if !h.handleAuthorizationCheck(w, oauth, rq, check, urls) {
			return
		}
		h.renderCodePage(w, check.Request, http.StatusOK, "", "")
	case path == "/oauth/authorize/code" && rq.Method == http.MethodPost:
		oauth, urls, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		check := oauth.checkAuthorization(rq.URL.Query(), urls)
		if !h.handleAuthorizationCheck(w, oauth, rq, check, urls) {
			return
		}
		form, status := parseMCPForm(rq)
		if status != 0 {
			writeMCPJSON(w, status, map[string]any{"error": "invalid_request"})
			return
		}
		permissions := h.r.approvals.redeemCode(check.Request, form.Get("code"))
		if permissions == nil {
			h.renderCodePage(w, check.Request, http.StatusBadRequest, "", "That code is wrong or expired.")
			return
		}
		redirectMCPPage(w, oauth.approve(check.Request, permissions))
	case path == "/oauth/token" && rq.Method == http.MethodPost:
		oauth, urls, ok := h.requireOAuth(w, rq)
		if !ok {
			return
		}
		form, status := parseMCPForm(rq)
		if status != 0 {
			writeMCPJSON(w, status, map[string]any{"error": "invalid_request"})
			return
		}
		w.Header().Set("Pragma", "no-cache")
		result := oauth.exchange(form, urls)
		if !result.OK {
			status := http.StatusBadRequest
			if result.Error == "invalid_client" {
				status = http.StatusUnauthorized
			}
			body := map[string]any{"error": result.Error}
			if result.Description != "" {
				body["error_description"] = result.Description
			}
			writeMCPJSON(w, status, body)
			return
		}
		redirectHost := ""
		if parsed, err := url.Parse(result.Grant.RedirectURI); err == nil {
			redirectHost = parsed.Host
		}
		_, token, issueErr := h.r.credentials.issue(result.Grant.ClientName, "oauth", result.Grant.Permissions, nil, &redirectHost)
		if issueErr != nil {
			if _, ok := issueErr.(*mcpCredentialLimitError); ok {
				writeMCPJSON(w, http.StatusBadRequest, map[string]any{
					"error": "invalid_grant", "error_description": issueErr.Error(),
				})
				return
			}
			writeMCPJSON(w, http.StatusInternalServerError, map[string]any{"error": "server_error"})
			return
		}
		writeMCPJSON(w, http.StatusOK, map[string]any{"access_token": token, "token_type": "Bearer"})
	default:
		writeMCPJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
	}
}

func (h *mcpServerHTTPHandler) handleAuthorizationCheck(w http.ResponseWriter, oauth *mcpOAuthServer, rq *http.Request, check mcpOAuthAuthorizationCheck, urls mcpOAuthURLs) bool {
	switch check.Kind {
	case "page_error":
		sendMCPPage(w, http.StatusBadRequest, mcpErrorPage("Sign-in failed", check.Description))
		return false
	case "redirect_error":
		redirectMCPPage(w, check.RedirectTo)
		return false
	}
	if rq.URL.Path == "/oauth/authorize" {
		browserKey, _, err := h.r.approvals.open(check.Request)
		if err != nil {
			if _, ok := err.(*mcpApprovalLimitError); ok {
				h.renderCodePageWithNotice(w, check.Request, http.StatusOK, "Too many sign-ins are waiting in BySpace. Use an approval code instead.", "")
				return false
			}
			writeMCPJSON(w, http.StatusInternalServerError, map[string]any{"error": "server_error"})
			return false
		}
		redirectMCPPage(w, "/oauth/authorize/pending/"+browserKey)
		return false
	}
	return true
}

func (h *mcpServerHTTPHandler) renderCodePage(w http.ResponseWriter, request mcpOAuthAuthorizationRequest, status int, notice, errorText string) {
	h.renderCodePageWithNotice(w, request, status, notice, errorText)
}

func (h *mcpServerHTTPHandler) renderCodePageWithNotice(w http.ResponseWriter, request mcpOAuthAuthorizationRequest, status int, notice, errorText string) {
	query := mcpAuthorizationQuery(request)
	redirectHost := ""
	if parsed, err := url.Parse(request.RedirectURI); err == nil {
		redirectHost = parsed.Host
	}
	html := mcpCodePageHTML(mcpCodePageInput{
		ClientName: request.Client.Name, RedirectHost: redirectHost,
		FormPath: "/oauth/authorize/code?" + query, WaitingPath: "/oauth/authorize?" + query,
		Notice: notice, Error: errorText,
	})
	sendMCPPage(w, status, html)
}

func mcpTunnelHTTPHandler(r *mcpServerRuntime) http.Handler {
	return &mcpServerHTTPHandler{r: r, tunnelMode: true}
}

func isMCPServerError(err error) (*mcpServerError, bool) {
	var target *mcpServerError
	if errors.As(err, &target) {
		return target, true
	}
	return nil, false
}
