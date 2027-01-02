package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// Permissions are copied into an account at creation. Changes to presets never
// grant additional authority to existing accounts. COMPAT(accessPresets): the
// app sends the legacy hub.execute bit in both presets. It authorizes nothing.
var supported = []string{"daemon.read", "daemon.manage", "tunnel.manage", "access.manage", "workspace.read", "workspace.write", "workspace.manage", "automation.manage", "hub.execute"}

func Preset(role string) []string {
	switch role {
	case "owner":
		return slices.Clone(supported)
	case "collaborator":
		return []string{"daemon.read", "workspace.read", "workspace.write", "workspace.manage", "automation.manage", "hub.execute"}
	}
	return nil
}

type AccessRequest struct {
	ListRows                                          bool   `json:",omitempty"`
	IncludeBackground                                 bool   `json:",omitempty"`
	WorkspaceListCursor                               string `json:",omitempty"`
	Reason                                            string
	KillTerminals                                     bool
	HostArgs                                          []string
	Token                                             string
	Preferences                                       *pushPreferences
	Notifications, AppVisible                         bool
	FocusedAgentID, FocusedTerminalID, LastActivityAt string
	ScriptName, ScriptAction, WorkspaceID, Cwd        string
	ForceRefresh                                      bool
	ReportIDs                                         []string
	AgentID                                           string
	relayChange
	SessionID                                string
	ClientSentAt                             *int64
	Source                                   avatarSource
	Password                                 json.RawMessage
	CurrentPassword                          string
	IncludeInternal                          bool
	LocalHash                                string
	Type                                     string
	TargetKind, TargetAccountID, TargetLabel string
	TargetPermissions                        []string
	ExpiresInMs                              *int64
	RequestID, SubscriptionID, AccountID     string
	Events, Permissions                      []string
	Observe                                  bool
	Label                                    *string
	Mode                                     string
	RelayRequiresAuth                        *bool
	InvitationID, CredentialID               string
}

