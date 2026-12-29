package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ByteTrue/byspace/internal/authz"
	"github.com/ByteTrue/byspace/internal/home"
	"github.com/ByteTrue/byspace/internal/workspace/projecticon"
)

// Access control foundation, ported from the upstream access service/store. Accounts and policy
// persist in $BYSPACE_HOME/access.json; avatars live beside it under accounts/avatars/.

type accessError struct {
	code    string
	message string
}

func (e *accessError) Error() string { return e.message }
func (e *accessError) Code() string  { return e.code }

func newAccessError(code, message string) *accessError {
	return &accessError{code: code, message: message}
}

type accessPolicy struct {
	Mode              string `json:"mode"`
	RelayRequiresAuth bool   `json:"relayRequiresAuth"`
	UpdatedAt         string `json:"updatedAt"`
}

type accessAccount struct {
	ID               string         `json:"id"`
	Service          bool           `json:"service"`
	Label            string         `json:"label"`
	AvatarRevision   *string        `json:"avatarRevision"`
	Permissions      []string       `json:"permissions"`
	Metadata         map[string]any `json:"metadata"`
	CreatedAt        string         `json:"createdAt"`
	RevokedAt        *string        `json:"revokedAt,omitempty"`
	ExternalProvider string         `json:"externalProvider,omitempty"`
	ExternalSubject  string         `json:"externalSubject,omitempty"`
}

type accessCredential struct {
	ID           string  `json:"id"`
	AccountID    string  `json:"accountId"`
	Alg          string  `json:"alg"`
	PublicKeyB64 string  `json:"publicKeyB64"`
	Label        string  `json:"label"`
	ClientType   string  `json:"clientType"`
	CreatedAt    string  `json:"createdAt"`
	LastUsedAt   string  `json:"lastUsedAt"`
	RevokedAt    *string `json:"revokedAt,omitempty"`
}

type accessInvitation struct {
	ID                 string   `json:"id"`
	TokenHash          string   `json:"tokenHash"`
	TargetKind         string   `json:"targetKind"`
	TargetAccountID    *string  `json:"targetAccountId"`
	TargetLabel        *string  `json:"targetLabel"`
	TargetPermissions  []string `json:"targetPermissions"`
	ExpiresAt          string   `json:"expiresAt"`
	CreatedByAccountID string   `json:"createdByAccountId"`
	CreatedAt          string   `json:"createdAt"`
	ConsumedAt         *string  `json:"consumedAt"`
}

type accessState struct {
	Version     int                `json:"version"`
	Policy      accessPolicy       `json:"policy"`
	Accounts    []accessAccount    `json:"accounts"`
	Credentials []accessCredential `json:"credentials"`
	Invitations []accessInvitation `json:"invitations"`
}

type sessionAccessScope struct {
	ProjectIDs   []string `json:"projectIds,omitzero"`
	WorkspaceIDs []string `json:"workspaceIds,omitzero"`
	PathPrefixes []string `json:"pathPrefixes,omitzero"`
}

type accessService struct {
	mu             sync.Mutex
	homeDir        string
	path           string
	state          accessState
	now            func() time.Time
	passwordStatus func() daemonPasswordStatus
	revision       uint64
	commits        []*accessChange
	unapplied      atomic.Pointer[[]accessEffect]
}

func newAccessService(homeDir string, passwordStatus func() daemonPasswordStatus) (*accessService, error) {
	service := &accessService{
		homeDir:        homeDir,
		path:           filepath.Join(homeDir, "access.json"),
		now:            func() time.Time { return time.Now().UTC() },
		passwordStatus: passwordStatus,
	}
	if err := service.load(); err != nil {
		return nil, err
	}
	return service, nil
}

func (a *accessService) load() error {
	raw, err := os.ReadFile(a.path)
	if errors.Is(err, os.ErrNotExist) {
		now := a.now().Format(time.RFC3339Nano)
		a.state = accessState{
			Version: 1,
			Policy:  accessPolicy{Mode: "open", RelayRequiresAuth: false, UpdatedAt: now},
			Accounts: []accessAccount{{
				ID: "owner", Label: "Owner", Permissions: authz.OwnerPermissions(),
				Metadata: map[string]any{}, CreatedAt: now,
			}},
		}
		return a.persistLocked()
	}
	if err != nil {
		return fmt.Errorf("read access state: %w", err)
	}
	var state accessState
	if err := json.Unmarshal(raw, &state); err != nil {
		return fmt.Errorf("parse access state: %w", err)
	}
	if state.Version != 1 {
		return fmt.Errorf("unsupported access state version %d", state.Version)
	}
	if state.Policy.Mode != "open" && state.Policy.Mode != "protected" {
		return fmt.Errorf("invalid access policy mode %q", state.Policy.Mode)
	}
	if state.Policy.Mode == "protected" {
		state.Policy.RelayRequiresAuth = true
	}
	ownerFound := false
	for i := range state.Accounts {
		account := &state.Accounts[i]
		if account.Metadata == nil {
			account.Metadata = map[string]any{}
		}
		account.Permissions = normalizeAccessPermissions(account.Permissions)
		if account.ID == "owner" {
			ownerFound = true
			account.Service = false
			account.Permissions = authz.OwnerPermissions()
			account.RevokedAt = nil
		}
	}
	if !ownerFound {
		now := state.Policy.UpdatedAt
		if now == "" {
			now = a.now().Format(time.RFC3339Nano)
		}
		state.Accounts = append([]accessAccount{{
			ID: "owner", Label: "Owner", Permissions: authz.OwnerPermissions(),
			Metadata: map[string]any{}, CreatedAt: now,
		}}, state.Accounts...)
	}
	if state.Invitations == nil {
		state.Invitations = []accessInvitation{}
	}
	a.state = state
	return nil
}

func (a *accessService) persistLocked() error {
	raw, err := json.MarshalIndent(a.state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(a.homeDir, 0o700); err != nil {
		return err
	}
	return home.WriteAtomic(a.path, append(raw, '\n'), 0o600)
}

func (a *accessService) recordChangeLocked(effect accessEffect) *accessChange {
	a.revision++
	change := newAccessChange(a.revision, effect)
	a.commits = append(a.commits, change)
	a.publishPendingLocked()
	return change
}

// Permission decisions inside a store transaction cannot take another service's
// lock. Publish just the immutable effects between commit and application.
func (a *accessService) publishPendingLocked() {
	if len(a.commits) == 0 {
		a.unapplied.Store(nil)
		return
	}
	effects := make([]accessEffect, len(a.commits))
	for i, change := range a.commits {
		effects[i] = change.effect
	}
	a.unapplied.Store(&effects)
}

func (a *accessService) changingAccess(p Principal) bool {
	if a == nil {
		return false
	}
	effects := a.unapplied.Load()
	if effects == nil {
		return false
	}
	for _, e := range *effects {
		switch change := e.(type) {
		case accountUpdateEffect:
			if change.permissionsChanged && change.accountID == p.AccountID() {
				return true
			}
		case accountRevokeEffect:
			if change.accountID == p.AccountID() {
				return true
			}
		case credentialRevokeEffect:
			if change.credentialID == p.CredentialID() {
				return true
			}
		case policySetEffect:
			if p.AuthMethod() == "unprotected" {
				return true
			}
		}
	}
	return false
}

func (a *accessService) currentRevision() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revision
}

