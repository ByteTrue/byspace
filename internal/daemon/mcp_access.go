package daemon

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
)

const mcpSchema = `CREATE TABLE IF NOT EXISTS mcp_grants (
 id TEXT PRIMARY KEY, digest TEXT UNIQUE NOT NULL, grantor TEXT NOT NULL, metadata TEXT NOT NULL, checksum TEXT NOT NULL,last_used TEXT
);CREATE TABLE IF NOT EXISTS mcp_signing(id INTEGER PRIMARY KEY CHECK(id=1),secret BLOB NOT NULL,checksum TEXT NOT NULL);`

type mcpGrant struct {
	Workspaces  []string   `json:"workspaceIds,omitempty"`
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	Kind        string     `json:"authKind"`
	Redirect    *string    `json:"redirectHost"`
	Permissions []string   `json:"permissions"`
	Created     time.Time  `json:"createdAt"`
	Used        *time.Time `json:"lastUsedAt"`
	Expires     *time.Time `json:"expiresAt"`
}

func mcpRandom(n int) []byte { b := make([]byte, n); rand.Read(b); return b }
func mcpScope(perms []string) bool {
	if len(perms) == 0 || len(perms) > 32 {
		return false
	}
	for _, s := range perms {
		switch s {
		case "daemon.read", "workspace.read", "workspace.write", "workspace.manage", "automation.manage":
		default:
			return false
		}
	}
	return true
}
func (a *access) issueMCP(owner account, g mcpGrant) (result, error) {
	if !owner.can("access.manage") || !owner.permits(g.Permissions) || !mcpScope(g.Permissions) {
		return nil, denied
	}
	g.Created = time.Now().UTC()
	g.Label = strings.TrimSpace(g.Label)
	if g.Label == "" || strings.ContainsRune(g.Label, 0) || len([]rune(g.Label)) > 100 || g.Expires != nil && !g.Expires.After(g.Created) {
		return nil, badMCP
	}
	var count int
	if err := a.db.QueryRow("SELECT count(*) FROM mcp_grants").Scan(&count); err != nil {
		return nil, err
	}
	if count >= 200 {
		return nil, errors.New("limit_reached: Revoke a token or sign-in first")
	}
	g.ID = hex.EncodeToString(mcpRandom(8))
	token := "pmcp_" + g.ID + "_" + base64.RawURLEncoding.EncodeToString(mcpRandom(32))
	b, _ := json.Marshal(g)
	if _, err := a.db.Exec("INSERT INTO mcp_grants(id,digest,grantor,metadata,checksum) VALUES(?,?,?,?,?)", g.ID, digest(token), owner.ID, string(b), digest(owner.ID+"\x00"+string(b))); err != nil {
		return nil, err
	}
	a.mcpNotify("mcp_server.access")
	return result{"credential": g, "token": token}, nil
}

func readMCP(row interface{ Scan(...any) error }) (mcpGrant, string, error) {
	var id, owner, metadata, checksum string
	var used *string
	var g mcpGrant
	if err := row.Scan(&id, &owner, &metadata, &checksum, &used); err != nil {
		return g, "", err
	}
	if digest(owner+"\x00"+metadata) != checksum || json.Unmarshal([]byte(metadata), &g) != nil || g.ID != id || len(id) != 16 || g.Label == "" || g.Created.IsZero() || !mcpScope(g.Permissions) || g.Kind != "token" && g.Kind != "oauth" || (g.Kind == "oauth") != (g.Redirect != nil) {
		return g, "", badMCP
	}
	if used != nil {
		t, err := time.Parse(time.RFC3339Nano, *used)
		if err != nil {
			return g, "", badMCP
		}
		g.Used = &t
	}
	return g, owner, nil
}

const mcpSelect = "SELECT id,grantor,metadata,checksum,last_used FROM mcp_grants"

