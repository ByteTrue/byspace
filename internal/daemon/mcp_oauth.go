package daemon

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"math/big"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type oauthState struct {
	key     []byte
	waiting map[string]*oauthRequest
	codes   map[string]*oauthRequest
	tickets map[string]oauthDecision
}
type oauthDecision struct {
	grantor              string
	permissions, targets []string
	expiry               time.Time
}
type oauthRequest struct {
	id, client, name, redirect, host, challenge, state, verification string
	created, expires                                                 time.Time
	decision                                                         *oauthDecision
}
type oauthClient struct {
	Name      string   `json:"client_name"`
	Redirects []string `json:"redirect_uris"`
	Method    string   `json:"token_endpoint_auth_method"`
}

var oauthBase = base64.RawURLEncoding
var verifierPattern = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)

func (a *access) oauthKey() ([]byte, error) {
	var key []byte
	var check string
	err := a.db.QueryRow("SELECT secret,checksum FROM mcp_signing WHERE id=1").Scan(&key, &check)
	if errors.Is(err, sql.ErrNoRows) {
		key = mcpRandom(32)
		check = digest(string(key))
		_, err = a.db.Exec("INSERT INTO mcp_signing VALUES(1,?,?)", key, check)
	}
	if err != nil || len(key) != 32 || digest(string(key)) != check {
		return nil, damagedSigningKey
	}
	return key, nil
}

func (o *oauthState) sign(payload string) []byte {
	mac := hmac.New(sha256.New, o.key)
	io.WriteString(mac, payload)
	return mac.Sum(nil)
}
func validCallback(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil || strings.Contains(s, "#") || len(s) > 512 {
		return false
	}
	switch u.Hostname() {
	case "127.0.0.1", "[::1]", "::1", "localhost":
		return u.Port() != ""
	}
	return false
}
func (o *oauthState) register(w http.ResponseWriter, raw []byte) {
	var c oauthClient
	if json.Unmarshal(raw, &c) != nil || len(c.Redirects) == 0 || len(c.Redirects) > 10 || strings.ContainsRune(c.Name, 0) || len([]rune(c.Name)) > 100 || c.Method != "" && c.Method != "none" {
		mcpJSON(w, 400, result{"error": "invalid_client_metadata"})
		return
	}
	for _, s := range c.Redirects {
		if !validCallback(s) {
			mcpJSON(w, 400, result{"error": "invalid_redirect_uri"})
			return
		}
	}
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = "MCP client"
	}
	c.Method = "none"
	b, _ := json.Marshal(c)
	payload := oauthBase.EncodeToString(b)
	id := payload + "." + oauthBase.EncodeToString(o.sign(payload))
	if len(id) > 8192 {
		mcpJSON(w, 400, result{"error": "invalid_client_metadata"})
		return
	}
	mcpJSON(w, 201, result{"client_id": id, "client_name": c.Name, "redirect_uris": c.Redirects, "token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code"}, "response_types": []string{"code"}})
}

func (o *oauthState) registered(id, redirect string) (string, bool) {
	payload, sig, _ := strings.Cut(id, ".")
	mac, err := oauthBase.DecodeString(sig)
	if len(id) > 8192 || err != nil || !hmac.Equal(o.sign(payload), mac) || !validCallback(redirect) {
		return "", false
	}
	b, err := oauthBase.DecodeString(payload)
	var c oauthClient
	if err != nil || json.Unmarshal(b, &c) != nil {
		return "", false
	}
	target, _ := url.Parse(redirect)
	for _, s := range c.Redirects {
		u, e := url.Parse(s)
		if e == nil && u.Hostname() == target.Hostname() && u.EscapedPath() == target.EscapedPath() && u.RawQuery == target.RawQuery {
			return c.Name, true
		}
	}
	return "", false
}

func (o *oauthState) pending() []result {
	list := []result{}
	for _, p := range o.waiting {
		if p.decision == nil && time.Now().Before(p.expires) {
			list = append(list, result{"id": p.id, "clientName": p.name, "redirectHost": p.host, "verificationCode": p.verification, "createdAt": p.created, "expiresAt": p.expires})
		}
	}
	return list
}