func (a *accessService) nextChangeAfter(version uint64) *accessChange {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, change := range a.commits {
		if change.version > version {
			return change
		}
	}
	return nil
}

func (a *accessService) pruneChangesThrough(version uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := 0
	for index < len(a.commits) && a.commits[index].version <= version {
		index++
	}
	if index == 0 {
		return
	}
	remaining := append([]*accessChange(nil), a.commits[index:]...)
	for i := range a.commits {
		a.commits[i] = nil
	}
	a.commits = remaining
	a.publishPendingLocked()
}

func cloneAccessAccountForRollback(account accessAccount) accessAccount {
	account.Permissions = append([]string(nil), account.Permissions...)
	if account.Metadata != nil {
		metadata := make(map[string]any, len(account.Metadata))
		for key, value := range account.Metadata {
			metadata[key] = value
		}
		account.Metadata = metadata
	}
	if account.AvatarRevision != nil {
		revision := *account.AvatarRevision
		account.AvatarRevision = &revision
	}
	if account.RevokedAt != nil {
		revokedAt := *account.RevokedAt
		account.RevokedAt = &revokedAt
	}
	return account
}

func cloneAccessCredentialsForRollback(credentials []accessCredential) []accessCredential {
	out := make([]accessCredential, len(credentials))
	for i, credential := range credentials {
		if credential.RevokedAt != nil {
			revokedAt := *credential.RevokedAt
			credential.RevokedAt = &revokedAt
		}
		out[i] = credential
	}
	return out
}

func normalizeAccessPermissions(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !authz.IsDaemonPermission(value) || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	// Preserve protocol order for stable responses.
	ordered := make([]string, 0, len(out))
	for _, permission := range authz.DaemonPermissions {
		if seen[permission] {
			ordered = append(ordered, permission)
		}
	}
	return ordered
}

func validateAccessPermissions(values []string) ([]string, *accessError) {
	if len(values) == 0 {
		return nil, newAccessError("invalid_input", "At least one permission is required")
	}
	if len(values) > 32 {
		return nil, newAccessError("invalid_input", "Too many permissions")
	}
	seen := map[string]bool{}
	for _, value := range values {
		if !authz.IsDaemonPermission(value) {
			return nil, newAccessError("invalid_input", fmt.Sprintf("Unknown permission %q", value))
		}
		seen[value] = true
	}
	ordered := make([]string, 0, len(seen))
	for _, permission := range authz.DaemonPermissions {
		if seen[permission] {
			ordered = append(ordered, permission)
		}
	}
	return ordered, nil
}

func (a *accessService) passwordConfiguredLocked() bool {
	if a.passwordStatus == nil {
		return false
	}
	return a.passwordStatus().Configured
}

func (a *accessService) passwordManagedByEnvLocked() bool {
	if a.passwordStatus == nil {
		return false
	}
	return a.passwordStatus().ManagedByEnv
}

func (a *accessService) effectivePolicyLocked() accessPolicy {
	policy := a.state.Policy
	if a.passwordConfiguredLocked() {
		policy.Mode = "protected"
		policy.RelayRequiresAuth = true
	}
	return policy
}

func (a *accessService) effectivePolicy() accessPolicy {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.effectivePolicyLocked()
}

func (a *accessService) isProtected() bool {
	return a.effectivePolicy().Mode == "protected"
}

func (a *accessService) recordPasswordLogin() bool {
	changed, _ := a.recordPasswordLoginChange()
	return changed
}

func (a *accessService) recordPasswordLoginChange() (bool, *accessChange) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.passwordConfiguredLocked() || a.passwordManagedByEnvLocked() {
		return false, nil
	}
	if a.state.Policy.Mode == "protected" && a.state.Policy.RelayRequiresAuth {
		return false, nil
	}
	previousPolicy := a.state.Policy
	a.state.Policy.Mode = "protected"
	a.state.Policy.RelayRequiresAuth = true
	a.state.Policy.UpdatedAt = a.now().Format(time.RFC3339Nano)
	if err := a.persistLocked(); err != nil {
		a.state.Policy = previousPolicy
		return false, nil
	}
	return true, a.recordChangeLocked(noopAccessEffect{})
}

func (a *accessService) accountLocked(accountID string) *accessAccount {
	for i := range a.state.Accounts {
		if a.state.Accounts[i].ID == accountID {
			return &a.state.Accounts[i]
		}
	}
	return nil
}

func accessNullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func accessAccountSummary(account *accessAccount) map[string]any {
	return map[string]any{
		"id":             account.ID,
		"service":        account.Service,
		"label":          account.Label,
		"avatarRevision": accessNullableString(account.AvatarRevision),
	}
}