type account struct {
	Avatar         *avatar   `json:"avatar,omitempty"`
	AvatarRevision *string   `json:"avatarRevision,omitempty"`
	ID             string    `json:"id"`
	Label          string    `json:"label"`
	Permissions    []string  `json:"permissions"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (a account) summary() result {
	return result{"id": a.ID, "service": false, "label": a.Label, "avatarRevision": a.AvatarRevision}
}

type invitation struct {
	ID          string    `json:"id"`
	Kind        string    `json:"targetKind"`
	AccountID   string    `json:"targetAccountId"`
	Label       string    `json:"targetLabel"`
	Permissions []string  `json:"targetPermissions"`
	By          string    `json:"createdByAccountId"`
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
	Digest      string    `json:"digest"`
	Spent       bool      `json:"spent"`
}

func (i invitation) summary() result {
	v := result{"id": i.ID, "targetKind": i.Kind, "targetAccountId": nil, "targetLabel": nil, "targetPermissions": i.Permissions, "createdByAccountId": i.By, "createdAt": i.CreatedAt, "expiresAt": i.ExpiresAt}
	if i.Kind == "new_account" {
		v["targetLabel"] = i.Label
	} else {
		v["targetAccountId"] = i.AccountID
	}
	return v
}

// accessData v1 is the migration boundary for #651. Import the complete
// snapshot in a single transaction under daemon.lock. Preserve explicit
// permission lists (never re-expand presets), avatar revisions, credential
// bindings and the digests, deadlines and spent flags of every invitation.
// A missing or damaged import must never resurrect a consumed invitation.
// server-id, daemon-key and the config password hash live outside this store.
type accessData struct {
	Version     int
	Accounts    []account
	Invitations []invitation
	Credentials []credential
}

// The supervisor holds the home lock through worker replacement. Within a
// worker, access changes and observations are serialized; never publish a
// change, including consuming an invite, before its durable replacement.
type access struct {
	reloadConfig               func() (result, error)
	workerInstance             string
	terminalCleanupUnconfirmed []result
	restartPending             bool
	pushes                     chan pushBatch
	speechConfig               []any
	speechDownloads            map[string]*modelDownload
	mcp                        mcpService
	heartbeatSeq               int
	heartbeatEpoch             string
	scheduleDue                map[string]time.Time
	serviceHealth              map[string]string
	serviceProvider            serviceProvider
	exposures                  map[string]serviceGrant
	scriptRevision             map[string]string
	setupCancel                map[string]context.CancelFunc
	cleaningTree               map[string]bool
	terminals                  map[string]*terminal.Handle
	usage                      map[string]*usageSource
	sessions                   agentSessions
	db                         *sql.DB
	relay                      relayControl
	clientSettings             result
	password                   string
	envPassword                bool
	limiter                    limiter
	mu                         sync.Mutex
	revision                   int
	home                       string
	data                       accessData
	serverID, publicKey        string
	peers                      map[*peer]bool
}

func (d accessData) account(id string) *account {
	for i := range d.Accounts {
		if d.Accounts[i].ID == id {
			return &d.Accounts[i]
		}
	}
	return nil
}

func (d accessData) pending() []result {
	list := []result{}
	now := time.Now()
	for _, i := range d.Invitations {
		if !i.Spent && now.Before(i.ExpiresAt) {
			list = append(list, i.summary())
		}
	}
	return list
}

func (d accessData) policy() result {
	return result{"mode": "protected", "relayRequiresAuth": true, "updatedAt": d.Accounts[0].CreatedAt}
}

func digest(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token))) }

func (a account) can(permission string) bool {
	return permission != "hub.execute" && slices.Contains(a.Permissions, permission)
}

func (a account) permits(grants []string) bool {
	if len(grants) == 0 || len(grants) > 32 {
		return false
	}
	for _, perm := range grants {
		if !slices.Contains(supported, perm) || !slices.Contains(a.Permissions, perm) {
			return false
		}
	}
	return true
}

func (d accessData) entry(acct, caller account) result {
	entry := acct.summary()
	if caller.can("access.manage") {
		entry["permissions"] = acct.Permissions
		entry["createdAt"] = acct.CreatedAt
	}
	if caller.can("access.manage") || caller.ID == acct.ID {
		entry["credentials"] = d.devices(acct.ID)
	}
	return entry
}

func (d accessData) list(caller account) result {
	entries := []result{}
	for _, acct := range d.Accounts {
		entries = append(entries, d.entry(acct, caller))
	}
	out := result{"accounts": entries}
	if caller.can("access.manage") {
		out["invitations"] = d.pending()
	}
	return out
}

func (a *access) owner(r AccessRequest) result {
	a.mu.Lock()
	defer a.mu.Unlock()
	before := a.revision
	var data result
	var err error
	if r.Type == "local.script" {
		data, err = a.localScript(r)
	} else if r.Type == "local.password" {
		data, err = a.persistPassword(r.LocalHash, nil)
	} else if r.Type == "fetch_agents_request" {
		data, err = a.agentList(agentRead{})
	} else if r.Type == "fetch_agent_request" {
		var s result
		s, err = a.loadAgent(r.AgentID)
		data = result{"agent": s}
	} else if r.Type == "fetch_agent_timeline_request" {
		data, err = a.timeline(agentRead{AgentID: r.AgentID})
	} else if r.Type == "project.list.request" || r.Type == "fetch_workspaces_request" {
		q := directoryRequest{Type: r.Type, listRows: r.ListRows}
		if r.ListRows && r.Type == "fetch_workspaces_request" {
			q.Filter.IncludeBackground = r.IncludeBackground
			q.Page.Limit = 200
			q.Page.Cursor = r.WorkspaceListCursor
		}
		data, err = a.directory(nil, q)
	} else {
		data, err = a.command(a.data.Accounts[0], r)
	}
	if err == nil && r.Type == "access.invitation.create.request" && a.relay.live != nil {
		if offer, e := a.pairingOffer(data["token"].(string)); e == nil && offer["relayEnabled"] == true {
			data["links"] = result{"app": offer["url"], "relay": offer["relay"]}
		}
	}
	if a.revision != before {
		a.changed()
	}
	if err != nil {
		return result{"error": err.Error()}
	}
	return data
}

var invalid = errors.New("INVALID_INPUT: invalid access request")
var denied = errors.New("PERMISSION_DENIED: insufficient permissions")

func (a *access) command(caller account, r AccessRequest) (result, error) {
	next := a.data
	if !caller.active() {
		return nil, denied
	}
	manage := caller.can("access.manage")
	switch r.Type {
	case "access.policy.set.request":
		if !manage {
			return nil, denied
		}
		if r.Mode != "" && r.Mode != "protected" || r.RelayRequiresAuth != nil && !*r.RelayRequiresAuth {
			return nil, invalid
		}
		return result{"policy": next.policy(), "disconnectedSessionCount": 0}, nil
	case "access.invitation.list.request":
		if !manage {
			return nil, denied
		}
		return result{"invitations": next.pending()}, nil
	case "access.account.avatar.set.request", "access.account.avatar.get.request":
		next.Accounts = slices.Clone(next.Accounts)
		data, err := next.avatar(caller, r)
		if err == nil && r.Type == "access.account.avatar.set.request" {
			err = a.save(next)
		}
		return data, err
	case "access.account.update.request":
		id := r.AccountID
		if id == "" {
			id = caller.ID
		}
		if id != caller.ID && (!manage || id == "owner") {
			return nil, denied
		}
		next.Accounts = slices.Clone(next.Accounts)
		target := next.account(id)
		if target == nil {
			return nil, errors.New("ACCOUNT_NOT_FOUND: no such account")
		}
		if r.Permissions != nil {
			if !manage || id == "owner" || !caller.permits(r.Permissions) {
				return nil, denied
			}
			target.Permissions = r.Permissions
		}
		if r.Label != nil {
			label := strings.TrimSpace(*r.Label)
			if label == "" || utf8.RuneCountInString(label) > 128 {
				return nil, invalid
			}
			target.Label = label
		}
		if r.Permissions == nil && r.Label == nil {
			return nil, invalid
		}
		return result{"account": next.entry(*target, caller)}, a.save(next)
	case "access.account.revoke.request":
		if !manage || r.AccountID == "owner" {
			return nil, denied
		}
		out := result{"accountId": r.AccountID, "revoked": false}
		if next.account(r.AccountID) == nil {
			return out, nil
		}
		next.Accounts = slices.DeleteFunc(slices.Clone(next.Accounts), func(ac account) bool { return ac.ID == r.AccountID })
		next.Credentials = slices.DeleteFunc(slices.Clone(next.Credentials), func(c credential) bool { return c.AccountID == r.AccountID })
		next.Invitations = slices.Clone(next.Invitations)
		for k, i := range next.Invitations {
			if i.AccountID == r.AccountID {
				next.Invitations[k].Spent = true
			}
		}
		out["revoked"] = true
		return out, a.save(next)
	case "access.status.get.request":
		cur := caller.summary()
		cur["permissions"] = caller.Permissions
		return result{"policy": next.policy(), "currentAccount": cur}, nil
	case "access.accounts.list.request":
		return next.list(caller), nil
	case "access.invitation.create.request":
		if !manage {
			return nil, denied
		}
		ttl := int64((24 * time.Hour).Milliseconds())
		if r.ExpiresInMs != nil {
			ttl = *r.ExpiresInMs
		}
		if ttl <= 0 || ttl > (30*24*time.Hour).Milliseconds() {
			return nil, invalid
		}
		now := time.Now().UTC()
		i := invitation{ID: "inv_" + rand.Text(), By: caller.ID, Kind: r.TargetKind, CreatedAt: now, ExpiresAt: now.Add(time.Duration(ttl) * time.Millisecond)}
		switch r.TargetKind {
		case "existing_account":
			target := next.account(r.TargetAccountID)
			if target == nil {
				return nil, errors.New("ACCOUNT_NOT_FOUND: no such account")
			}
			if target.ID == "owner" && caller.ID != "owner" || !caller.permits(target.Permissions) {
				return nil, denied
			}
			i.AccountID = target.ID
			i.Label = target.Label
		case "new_account":
			i.Label = strings.TrimSpace(r.TargetLabel)
			i.Permissions = r.TargetPermissions
			if !caller.permits(i.Permissions) {
				return nil, denied
			}
			if i.Label == "" || utf8.RuneCountInString(i.Label) > 128 || len(i.Permissions) == 0 {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
		var random [24]byte
		rand.Read(random[:])
		token := "byspace_inv_" + base64.RawURLEncoding.EncodeToString(random[:])
		i.Digest = digest(token)
		next.Invitations = append(next.Invitations, i)
		return result{"token": token, "invitation": i.summary()}, a.save(next)
	case "access.credential.revoke.request":
		out := result{"credentialId": r.CredentialID, "revoked": false}
		for k, c := range next.Credentials {
			if c.ID == r.CredentialID {
				if c.AccountID != caller.ID && (!manage || c.AccountID == "owner") {
					return nil, denied
				}
				next.Credentials = slices.Delete(slices.Clone(next.Credentials), k, k+1)
				if err := a.save(next); err != nil {
					return nil, err
				}
				out["revoked"] = true
				break
			}
		}
		if !manage && out["revoked"] != true {
			return nil, denied
		}
		return out, nil
	case "access.invitation.revoke.request":
		if !manage {
			return nil, denied
		}
		found := false
		next.Invitations = slices.Clone(next.Invitations)
		for k, i := range next.Invitations {
			if i.ID == r.InvitationID && !i.Spent && time.Now().Before(i.ExpiresAt) {
				next.Invitations[k].Spent = true
				found = true
			}
		}
		out := result{"invitationId": r.InvitationID, "revoked": found}
		if !found {
			return out, nil
		}
		return out, a.save(next)
	}
	return nil, invalid
}

func (a account) active() bool {
	for _, p := range supported {
		if a.can(p) {
			return true
		}
	}
	return false
}