func (a *access) decideMCP(caller account, id, decision string, perms []string) (result, error) {
	o := &a.mcp.oauth
	if o.key == nil {
		if decision == "create" {
			return nil, errors.New("unavailable: Turn on OAuth before creating an approval code.")
		}
		return nil, errors.New("approval_not_found: Sign-in is no longer waiting")
	}
	if decision != "deny" && (!caller.permits(perms) || !mcpScope(perms)) {
		return nil, denied
	}
	if decision == "create" {
		for k, t := range o.tickets {
			if !time.Now().Before(t.expiry) {
				delete(o.tickets, k)
			}
		}
		if len(o.tickets) >= 10 {
			return nil, errors.New("limit_reached: Too many active codes")
		}
		b := mcpRandom(10)
		for i, x := range b {
			b[i] = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"[x%32]
		}
		exp := time.Now().UTC().Add(10 * time.Minute)
		o.tickets[digest(string(b))] = oauthDecision{caller.ID, perms, a.mcp.targets(), exp}
		return result{"code": string(b[:5]) + "-" + string(b[5:]), "expiresAt": exp}, nil
	}
	if decision != "deny" && decision != "approve" {
		return nil, badMCP
	}
	for _, p := range o.waiting {
		if p.id != id || p.decision != nil || !time.Now().Before(p.expires) {
			continue
		}
		if decision == "deny" {
			perms = nil
		}
		p.decision = &oauthDecision{caller.ID, perms, a.mcp.targets(), p.expires}
		a.mcpNotify("mcp_server.access")
		return result{"approvalId": id}, nil
	}
	return nil, errors.New("approval_not_found: Sign-in is no longer waiting")
}

func (a *access) beginOAuth(w http.ResponseWriter, q url.Values) {
	o := &a.mcp.oauth
	redirect := q.Get("redirect_uri")
	id := q.Get("client_id")
	name, ok := o.registered(id, redirect)
	challenge := q.Get("code_challenge")
	b, err := oauthBase.DecodeString(challenge)
	if !ok || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || err != nil || len(b) != 32 || len(challenge) != 43 || len(q.Get("state")) > 2048 {
		mcpJSON(w, 400, result{"error": "invalid_request"})
		return
	}
	if len(o.waiting) >= 20 {
		w.WriteHeader(429)
		return
	}
	u, _ := url.Parse(redirect)
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	digits := fmt.Sprintf("%06d", n)
	now := time.Now().UTC()
	key := oauthBase.EncodeToString(mcpRandom(32))
	p := &oauthRequest{id: rand.Text(), client: id, name: name, redirect: redirect, host: u.Host, challenge: challenge, state: q.Get("state"), created: now, expires: now.Add(3 * time.Minute), verification: digits[:3] + "-" + digits[3:]}
	o.waiting[key] = p
	time.AfterFunc(3*time.Minute, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if o.waiting[key] == p {
			delete(o.waiting, key)
			a.mcpNotify("mcp_server.access")
		}
	})
	a.mcpNotify("mcp_server.access")
	w.Header().Set("Location", "/oauth/authorize/pending/"+key)
	w.WriteHeader(302)
}

var approvalPage = template.Must(template.New("approval").Parse(`<!doctype html><html lang="en"><meta charset="utf-8"><meta http-equiv="refresh" content="5"><title>BySpace sign-in</title>
<h1>Approve in BySpace</h1><p>{{.Name}} · {{.Host}}</p><p>Match this code before approving: <strong>{{.Code}}</strong></p>
<form method="post"><label>One-time approval code <input name="code" autocomplete="off"></label><button>Continue</button><button name="cancel" value="1">Cancel</button></form></html>`))