func (a *accessService) activeCredentialsLocked(accountID string) []accessCredential {
	out := make([]accessCredential, 0)
	for _, credential := range a.state.Credentials {
		if credential.AccountID == accountID && credential.RevokedAt == nil {
			out = append(out, credential)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

func accessCredentialSummary(credential accessCredential) map[string]any {
	return map[string]any{
		"id": credential.ID, "accountId": credential.AccountID, "alg": credential.Alg,
		"publicKeyB64": credential.PublicKeyB64, "label": credential.Label,
		"clientType": credential.ClientType, "createdAt": credential.CreatedAt,
		"lastUsedAt": credential.LastUsedAt, "revokedAt": accessNullableString(credential.RevokedAt),
	}
}

func (a *accessService) accountEntryLocked(account *accessAccount, includeSensitive bool, selfAccountID string) map[string]any {
	entry := accessAccountSummary(account)
	credentials := make([]map[string]any, 0)
	for _, credential := range a.activeCredentialsLocked(account.ID) {
		credentials = append(credentials, accessCredentialSummary(credential))
	}
	if includeSensitive {
		permissions := append([]string(nil), account.Permissions...)
		if account.ID == "owner" {
			permissions = authz.OwnerPermissions()
		}
		entry["permissions"] = permissions
		entry["metadata"] = account.Metadata
		entry["createdAt"] = account.CreatedAt
		entry["credentials"] = credentials
	} else if account.ID == selfAccountID {
		entry["credentials"] = credentials
	}
	return entry
}

func (a *accessService) getStatus(accountID string) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accountLocked(accountID)
	if account == nil || account.RevokedAt != nil {
		return nil, newAccessError("account_revoked", "Account is revoked or unavailable")
	}
	permissions := append([]string(nil), account.Permissions...)
	if account.ID == "owner" {
		permissions = authz.OwnerPermissions()
	}
	return map[string]any{
		"policy": a.effectivePolicyLocked(),
		"currentAccount": map[string]any{
			"id": account.ID, "service": account.Service, "label": account.Label,
			"avatarRevision": accessNullableString(account.AvatarRevision), "permissions": permissions,
		},
	}, nil
}

type provenDeviceIdentity struct {
	PublicKeyB64 string
	Label        string
	ClientType   string
}

type accessCaller struct {
	AccountID    string
	Permissions  []string
	LocalIPC     bool
	Transport    string
	SessionID    string
	ProvenDevice *provenDeviceIdentity
}

func (c accessCaller) managesAccess() bool {
	for _, permission := range c.Permissions {
		if permission == "access.manage" {
			return true
		}
	}
	return false
}

func (c accessCaller) hasAll(required []string) bool {
	held := map[string]bool{}
	for _, permission := range c.Permissions {
		held[permission] = true
	}
	for _, permission := range required {
		if !held[permission] {
			return false
		}
	}
	return true
}

func (a *accessService) requireManage(caller accessCaller) *accessError {
	if !caller.managesAccess() {
		return newAccessError("permission_denied", "Operation requires access.manage permission")
	}
	return nil
}

func (a *accessService) requireOwnerToTouchOwner(caller accessCaller, targetAccountID string) *accessError {
	if targetAccountID == "owner" && caller.AccountID != "owner" {
		return newAccessError("permission_denied", "Only the owner can modify the owner account")
	}
	return nil
}

func (a *accessService) listAccounts(caller accessCaller) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accountLocked(caller.AccountID)
	if account == nil || account.RevokedAt != nil {
		return nil, newAccessError("account_revoked", "Account is revoked or unavailable")
	}
	includeSensitive := caller.managesAccess()
	accounts := make([]accessAccount, 0)
	for _, candidate := range a.state.Accounts {
		if candidate.RevokedAt == nil {
			accounts = append(accounts, candidate)
		}
	}
	sort.SliceStable(accounts, func(i, j int) bool {
		if accounts[i].ID == "owner" {
			return accounts[j].ID != "owner"
		}
		if accounts[j].ID == "owner" {
			return false
		}
		return accounts[i].CreatedAt < accounts[j].CreatedAt
	})
	entries := make([]map[string]any, 0, len(accounts))
	for _, candidate := range accounts {
		entry := a.accountEntryLocked(&candidate, includeSensitive, caller.AccountID)
		entries = append(entries, entry)
	}
	result := map[string]any{"accounts": entries}
	if includeSensitive {
		result["invitations"] = a.listPendingInvitationsLocked()
	}
	return result, nil
}

func accessInvitationSummary(invitation accessInvitation) map[string]any {
	var targetPermissions any
	if invitation.TargetKind == "new_account" {
		targetPermissions = append([]string(nil), invitation.TargetPermissions...)
	}
	return map[string]any{
		"id":                 invitation.ID,
		"targetKind":         invitation.TargetKind,
		"targetAccountId":    accessNullableString(invitation.TargetAccountID),
		"targetLabel":        accessNullableString(invitation.TargetLabel),
		"targetPermissions":  targetPermissions,
		"expiresAt":          invitation.ExpiresAt,
		"createdByAccountId": invitation.CreatedByAccountID,
		"createdAt":          invitation.CreatedAt,
	}
}

func (a *accessService) listPendingInvitationsLocked() []map[string]any {
	now := a.now()
	out := []map[string]any{}
	for _, invitation := range a.state.Invitations {
		if invitation.ConsumedAt != nil {
			continue
		}
		expiresAt, err := time.Parse(time.RFC3339Nano, invitation.ExpiresAt)
		if err != nil || !expiresAt.After(now) {
			continue
		}
		out = append(out, accessInvitationSummary(invitation))
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i]["createdAt"].(string) < out[j]["createdAt"].(string)
	})
	return out
}

type invitationCreateInput struct {
	TargetKind        string
	TargetAccountID   string
	TargetLabel       string
	TargetPermissions []string
	ExpiresInMs       *int64
}

const (
	defaultInvitationTTLMs int64 = 24 * 60 * 60 * 1000
	maxInvitationTTLMs     int64 = 30 * 24 * 60 * 60 * 1000
)

func (a *accessService) createInvitation(caller accessCaller, input invitationCreateInput) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return nil, err
	}
	if caller.AccountID == "" {
		return nil, newAccessError("permission_denied", "Authenticated daemon account is required")
	}
	expiresInMs := defaultInvitationTTLMs
	if input.ExpiresInMs != nil {
		expiresInMs = *input.ExpiresInMs
	}
	if expiresInMs <= 0 || expiresInMs > maxInvitationTTLMs {
		return nil, newAccessError("invalid_input", fmt.Sprintf("expiresInMs must be between 1 and %d", maxInvitationTTLMs))
	}
	var invitation accessInvitation
	now := a.now()
	nowIso := now.Format(time.RFC3339Nano)
	if input.TargetKind == "existing_account" {
		targetID := strings.TrimSpace(input.TargetAccountID)
		if targetID == "" {
			return nil, newAccessError("invalid_input", "targetAccountId is required for existing_account invitations")
		}
		target := a.accountLocked(targetID)
		if target == nil {
			return nil, newAccessError("account_not_found", "Target account not found")
		}
		if target.RevokedAt != nil {
			return nil, newAccessError("account_revoked", "Target account is revoked")
		}
		if err := a.requireOwnerToTouchOwner(caller, target.ID); err != nil {
			return nil, err
		}
		targetPerms := target.Permissions
		if target.ID == "owner" {
			targetPerms = authz.OwnerPermissions()
		}
		if !caller.hasAll(targetPerms) {
			return nil, newAccessError("permission_denied", "Cannot grant permissions you do not hold")
		}
		label := strings.TrimSpace(input.TargetLabel)
		if label == "" {
			label = target.Label
		}
		if len([]rune(label)) > 128 {
			return nil, newAccessError("invalid_input", "targetLabel must be 128 characters or fewer")
		}
		invitation = accessInvitation{
			ID: "inv_" + randomAccessHex(8), TokenHash: "", TargetKind: "existing_account",
			TargetAccountID: &target.ID, TargetLabel: &label,
			CreatedByAccountID: caller.AccountID, CreatedAt: nowIso,
		}
	} else if input.TargetKind == "new_account" {
		label := strings.TrimSpace(input.TargetLabel)
		if label == "" || len([]rune(label)) > 128 {
			return nil, newAccessError("invalid_input", "targetLabel is required for new_account invitations")
		}
		permissions, err := validateAccessPermissions(input.TargetPermissions)
		if err != nil {
			return nil, newAccessError("invalid_input", "targetPermissions is required for new_account invitations")
		}
		if !caller.hasAll(permissions) {
			return nil, newAccessError("permission_denied", "Cannot grant permissions you do not hold")
		}
		invitation = accessInvitation{
			ID: "inv_" + randomAccessHex(8), TargetKind: "new_account",
			TargetLabel: &label, TargetPermissions: permissions,
			CreatedByAccountID: caller.AccountID, CreatedAt: nowIso,
		}
	} else {
		return nil, newAccessError("invalid_input", "Invalid invitation target kind")
	}
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, newAccessError("handler_error", "Could not generate invitation token")
	}
	token := "byspace_inv_" + base64.RawURLEncoding.EncodeToString(tokenBytes)
	sum := sha256.Sum256([]byte(token))
	invitation.TokenHash = hex.EncodeToString(sum[:])
	invitation.ExpiresAt = now.Add(time.Duration(expiresInMs) * time.Millisecond).Format(time.RFC3339Nano)
	a.state.Invitations = append(a.state.Invitations, invitation)
	if err := a.persistLocked(); err != nil {
		a.state.Invitations = a.state.Invitations[:len(a.state.Invitations)-1]
		return nil, newAccessError("handler_error", err.Error())
	}
	return map[string]any{"invitation": accessInvitationSummary(invitation), "token": token}, nil
}