func (a *access) mcpAccess() (result, error) {
	rows, err := a.db.Query(mcpSelect + " ORDER BY rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []mcpGrant{}
	for rows.Next() {
		if g, _, err := readMCP(rows); err == nil {
			list = append(list, g)
		}
	}
	return result{"credentials": list, "approvals": a.mcp.oauth.pending()}, rows.Err()
}
func mcpDefaults(auth result) []string {
	var out []string
	for _, v := range array(auth["defaultPermissions"]) {
		out = append(out, str(v))
	}
	return out
}
func (m *mcpService) targets() []string {
	var ids []string
	for _, v := range array(m.settings["workspaceIds"]) {
		ids = append(ids, str(v))
	}
	return ids
}
func (a *access) mcpAuthorize(r *http.Request) (mcpGrant, bool) {
	auth := object(a.mcp.settings["auth"])
	if auth["bearerTokens"] == false && auth["oauth"] == false {
		return mcpGrant{Permissions: mcpDefaults(auth)}, true
	}
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(r.Header.Values("Authorization")) != 1 || !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, "pmcp_") {
		return mcpGrant{}, false
	}
	g, id, err := readMCP(a.db.QueryRow(mcpSelect+" WHERE digest=?", digest(token)))
	if err != nil || !strings.HasPrefix(token, "pmcp_"+g.ID+"_") || g.Expires != nil && !time.Now().Before(*g.Expires) || g.Kind == "token" && auth["bearerTokens"] != true || g.Kind == "oauth" && auth["oauth"] != true {
		return mcpGrant{}, false
	}
	owner := a.data.account(id)
	if owner == nil || !owner.can("access.manage") || !owner.permits(g.Permissions) {
		return mcpGrant{}, false
	}
	if g.Used == nil || time.Since(*g.Used) > time.Minute {
		if _, err := a.db.Exec("UPDATE mcp_grants SET last_used=? WHERE id=?", time.Now().UTC().Format(time.RFC3339Nano), g.ID); err != nil {
			return mcpGrant{}, false
		}
		a.mcpNotify("mcp_server.access")
	}
	current := a.mcp.targets()
	g.Workspaces = slices.DeleteFunc(g.Workspaces, func(id string) bool { return !slices.Contains(current, id) })
	return g, true
}
func (a *access) mcpManage(p *peer, caller account, raw json.RawMessage) (result, error) {
	if !caller.can("access.manage") {
		return nil, denied
	}
	var req struct {
		Type, CredentialID, Label, ApprovalID, Decision string
		Permissions                                     []string
		ExpiresAt                                       *time.Time
		Observe                                         bool
	}
	if json.Unmarshal(raw, &req) != nil {
		return nil, badMCP
	}
	switch req.Type {
	case "mcp_server.approvals.decide.request":
		if req.Decision != "approve" && req.Decision != "deny" {
			return nil, badMCP
		}
		return a.decideMCP(caller, req.ApprovalID, req.Decision, req.Permissions)
	case "mcp_server.approval_codes.create.request":
		return a.decideMCP(caller, "", "create", req.Permissions)
	case "mcp_server.tokens.create.request":
		return a.issueMCP(caller, mcpGrant{Kind: "token", Workspaces: a.mcp.targets(), Label: req.Label, Permissions: req.Permissions, Expires: req.ExpiresAt})
	case "mcp_server.credentials.revoke.request":
		if req.CredentialID == "" {
			return nil, badMCP
		}
		res, err := a.db.Exec("DELETE FROM mcp_grants WHERE id=?", req.CredentialID)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if n > 0 {
			a.mcpNotify("mcp_server.access")
		}
		return result{"credentialId": req.CredentialID, "revoked": n > 0}, err
	case "mcp_server.access.list.request":
		out, err := a.mcpAccess()
		if err == nil && req.Observe {
			p.subscribe(out, "mcp_server.access")
		}
		return out, err
	}
	return nil, invalid
}
