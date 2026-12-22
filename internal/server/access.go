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

type accessState struct {
	Version     int                `json:"version"`
	Policy      accessPolicy       `json:"policy"`
	Accounts    []accessAccount    `json:"accounts"`
	Credentials []accessCredential `json:"credentials"`
}

type sessionAccessScope struct {
	ProjectIDs   []string `json:"projectIds,omitempty"`
	WorkspaceIDs []string `json:"workspaceIds,omitempty"`
	PathPrefixes []string `json:"pathPrefixes,omitempty"`
}

type accessService struct {
	mu               sync.Mutex
	homeDir          string
	path             string
	state            accessState
	now              func() time.Time
	passwordStatus   func() daemonPasswordStatus
	onAccountsChange func()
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
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.passwordConfiguredLocked() || a.passwordManagedByEnvLocked() {
		return false
	}
	if a.state.Policy.Mode == "protected" && a.state.Policy.RelayRequiresAuth {
		return false
	}
	a.state.Policy.Mode = "protected"
	a.state.Policy.RelayRequiresAuth = true
	a.state.Policy.UpdatedAt = a.now().Format(time.RFC3339Nano)
	_ = a.persistLocked()
	return true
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
	return map[string]any{"accounts": entries}, nil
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

func (a *accessService) updateAccount(caller accessCaller, input accountUpdateInput) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	targetID := strings.TrimSpace(input.AccountID)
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
	if input.HasPerms || input.HasMetadata {
		if err := a.requireManage(caller); err != nil {
			return nil, err
		}
	}
	var nextPermissions []string
	if input.HasPerms {
		normalized, err := validateAccessPermissions(input.Permissions)
		if err != nil {
			return nil, err
		}
		if !caller.hasAll(normalized) {
			return nil, newAccessError("permission_denied", "Cannot grant permissions you do not hold")
		}
		nextPermissions = normalized
	}
	account := a.accountLocked(targetID)
	if account == nil {
		return nil, newAccessError("account_not_found", "Account not found")
	}
	if account.RevokedAt != nil {
		return nil, newAccessError("account_revoked", "Account is revoked")
	}
	if account.ID == "owner" && input.HasPerms {
		return nil, newAccessError("invalid_input", "Built-in owner account permissions cannot be changed")
	}
	if input.Label != nil {
		label := strings.TrimSpace(*input.Label)
		if label == "" || len([]rune(label)) > 128 {
			return nil, newAccessError("invalid_input", "Account label must be between 1 and 128 characters")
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
		return nil, newAccessError("handler_error", err.Error())
	}
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
	}
	entry := a.accountEntryLocked(account, caller.managesAccess(), caller.AccountID)
	return map[string]any{"account": entry}, nil
}

func (a *accessService) revokeAccount(caller accessCaller, accountID string) (bool, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return false, err
	}
	if accountID == "owner" {
		return false, newAccessError("cannot_revoke_owner", "Built-in owner account cannot be revoked")
	}
	account := a.accountLocked(accountID)
	if account == nil || account.RevokedAt != nil {
		return false, nil
	}
	now := a.now().Format(time.RFC3339Nano)
	account.RevokedAt = &now
	for i := range a.state.Credentials {
		if a.state.Credentials[i].AccountID == accountID && a.state.Credentials[i].RevokedAt == nil {
			revoked := now
			a.state.Credentials[i].RevokedAt = &revoked
		}
	}
	if err := a.persistLocked(); err != nil {
		return false, newAccessError("handler_error", err.Error())
	}
	_ = os.Remove(a.avatarPath(accountID))
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
	}
	return true, nil
}

func (a *accessService) revokeCredential(caller accessCaller, credentialID string) (bool, *accessError) {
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
				return false, err
			}
		}
	} else if caller.AccountID == "" || accountID != caller.AccountID {
		return false, newAccessError("permission_denied", "You can only revoke your own devices")
	}
	if index < 0 || a.state.Credentials[index].RevokedAt != nil {
		return false, nil
	}
	now := a.now().Format(time.RFC3339Nano)
	a.state.Credentials[index].RevokedAt = &now
	if err := a.persistLocked(); err != nil {
		return false, newAccessError("handler_error", err.Error())
	}
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
	}
	return true, nil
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
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return nil, false, err
	}
	provider := strings.TrimSpace(input.Provider)
	subject := strings.TrimSpace(input.Subject)
	label := strings.TrimSpace(input.Label)
	if provider == "" || subject == "" || label == "" || len(provider) > 128 || len(subject) > 256 || len([]rune(label)) > 128 {
		return nil, false, newAccessError("invalid_input", "provider, subject, label, and at least one permission are required")
	}
	permissions, err := validateAccessPermissions(input.Permissions)
	if err != nil {
		return nil, false, err
	}
	if !caller.hasAll(permissions) {
		return nil, false, newAccessError("permission_denied", "Cannot grant permissions you do not hold")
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
			return nil, false, newAccessError("invalid_input", "Built-in owner account cannot be linked as an external account")
		}
		if existing.RevokedAt != nil && !input.AllowReactivate {
			return nil, false, newAccessError("account_revoked", "Account is revoked")
		}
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
			return nil, false, newAccessError("handler_error", err.Error())
		}
		if a.onAccountsChange != nil {
			go a.onAccountsChange()
		}
		return map[string]any{"account": a.accountEntryLocked(existing, true, caller.AccountID)}, false, nil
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
		return nil, false, newAccessError("handler_error", err.Error())
	}
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
	}
	return map[string]any{"account": a.accountEntryLocked(&account, true, caller.AccountID)}, true, nil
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
	return &resolvedDeviceCredential{Account: *account, Credential: credential}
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
			if err := a.persistLocked(); err != nil {
				return nil, newAccessError("handler_error", err.Error())
			}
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
	if err := a.persistLocked(); err != nil {
		return nil, newAccessError("handler_error", err.Error())
	}
	return accessCredentialSummary(credential), nil
}