func (a *accessService) listInvitations(caller accessCaller) ([]map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return nil, err
	}
	return a.listPendingInvitationsLocked(), nil
}

func (a *accessService) revokeInvitation(caller accessCaller, invitationID string) (bool, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return false, err
	}
	index := -1
	for i := range a.state.Invitations {
		if a.state.Invitations[i].ID == invitationID && a.state.Invitations[i].ConsumedAt == nil {
			index = i
			break
		}
	}
	if index < 0 {
		return false, nil
	}
	invitation := &a.state.Invitations[index]
	if invitation.TargetKind == "existing_account" && invitation.TargetAccountID != nil {
		if err := a.requireOwnerToTouchOwner(caller, *invitation.TargetAccountID); err != nil {
			return false, err
		}
	}
	nowIso := a.now().Format(time.RFC3339Nano)
	invitation.ConsumedAt = &nowIso
	if err := a.persistLocked(); err != nil {
		invitation.ConsumedAt = nil
		return false, newAccessError("handler_error", err.Error())
	}
	return true, nil
}

type invitationRedemption struct {
	Account      accessAccount
	Credential   map[string]any
	InvitationID string
	CreatedNew   bool
}

func (a *accessService) peekInvitationByToken(token string) (accessInvitation, string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])
	index := -1
	for i := range a.state.Invitations {
		if a.state.Invitations[i].TokenHash == hash {
			index = i
			break
		}
	}
	if index < 0 || a.state.Invitations[index].ConsumedAt != nil {
		return accessInvitation{}, "invalid_invite", "Invitation is invalid or already used"
	}
	invitation := a.state.Invitations[index]
	expiresAt, err := time.Parse(time.RFC3339Nano, invitation.ExpiresAt)
	if err != nil || !expiresAt.After(a.now()) {
		return accessInvitation{}, "invite_expired", "Invitation has expired"
	}
	return invitation, "", ""
}

func (a *accessService) redeemInvitation(token, publicKeyB64, label, clientType string) (*invitationRedemption, string, string) {
	redemption, _, reason, message := a.redeemInvitationChange(token, publicKeyB64, label, clientType)
	return redemption, reason, message
}

func (a *accessService) redeemInvitationChange(token, publicKeyB64, label, clientType string) (*invitationRedemption, *accessChange, string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])
	index := -1
	for i := range a.state.Invitations {
		if a.state.Invitations[i].TokenHash == hash {
			index = i
			break
		}
	}
	if index < 0 || a.state.Invitations[index].ConsumedAt != nil {
		return nil, nil, "invalid_invite", "Invitation is invalid or already used"
	}
	invitation := &a.state.Invitations[index]
	now := a.now()
	expiresAt, err := time.Parse(time.RFC3339Nano, invitation.ExpiresAt)
	if err != nil || !expiresAt.After(now) {
		return nil, nil, "invite_expired", "Invitation has expired"
	}
	issuer := a.accountLocked(invitation.CreatedByAccountID)
	issuerPerms := []string(nil)
	if issuer != nil && issuer.RevokedAt == nil {
		if issuer.ID == "owner" {
			issuerPerms = authz.OwnerPermissions()
		} else {
			issuerPerms = issuer.Permissions
		}
	}
	issuerCanGrant := func(permissions []string) bool {
		for _, required := range append([]string{"access.manage"}, permissions...) {
			if !accessContainsString(issuerPerms, required) {
				return false
			}
		}
		return true
	}

	// Check eligibility of the target before mutating anything.
	var target *accessAccount
	if invitation.TargetKind == "existing_account" {
		if invitation.TargetAccountID == nil {
			return nil, nil, "invalid_invite", "Invitation target account is missing"
		}
		target = a.accountLocked(*invitation.TargetAccountID)
		if target == nil {
			return nil, nil, "invalid_invite", "Target account no longer exists"
		}
		if target.RevokedAt != nil {
			return nil, nil, "account_revoked", "Target account has been revoked"
		}
		permissions := target.Permissions
		if target.ID == "owner" {
			permissions = authz.OwnerPermissions()
		}
		if !issuerCanGrant(permissions) {
			return nil, nil, "invalid_invite", "Invitation issuer is no longer authorized to grant this access"
		}
	} else {
		label := ""
		if invitation.TargetLabel != nil {
			label = strings.TrimSpace(*invitation.TargetLabel)
		}
		if label == "" {
			label = "Collaborator"
		}
		if len([]rune(label)) > 128 {
			return nil, nil, "invalid_invite", "Invitation target label is invalid"
		}
		permissions, permErr := validateAccessPermissions(invitation.TargetPermissions)
		if permErr != nil || len(permissions) == 0 {
			return nil, nil, "invalid_invite", "Invitation has no valid permissions"
		}
		if !issuerCanGrant(permissions) {
			return nil, nil, "invalid_invite", "Invitation issuer is no longer authorized to grant this access"
		}
	}

	// Device key conflicts with another active account are refused.
	for _, credential := range a.state.Credentials {
		if credential.PublicKeyB64 == publicKeyB64 && credential.RevokedAt == nil {
			targetID := ""
			if target != nil {
				targetID = target.ID
			}
			if targetID == "" || credential.AccountID != targetID {
				return nil, nil, "invalid_credential", "Device key is already registered to another account"
			}
		}
	}

	nowIso := now.Format(time.RFC3339Nano)
	createdNew := false
	var account accessAccount
	accountsBefore := append([]accessAccount(nil), a.state.Accounts...)
	credentialsBefore := cloneAccessCredentialsForRollback(a.state.Credentials)
	previousConsumedAt := invitation.ConsumedAt
	if target != nil {
		account = *target
	} else {
		permissions, _ := validateAccessPermissions(invitation.TargetPermissions)
		label := "Collaborator"
		if invitation.TargetLabel != nil && strings.TrimSpace(*invitation.TargetLabel) != "" {
			label = strings.TrimSpace(*invitation.TargetLabel)
		}
		account = accessAccount{
			ID: "acc_" + randomAccessHex(8), Service: false, Label: label,
			Permissions: permissions, Metadata: map[string]any{}, CreatedAt: nowIso,
		}
		a.state.Accounts = append(a.state.Accounts, account)
		createdNew = true
	}
	// Temporarily point credential enrollment at a target account that must exist in the state.
	if createdNew {
		// account is already appended.
	} else {
		// ensure accountLocked finds the stored pointer alongside any metadata updates
		for i := range a.state.Accounts {
			if a.state.Accounts[i].ID == account.ID {
				account = a.state.Accounts[i]
				break
			}
		}
	}
	summary, upsertErr := a.upsertDeviceCredentialLocked(struct {
		accountID     string
		alg           string
		publicKeyB64  string
		label         string
		clientType    string
		allowReassign bool
	}{
		accountID: account.ID, alg: "ed25519", publicKeyB64: publicKeyB64,
		label: label, clientType: clientType, allowReassign: false,
	})
	if upsertErr != nil {
		a.state.Accounts = accountsBefore
		a.state.Credentials = credentialsBefore
		if upsertErr.code == "device_key_conflict" {
			return nil, nil, "invalid_credential", upsertErr.message
		}
		return nil, nil, "invalid_invite", upsertErr.message
	}
	consumedAt := nowIso
	invitation.ConsumedAt = &consumedAt
	if err := a.persistLocked(); err != nil {
		a.state.Accounts = accountsBefore
		a.state.Credentials = credentialsBefore
		invitation.ConsumedAt = previousConsumedAt
		return nil, nil, "invalid_invite", "Could not persist invitation redemption"
	}
	change := a.recordChangeLocked(observeAccountsEffect{})
	return &invitationRedemption{
		Account: account, Credential: summary, InvitationID: invitation.ID, CreatedNew: createdNew,
	}, change, "", ""
}