func (a *access) pollOAuth(w http.ResponseWriter, key string, post bool, q url.Values) {
	o := &a.mcp.oauth
	p := o.waiting[key]
	if p == nil || !time.Now().Before(p.expires) {
		w.WriteHeader(410)
		return
	}
	if post {
		if q.Get("cancel") == "1" {
			p.decision = &oauthDecision{}
		} else {
			k := digest(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(q.Get("code")), "-", "")))
			t, ok := o.tickets[k]
			if !ok || !time.Now().Before(t.expiry) || p.decision != nil {
				http.Error(w, "Code invalid or expired", 400)
				return
			}
			delete(o.tickets, k)
			p.decision = &t
		}
	}
	if p.decision == nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		approvalPage.Execute(w, result{"Name": p.name, "Host": p.host, "Code": p.verification})
		return
	}
	delete(o.waiting, key)
	a.mcpNotify("mcp_server.access")
	u, _ := url.Parse(p.redirect)
	params := u.Query()
	params.Set("iss", a.mcp.origin)
	params.Set("state", p.state)
	if len(p.decision.permissions) == 0 {
		params.Set("error", "access_denied")
	} else {
		now := time.Now()
		for k, v := range o.codes {
			if !now.Before(v.expires) {
				delete(o.codes, k)
			}
		}
		if len(o.codes) >= 100 {
			w.WriteHeader(429)
			return
		}
		code := oauthBase.EncodeToString(mcpRandom(32))
		p.expires = now.Add(time.Minute)
		o.codes[digest(code)] = p
		params.Set("code", code)
	}
	u.RawQuery = params.Encode()
	w.Header().Set("Location", u.String())
	w.WriteHeader(302)
}

func (a *access) exchangeOAuth(w http.ResponseWriter, q url.Values) {
	o := &a.mcp.oauth
	k := digest(q.Get("code"))
	p := o.codes[k]
	delete(o.codes, k)
	verifier := q.Get("code_verifier")
	hash := sha256.Sum256([]byte(verifier))
	if p == nil || q.Get("grant_type") != "authorization_code" || !time.Now().Before(p.expires) || q.Get("client_id") != p.client || q.Get("redirect_uri") != p.redirect || !verifierPattern.MatchString(verifier) || !hmac.Equal([]byte(p.challenge), []byte(oauthBase.EncodeToString(hash[:]))) {
		mcpJSON(w, 400, result{"error": "invalid_grant"})
		return
	}
	owner := a.data.account(p.decision.grantor)
	if owner == nil {
		mcpJSON(w, 400, result{"error": "invalid_grant"})
		return
	}
	issued, err := a.issueMCP(*owner, mcpGrant{Label: p.name, Kind: "oauth", Redirect: &p.host, Permissions: p.decision.permissions, Workspaces: p.decision.targets})
	if err != nil {
		mcpJSON(w, 400, result{"error": "access_denied"})
		return
	}
	mcpJSON(w, 200, result{"token_type": "Bearer", "access_token": issued["token"]})
}

func (a *access) serveOAuth(w http.ResponseWriter, r *http.Request, raw []byte) {
	o := &a.mcp.oauth
	origin := a.mcp.origin
	if o.key == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'")
	post := r.Method == "POST"
	path := r.URL.Path
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if post && path == "/oauth/register" && typ == "application/json" {
		o.register(w, raw)
		return
	}
	rawQuery := r.URL.RawQuery
	if post {
		if typ != "application/x-www-form-urlencoded" {
			w.WriteHeader(415)
			return
		}
		rawQuery = string(raw)
	} else if r.Method != "GET" {
		w.WriteHeader(405)
		return
	}
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		w.WriteHeader(400)
		return
	}
	for _, v := range q {
		if len(v) != 1 {
			w.WriteHeader(400)
			return
		}
	}
	if q.Has("resource") && q.Get("resource") != origin+"/mcp" {
		mcpJSON(w, 400, result{"error": "invalid_target"})
		return
	}
	const pending = "/oauth/authorize/pending/"
	switch {
	case !post && (path == "/.well-known/oauth-protected-resource" || path == "/.well-known/oauth-protected-resource/mcp"):
		mcpJSON(w, 200, result{"resource": origin + "/mcp", "authorization_servers": []string{origin}, "bearer_methods_supported": []string{"header"}, "resource_name": "BySpace"})
	case !post && path == "/.well-known/oauth-authorization-server":
		mcpJSON(w, 200, result{"issuer": origin, "authorization_endpoint": origin + "/oauth/authorize", "registration_endpoint": origin + "/oauth/register", "token_endpoint": origin + "/oauth/token", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none"}, "authorization_response_iss_parameter_supported": true})
	case !post && path == "/oauth/authorize":
		a.beginOAuth(w, q)
	case strings.HasPrefix(path, pending):
		a.pollOAuth(w, strings.TrimPrefix(path, pending), post, q)
	case post && path == "/oauth/token":
		a.exchangeOAuth(w, q)
	default:
		http.NotFound(w, r)
	}
}