// enrollDevice binds a proven device key to an account. Password enrollment reassigns keys that
// belong to another account to the owner; policy-change enrollment does not.
func (a *accessService) enrollDevice(accountID, alg, publicKeyB64, label, clientType string, allowReassign bool) (map[string]any, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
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
		return nil, err
	}
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
	}
	return summary, nil
}

// enrollPasswordDevice binds a proven device key to the built-in owner account. A key already
// registered to another account is reassigned to the owner, matching the upstream password
// enrollment path.
func (a *accessService) enrollPasswordDevice(alg, publicKeyB64, label, clientType string) (map[string]any, *accessError) {
	return a.enrollDevice("owner", alg, publicKeyB64, label, clientType, true)
}

func randomAccessHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(buf)
}

func (a *accessService) setPolicy(caller accessCaller, mode *string, relayRequiresAuth *bool) (accessPolicy, accessPolicy, *accessError) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.requireManage(caller); err != nil {
		return accessPolicy{}, accessPolicy{}, err
	}
	previous := a.effectivePolicyLocked()
	if mode != nil && *mode != "open" && *mode != "protected" {
		return accessPolicy{}, accessPolicy{}, newAccessError("invalid_input", "Invalid access policy mode")
	}
	if mode != nil && *mode == "open" && a.passwordConfiguredLocked() {
		message := "Remove the daemon password before disabling access control"
		if a.passwordManagedByEnvLocked() {
			message = "Access control cannot be disabled while BYSPACE_PASSWORD is set"
		}
		return accessPolicy{}, accessPolicy{}, newAccessError("invalid_input", message)
	}
	if relayRequiresAuth != nil && !*relayRequiresAuth && previous.RelayRequiresAuth {
		return accessPolicy{}, accessPolicy{}, newAccessError("invalid_input", "Invite-only relay cannot be turned off")
	}
	if mode != nil && *mode == "open" && previous.Mode == "protected" {
		if !caller.hasAll(authz.OwnerPermissions()) {
			return accessPolicy{}, accessPolicy{}, newAccessError("permission_denied", "Relaxing the access policy requires every owner permission")
		}
	}
	nextMode := a.state.Policy.Mode
	if mode != nil {
		nextMode = *mode
	}
	nextRelay := a.state.Policy.RelayRequiresAuth || nextMode == "protected"
	if relayRequiresAuth != nil && *relayRequiresAuth {
		nextRelay = true
	}
	turnsOnAuth := (nextMode == "protected" && previous.Mode != "protected") ||
		(nextRelay && !previous.RelayRequiresAuth)
	if turnsOnAuth && caller.ProvenDevice != nil && caller.AccountID != "" {
		if _, err := a.upsertDeviceCredentialLocked(struct {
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
		}); err != nil {
			return accessPolicy{}, accessPolicy{}, err
		}
	}
	a.state.Policy = accessPolicy{Mode: nextMode, RelayRequiresAuth: nextRelay, UpdatedAt: a.now().Format(time.RFC3339Nano)}
	if err := a.persistLocked(); err != nil {
		return accessPolicy{}, accessPolicy{}, newAccessError("handler_error", err.Error())
	}
	after := a.effectivePolicyLocked()
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
	}
	return previous, after, nil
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
	if sourceType == "default" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, newAccessError("invalid_avatar", err.Error())
		}
		account.AvatarRevision = nil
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
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, newAccessError("invalid_avatar", err.Error())
		}
		if err := home.WriteAtomic(path, normalized, 0o600); err != nil {
			return nil, newAccessError("invalid_avatar", err.Error())
		}
		normalizedData := base64.StdEncoding.EncodeToString(normalized)
		sum := sha256.Sum256([]byte(mimeType + "\x00" + normalizedData))
		revision := "custom:" + hex.EncodeToString(sum[:])
		account.AvatarRevision = &revision
	} else {
		return nil, newAccessError("invalid_input", "Invalid avatar source")
	}
	if err := a.persistLocked(); err != nil {
		return nil, newAccessError("handler_error", err.Error())
	}
	if a.onAccountsChange != nil {
		go a.onAccountsChange()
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