type accountUpdateInput struct {
	AccountID   string
	Label       *string
	Permissions []string
	HasPerms    bool
	Metadata    map[string]any
	HasMetadata bool
}

func (a *accessService) applyMetadataPatch(base map[string]any, patch map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range base {
		out[key] = value
	}
	for key, value := range patch {
		if value == nil {
			delete(out, key)
		} else {
			out[key] = value
		}
	}
	return out
}

func (a *accessService) accountPermissions(accountID string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accountLocked(accountID)
	if account == nil {
		return nil
	}
	return append([]string(nil), account.Permissions...)
}

func (a *accessService) activeAccountPermissions(accountID string) ([]string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accountLocked(accountID)
	if account == nil || account.RevokedAt != nil {
		return nil, false
	}
	permissions := append([]string(nil), account.Permissions...)
	if account.ID == "owner" {
		permissions = authz.OwnerPermissions()
	}
	return permissions, true
}

func (a *accessService) externalAccountSummary(provider, subject string) (string, []string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.state.Accounts {
		account := &a.state.Accounts[i]
		if account.ExternalProvider == provider && account.ExternalSubject == subject {
			return account.ID, append([]string(nil), account.Permissions...), true
		}
	}
	return "", nil, false
}

func (a *accessService) updateAccount(caller accessCaller, input accountUpdateInput) (map[string]any, *accessError) {
	result, _, err := a.updateAccountChange(caller, input)
	return result, err
}

func (a *accessService) updateAccountChange(caller accessCaller, input accountUpdateInput) (map[string]any, *accessChange, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	targetID := strings.TrimSpace(input.AccountID)
	if targetID == "" {
		targetID = caller.AccountID
	}
	if targetID == "" {
		return nil, nil, newAccessError("invalid_input", "Target accountId is required")
	}
	if caller.AccountID != targetID {
		if err := a.requireManage(caller); err != nil {
			return nil, nil, err
		}
		if err := a.requireOwnerToTouchOwner(caller, targetID); err != nil {
			return nil, nil, err
		}
	}
	if input.HasPerms || input.HasMetadata {
		if err := a.requireManage(caller); err != nil {
			return nil, nil, err
		}
	}
	var nextPermissions []string
	if input.HasPerms {
		normalized, err := validateAccessPermissions(input.Permissions)
		if err != nil {
			return nil, nil, err
		}
		if !caller.hasAll(normalized) {
			return nil, nil, newAccessError("permission_denied", "Cannot grant permissions you do not hold")
		}
		nextPermissions = normalized
	}
	account := a.accountLocked(targetID)
	if account == nil {
		return nil, nil, newAccessError("account_not_found", "Account not found")
	}
	if account.RevokedAt != nil {
		return nil, nil, newAccessError("account_revoked", "Account is revoked")
	}
	if account.ID == "owner" && input.HasPerms {
		return nil, nil, newAccessError("invalid_input", "Built-in owner account permissions cannot be changed")
	}
	previous := cloneAccessAccountForRollback(*account)
	previousPermissions := append([]string(nil), account.Permissions...)
	if input.Label != nil {
		label := strings.TrimSpace(*input.Label)
		if label == "" || len([]rune(label)) > 128 {
			return nil, nil, newAccessError("invalid_input", "Account label must be between 1 and 128 characters")
		}
		account.Label = label
	}
	if input.HasPerms {
		account.Permissions = nextPermissions
	}
	if input.HasMetadata {
		account.Metadata = a.applyMetadataPatch(account.Metadata, input.Metadata)
	}
	if account.ID == "owner" {
		account.Permissions = authz.OwnerPermissions()
	}
	if err := a.persistLocked(); err != nil {
		*account = previous
		return nil, nil, newAccessError("handler_error", err.Error())
	}
	label := account.Label
	permissions := append([]string(nil), account.Permissions...)
	permissionsChanged := !samePermissionSet(previousPermissions, permissions)
	entry := a.accountEntryLocked(account, caller.managesAccess(), caller.AccountID)
	change := a.recordChangeLocked(accountUpdateEffect{
		accountID: targetID, label: label, permissions: permissions,
		permissionsChanged: permissionsChanged, alwaysBroadcast: true,
	})
	return map[string]any{"account": entry}, change, nil
}

func (a *accessService) revokeAccount(caller accessCaller, accountID string) (bool, *accessError) {
	revoked, _, err := a.revokeAccountChange(caller, accountID)
	return revoked, err
}

func (a *accessService) revokeAccountChange(caller accessCaller, accountID string) (bool, *accessChange, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return false, nil, err
	}
	if accountID == "owner" {
		return false, nil, newAccessError("cannot_revoke_owner", "Built-in owner account cannot be revoked")
	}
	account := a.accountLocked(accountID)
	if account == nil || account.RevokedAt != nil {
		return false, nil, nil
	}
	previousAccount := cloneAccessAccountForRollback(*account)
	previousCredentials := cloneAccessCredentialsForRollback(a.state.Credentials)
	now := a.now().Format(time.RFC3339Nano)
	account.RevokedAt = &now
	for i := range a.state.Credentials {
		if a.state.Credentials[i].AccountID == accountID && a.state.Credentials[i].RevokedAt == nil {
			revoked := now
			a.state.Credentials[i].RevokedAt = &revoked
		}
	}
	if err := a.persistLocked(); err != nil {
		*account = previousAccount
		a.state.Credentials = previousCredentials
		return false, nil, newAccessError("handler_error", err.Error())
	}
	_ = os.Remove(a.avatarPath(accountID))
	change := a.recordChangeLocked(accountRevokeEffect{accountID: accountID})
	return true, change, nil
}

func (a *accessService) revokeCredential(caller accessCaller, credentialID string) (bool, *accessError) {
	revoked, _, err := a.revokeCredentialChange(caller, credentialID)
	return revoked, err
}

func (a *accessService) revokeCredentialChange(caller accessCaller, credentialID string) (bool, *accessChange, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := -1
	for i := range a.state.Credentials {
		if a.state.Credentials[i].ID == credentialID {
			index = i
			break
		}
	}
	accountID := ""
	if index >= 0 {
		accountID = a.state.Credentials[index].AccountID
	}
	if caller.managesAccess() {
		if accountID != "" {
			if err := a.requireOwnerToTouchOwner(caller, accountID); err != nil {
				return false, nil, err
			}
		}
	} else if caller.AccountID == "" || accountID != caller.AccountID {
		return false, nil, newAccessError("permission_denied", "You can only revoke your own devices")
	}
	if index < 0 || a.state.Credentials[index].RevokedAt != nil {
		return false, nil, nil
	}
	previous := a.state.Credentials[index]
	if previous.RevokedAt != nil {
		revokedAt := *previous.RevokedAt
		previous.RevokedAt = &revokedAt
	}
	now := a.now().Format(time.RFC3339Nano)
	a.state.Credentials[index].RevokedAt = &now
	if err := a.persistLocked(); err != nil {
		a.state.Credentials[index] = previous
		return false, nil, newAccessError("handler_error", err.Error())
	}
	change := a.recordChangeLocked(credentialRevokeEffect{credentialID: credentialID})
	return true, change, nil
}

type externalAccountInput struct {
	Provider        string
	Subject         string
	Label           string
	Service         bool
	Permissions     []string
	Metadata        map[string]any
	HasMetadata     bool
	AllowReactivate bool
}

func (a *accessService) upsertExternalAccount(caller accessCaller, input externalAccountInput) (map[string]any, bool, *accessError) {
	result, created, _, err := a.upsertExternalAccountChange(caller, input)
	return result, created, err
}

func (a *accessService) upsertExternalAccountChange(caller accessCaller, input externalAccountInput) (map[string]any, bool, *accessChange, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return nil, false, nil, err
	}
	provider := strings.TrimSpace(input.Provider)
	subject := strings.TrimSpace(input.Subject)
	label := strings.TrimSpace(input.Label)
	if provider == "" || subject == "" || label == "" || len(provider) > 128 || len(subject) > 256 || len([]rune(label)) > 128 {
		return nil, false, nil, newAccessError("invalid_input", "provider, subject, label, and at least one permission are required")
	}
	permissions, err := validateAccessPermissions(input.Permissions)
	if err != nil {
		return nil, false, nil, err
	}
	if !caller.hasAll(permissions) {
		return nil, false, nil, newAccessError("permission_denied", "Cannot grant permissions you do not hold")
	}
	var existing *accessAccount
	for i := range a.state.Accounts {
		if a.state.Accounts[i].ExternalProvider == provider && a.state.Accounts[i].ExternalSubject == subject {
			existing = &a.state.Accounts[i]
			break
		}
	}
	now := a.now().Format(time.RFC3339Nano)
	if existing != nil {
		if existing.ID == "owner" {
			return nil, false, nil, newAccessError("invalid_input", "Built-in owner account cannot be linked as an external account")
		}
		if existing.RevokedAt != nil && !input.AllowReactivate {
			return nil, false, nil, newAccessError("account_revoked", "Account is revoked")
		}
		previous := cloneAccessAccountForRollback(*existing)
		oldPermissions := append([]string(nil), existing.Permissions...)
		existing.Label = label
		existing.Service = input.Service
		existing.Permissions = permissions
		if input.HasMetadata {
			existing.Metadata = a.applyMetadataPatch(existing.Metadata, input.Metadata)
		}
		if input.AllowReactivate {
			existing.RevokedAt = nil
		}
		if err := a.persistLocked(); err != nil {
			*existing = previous
			return nil, false, nil, newAccessError("handler_error", err.Error())
		}
		newPermissions := append([]string(nil), existing.Permissions...)
		permissionsChanged := !samePermissionSet(oldPermissions, newPermissions)
		entry := a.accountEntryLocked(existing, true, caller.AccountID)
		change := a.recordChangeLocked(accountUpdateEffect{
			accountID: existing.ID, label: existing.Label, permissions: newPermissions,
			permissionsChanged: permissionsChanged, alwaysBroadcast: permissionsChanged,
		})
		return map[string]any{"account": entry}, false, change, nil
	}
	account := accessAccount{
		ID: "acc_" + randomAccessHex(8), Service: input.Service, Label: label,
		Permissions: permissions, Metadata: map[string]any{}, CreatedAt: now,
		ExternalProvider: provider, ExternalSubject: subject,
	}
	if input.HasMetadata {
		account.Metadata = a.applyMetadataPatch(account.Metadata, input.Metadata)
	}
	a.state.Accounts = append(a.state.Accounts, account)
	if err := a.persistLocked(); err != nil {
		a.state.Accounts = a.state.Accounts[:len(a.state.Accounts)-1]
		return nil, false, nil, newAccessError("handler_error", err.Error())
	}
	newPermissions := append([]string(nil), account.Permissions...)
	entry := a.accountEntryLocked(&account, true, caller.AccountID)
	change := a.recordChangeLocked(accountUpdateEffect{
		accountID: account.ID, label: account.Label, permissions: newPermissions,
		permissionsChanged: false, alwaysBroadcast: false,
	})
	return map[string]any{"account": entry}, true, change, nil
}

type resolvedDeviceCredential struct {
	Account    accessAccount
	Credential accessCredential
}

// resolveCredentialByPublicKey finds the credential registered for a device key and refreshes
// lastUsedAt for an active credential on an active account.
func (a *accessService) resolveCredentialByPublicKey(publicKeyB64 string) *resolvedDeviceCredential {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := -1
	for i := range a.state.Credentials {
		if a.state.Credentials[i].PublicKeyB64 == publicKeyB64 {
			index = i
			break
		}
	}
	if index < 0 {
		return nil
	}
	credential := a.state.Credentials[index]
	account := a.accountLocked(credential.AccountID)
	if account == nil {
		return nil
	}
	if credential.RevokedAt == nil && account.RevokedAt == nil {
		now := a.now().Format(time.RFC3339Nano)
		a.state.Credentials[index].LastUsedAt = now
		credential.LastUsedAt = now
		_ = a.persistLocked()
	}
	accountCopy := *account
	accountCopy.Permissions = append([]string(nil), account.Permissions...)
	return &resolvedDeviceCredential{Account: accountCopy, Credential: credential}
}

// admissionCredential re-reads an active credential and account at handshake finalization so a
// concurrent revocation or permission change cannot be hidden by the admission snapshot.
func (a *accessService) admissionCredential(credentialID, publicKeyB64 string) (*resolvedDeviceCredential, string, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	index := -1
	if credentialID != "" {
		for i := range a.state.Credentials {
			if a.state.Credentials[i].ID == credentialID {
				index = i
				break
			}
		}
	} else if publicKeyB64 != "" {
		for i := range a.state.Credentials {
			if a.state.Credentials[i].PublicKeyB64 == publicKeyB64 {
				index = i
				break
			}
		}
	}
	if index < 0 {
		return nil, "invalid_credential", "Invalid credential"
	}
	credential := a.state.Credentials[index]
	account := a.accountLocked(credential.AccountID)
	if account != nil && account.RevokedAt != nil {
		return nil, "account_revoked", "Account has been revoked"
	}
	if credential.RevokedAt != nil {
		return nil, "invalid_credential", "Device credential has been revoked"
	}
	if account == nil {
		return nil, "invalid_credential", "Invalid credential"
	}
	accountCopy := *account
	accountCopy.Permissions = append([]string(nil), account.Permissions...)
	return &resolvedDeviceCredential{Account: accountCopy, Credential: credential}, "", ""
}

func (a *accessService) upsertDeviceCredentialLocked(input struct {
	accountID     string
	alg           string
	publicKeyB64  string
	label         string
	clientType    string
	allowReassign bool
}) (map[string]any, *accessError) {
	now := a.now().Format(time.RFC3339Nano)
	account := a.accountLocked(input.accountID)
	if account == nil {
		return nil, newAccessError("account_not_found", "Account not found")
	}
	if account.RevokedAt != nil {
		return nil, newAccessError("account_revoked", "Account is revoked")
	}
	existingIndex := -1
	for i := range a.state.Credentials {
		if a.state.Credentials[i].PublicKeyB64 == input.publicKeyB64 {
			existingIndex = i
			break
		}
	}
	if existingIndex >= 0 {
		existing := &a.state.Credentials[existingIndex]
		if existing.RevokedAt == nil && existing.AccountID == input.accountID {
			existing.Label = input.label
			existing.ClientType = input.clientType
			existing.LastUsedAt = now
			return accessCredentialSummary(*existing), nil
		}
		if existing.RevokedAt == nil && existing.AccountID != input.accountID && !input.allowReassign {
			return nil, newAccessError("device_key_conflict", "Device key is already registered to another account")
		}
		a.state.Credentials = append(a.state.Credentials[:existingIndex], a.state.Credentials[existingIndex+1:]...)
	}
	credential := accessCredential{
		ID:           "cred_" + randomAccessHex(8),
		AccountID:    input.accountID,
		Alg:          "ed25519",
		PublicKeyB64: input.publicKeyB64,
		Label:        input.label,
		ClientType:   input.clientType,
		CreatedAt:    now,
		LastUsedAt:   now,
	}
	a.state.Credentials = append(a.state.Credentials, credential)
	return accessCredentialSummary(credential), nil
}

// enrollDevice binds a proven device key to an account. Password enrollment reassigns keys that
// belong to another account to the owner; policy-change enrollment does not.
func (a *accessService) enrollDevice(accountID, alg, publicKeyB64, label, clientType string, allowReassign bool) (map[string]any, *accessError) {
	summary, _, err := a.enrollDeviceChange(accountID, alg, publicKeyB64, label, clientType, allowReassign)
	return summary, err
}

func (a *accessService) enrollDeviceChange(accountID, alg, publicKeyB64, label, clientType string, allowReassign bool) (map[string]any, *accessChange, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	previousCredentials := cloneAccessCredentialsForRollback(a.state.Credentials)
	summary, err := a.upsertDeviceCredentialLocked(struct {
		accountID     string
		alg           string
		publicKeyB64  string
		label         string
		clientType    string
		allowReassign bool
	}{
		accountID: accountID, alg: alg, publicKeyB64: publicKeyB64,
		label: label, clientType: clientType, allowReassign: allowReassign,
	})
	if err != nil {
		a.state.Credentials = previousCredentials
		return nil, nil, err
	}
	if err := a.persistLocked(); err != nil {
		a.state.Credentials = previousCredentials
		return nil, nil, newAccessError("handler_error", err.Error())
	}
	change := a.recordChangeLocked(observeAccountsEffect{})
	return summary, change, nil
}

// enrollPasswordDevice binds a proven device key to the built-in owner account. A key already
// registered to another account is reassigned to the owner, matching the upstream password
// enrollment path.
func (a *accessService) enrollPasswordDevice(alg, publicKeyB64, label, clientType string) (map[string]any, *accessError) {
	summary, _, err := a.enrollPasswordDeviceChange(alg, publicKeyB64, label, clientType)
	return summary, err
}

func (a *accessService) enrollPasswordDeviceChange(alg, publicKeyB64, label, clientType string) (map[string]any, *accessChange, *accessError) {
	return a.enrollDeviceChange("owner", alg, publicKeyB64, label, clientType, true)
}

func randomAccessHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(buf)
}

func (a *accessService) setPolicy(caller accessCaller, mode *string, relayRequiresAuth *bool) (accessPolicy, accessPolicy, *accessError) {
	previous, after, _, _, err := a.setPolicyChange(caller, mode, relayRequiresAuth, nil, "")
	return previous, after, err
}

func (a *accessService) setPolicyChange(
	caller accessCaller,
	mode *string,
	relayRequiresAuth *bool,
	exceptSink frameSink,
	exceptSessionID string,
) (accessPolicy, accessPolicy, string, *accessChange, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return accessPolicy{}, accessPolicy{}, "", nil, err
	}
	previous := a.effectivePolicyLocked()
	if mode != nil && *mode != "open" && *mode != "protected" {
		return accessPolicy{}, accessPolicy{}, "", nil, newAccessError("invalid_input", "Invalid access policy mode")
	}
	if mode != nil && *mode == "open" && a.passwordConfiguredLocked() {
		message := "Remove the daemon password before disabling access control"
		if a.passwordManagedByEnvLocked() {
			message = "Access control cannot be disabled while BYSPACE_PASSWORD is set"
		}
		return accessPolicy{}, accessPolicy{}, "", nil, newAccessError("invalid_input", message)
	}
	if relayRequiresAuth != nil && !*relayRequiresAuth && previous.RelayRequiresAuth {
		return accessPolicy{}, accessPolicy{}, "", nil, newAccessError("invalid_input", "Invite-only relay cannot be turned off")
	}
	if mode != nil && *mode == "open" && previous.Mode == "protected" {
		if !caller.hasAll(authz.OwnerPermissions()) {
			return accessPolicy{}, accessPolicy{}, "", nil, newAccessError("permission_denied", "Relaxing the access policy requires every owner permission")
		}
	}
	nextMode := a.state.Policy.Mode
	if mode != nil {
		nextMode = *mode
	}
	if previous.Mode != "protected" && !caller.LocalIPC && caller.Transport != "local" {
		turnsOnProtected := mode != nil && *mode == "protected"
		turnsOnRelay := relayRequiresAuth != nil && *relayRequiresAuth && !previous.RelayRequiresAuth && caller.Transport == "relay"
		if (turnsOnProtected || turnsOnRelay) && caller.ProvenDevice == nil {
			return accessPolicy{}, accessPolicy{}, "", nil, newAccessError("permission_denied", "Turning on authentication from a remote connection requires a proven device key")
		}
	}
	nextRelay := a.state.Policy.RelayRequiresAuth || nextMode == "protected"
	if relayRequiresAuth != nil && *relayRequiresAuth {
		nextRelay = true
	}
	previousStoredPolicy := a.state.Policy
	previousCredentials := cloneAccessCredentialsForRollback(a.state.Credentials)
	enrolledCredentialID := ""
	turnsOnAuth := (nextMode == "protected" && previous.Mode != "protected") ||
		(nextRelay && !previous.RelayRequiresAuth)
	if turnsOnAuth && caller.ProvenDevice != nil && caller.AccountID != "" {
		summary, err := a.upsertDeviceCredentialLocked(struct {
			accountID     string
			alg           string
			publicKeyB64  string
			label         string
			clientType    string
			allowReassign bool
		}{
			accountID: caller.AccountID, alg: "ed25519",
			publicKeyB64:  caller.ProvenDevice.PublicKeyB64,
			label:         caller.ProvenDevice.Label,
			clientType:    caller.ProvenDevice.ClientType,
			allowReassign: false,
		})
		if err != nil {
			a.state.Credentials = previousCredentials
			return accessPolicy{}, accessPolicy{}, "", nil, err
		}
		enrolledCredentialID, _ = summary["id"].(string)
	}
	a.state.Policy = accessPolicy{Mode: nextMode, RelayRequiresAuth: nextRelay, UpdatedAt: a.now().Format(time.RFC3339Nano)}
	if err := a.persistLocked(); err != nil {
		a.state.Policy = previousStoredPolicy
		a.state.Credentials = previousCredentials
		return accessPolicy{}, accessPolicy{}, "", nil, newAccessError("handler_error", err.Error())
	}
	after := a.effectivePolicyLocked()
	change := a.recordChangeLocked(policySetEffect{
		previous: previous, after: after,
		exceptSink: exceptSink, exceptSession: exceptSessionID,
	})
	return previous, after, enrolledCredentialID, change, nil
}

var strictBase64Pattern = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

func accessAvatarMimeType(raw []byte) string {
	return projecticon.SniffMimeType(raw)
}

// validateAccessAvatar applies the square-image rules and unwraps a PNG-encoded ICO frame.
func validateAccessAvatar(raw []byte) (normalized []byte, mimeType string, err *accessError) {
	if len(raw) == 0 || len(raw) > 512*1024 {
		return nil, "", newAccessError("invalid_avatar", "Avatar must be 512 KB or smaller")
	}
	detected := projecticon.SniffMimeType(raw)
	if detected == "" {
		return nil, "", newAccessError("invalid_avatar", "Unsupported or invalid avatar file")
	}
	normalized = raw
	mimeType = detected
	if detected == "image/x-icon" {
		if frame := projecticon.ExtractIcoPngFrame(raw); frame != nil {
			normalized = frame
			mimeType = "image/png"
		}
	}
	width, height, ok := projecticon.ImageDimensions(normalized, mimeType)
	if !ok || width <= 0 || width != height || width > 1024 {
		return nil, "", newAccessError("invalid_avatar", "Avatar must be a square image up to 1024×1024")
	}
	return normalized, mimeType, nil
}

func (a *accessService) avatarPath(accountID string) string {
	sum := sha256.Sum256([]byte(accountID))
	return filepath.Join(a.homeDir, "accounts", "avatars", hex.EncodeToString(sum[:])+".bin")
}

func (a *accessService) setAccountAvatar(caller accessCaller, accountID string, sourceType string, data string) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	targetID := strings.TrimSpace(accountID)
	if targetID == "" {
		targetID = caller.AccountID
	}
	if targetID == "" {
		return nil, newAccessError("invalid_input", "Target accountId is required")
	}
	if caller.AccountID != targetID {
		if err := a.requireManage(caller); err != nil {
			return nil, err
		}
		if err := a.requireOwnerToTouchOwner(caller, targetID); err != nil {
			return nil, err
		}
	}
	account := a.accountLocked(targetID)
	if account == nil {
		return nil, newAccessError("account_not_found", "Account not found")
	}
	if account.RevokedAt != nil {
		return nil, newAccessError("account_revoked", "Account is revoked")
	}
	path := a.avatarPath(targetID)
	var nextRevision *string
	var nextBytes []byte
	removeFile := false
	if sourceType == "default" {
		removeFile = true
	} else if sourceType == "upload" {
		if len(data) == 0 || len(data)%4 != 0 || !strictBase64Pattern.MatchString(data) {
			return nil, newAccessError("invalid_avatar", "Avatar data must be canonical base64")
		}
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, newAccessError("invalid_avatar", "Avatar data must be canonical base64")
		}
		normalized, mimeType, avatarErr := validateAccessAvatar(raw)
		if avatarErr != nil {
			return nil, avatarErr
		}
		nextBytes = normalized
		normalizedData := base64.StdEncoding.EncodeToString(normalized)
		sum := sha256.Sum256([]byte(mimeType + "\x00" + normalizedData))
		revision := "custom:" + hex.EncodeToString(sum[:])
		nextRevision = &revision
	} else {
		return nil, newAccessError("invalid_input", "Invalid avatar source")
	}

	previousBytes, readErr := os.ReadFile(path)
	previousExisted := readErr == nil
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, newAccessError("invalid_avatar", readErr.Error())
	}
	if removeFile {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, newAccessError("invalid_avatar", err.Error())
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, newAccessError("invalid_avatar", err.Error())
		}
		if err := home.WriteAtomic(path, nextBytes, 0o600); err != nil {
			return nil, newAccessError("invalid_avatar", err.Error())
		}
	}
	previousRevision := account.AvatarRevision
	account.AvatarRevision = nextRevision
	if err := a.persistLocked(); err != nil {
		account.AvatarRevision = previousRevision
		if previousExisted {
			_ = home.WriteAtomic(path, previousBytes, 0o600)
		} else {
			_ = os.Remove(path)
		}
		return nil, newAccessError("handler_error", err.Error())
	}
	return map[string]any{"accountId": targetID, "avatarRevision": accessNullableString(account.AvatarRevision)}, nil
}
func (a *accessService) getAccountAvatar(accountID string) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	account := a.accountLocked(accountID)
	if account == nil {
		return nil, newAccessError("account_not_found", "Account not found")
	}
	if account.AvatarRevision == nil {
		return map[string]any{"accountId": accountID, "avatarRevision": nil, "avatar": nil}, nil
	}
	raw, err := os.ReadFile(a.avatarPath(accountID))
	if err != nil {
		return map[string]any{"accountId": accountID, "avatarRevision": nil, "avatar": nil}, nil
	}
	normalized, mimeType, avatarErr := validateAccessAvatar(raw)
	if avatarErr != nil {
		return map[string]any{"accountId": accountID, "avatarRevision": nil, "avatar": nil}, nil
	}
	return map[string]any{
		"accountId":      accountID,
		"avatarRevision": accessNullableString(account.AvatarRevision),
		"avatar": map[string]any{
			"data": base64.StdEncoding.EncodeToString(normalized), "mimeType": mimeType,
		},
	}, nil
}
