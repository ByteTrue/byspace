package server

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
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
)

const (
	mcpTokenPrefix            = "pmcp"
	mcpLastUsedWriteInterval  = 60 * time.Second
	mcpCredentialLimitMessage = "MCP Server keeps at most 200 tokens and sign-ins. Revoke one first."
)

var (
	mcpTokenPattern        = regexp.MustCompile(`^pmcp_([a-f0-9]{16})_([A-Za-z0-9_-]{43})$`)
	mcpCredentialIDPattern = regexp.MustCompile(`^[a-f0-9]{16}$`)
	mcpSecretHashPattern   = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type mcpStoredCredential struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	SecretHash   string   `json:"secretHash"`
	Permissions  []string `json:"permissions"`
	CreatedAt    string   `json:"createdAt"`
	LastUsedAt   *string  `json:"lastUsedAt"`
	ExpiresAt    *string  `json:"expiresAt"`
	AuthKind     string   `json:"authKind"`
	RedirectHost *string  `json:"redirectHost"`
}

type mcpCredentialFile struct {
	Version     int               `json:"version"`
	Credentials []json.RawMessage `json:"credentials"`
}

type mcpCredentialLimitError struct{}

func (e *mcpCredentialLimitError) Error() string { return mcpCredentialLimitMessage }

type mcpCredentialStore struct {
	mu         sync.Mutex
	homeDir    string
	now        func() time.Time
	raw        []json.RawMessage
	source     []byte
	loadErr    error
	lastUsedAt map[string]time.Time
	listeners  map[int]func()
	nextSubID  int
}

func newMCPCredentialStore(homeDir string) *mcpCredentialStore {
	store := &mcpCredentialStore{
		homeDir:    homeDir,
		now:        time.Now,
		lastUsedAt: map[string]time.Time{},
		listeners:  map[int]func(){},
	}
	store.load()
	return store
}

func (s *mcpCredentialStore) path() string {
	return filepath.Join(s.homeDir, "mcp-server-credentials.json")
}

func (s *mcpCredentialStore) load() {
	data, err := os.ReadFile(s.path())
	if os.IsNotExist(err) {
		if _, linkErr := os.Lstat(s.path()); os.IsNotExist(linkErr) {
			return
		}
	}
	var file mcpCredentialFile
	if err != nil || json.Unmarshal(data, &file) != nil || file.Version != 1 || file.Credentials == nil {
		s.loadErr = newMCPServerError("invalid_config", "Cannot read mcp-server-credentials.json. Check permissions, repair the file without restoring revoked credentials and restart the Host.")
		return
	}
	s.source = data
	s.raw = file.Credentials
}

func (s *mcpCredentialStore) subscribe(listener func()) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextSubID
	s.nextSubID++
	s.listeners[id] = listener
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

func (s *mcpCredentialStore) listenersLocked() []func() {
	listeners := make([]func(), 0, len(s.listeners))
	for _, listener := range s.listeners {
		listeners = append(listeners, listener)
	}
	return listeners
}

func notifyMCPListeners(listeners []func()) {
	for _, listener := range listeners {
		listener()
	}
}

func isValidMCPPermission(permission string) bool {
	return authz.IsDaemonPermission(permission)
}

func parseStoredMCPCredential(raw json.RawMessage) *mcpStoredCredential {
	var stored mcpStoredCredential
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil
	}
	if !mcpCredentialIDPattern.MatchString(stored.ID) || !mcpSecretHashPattern.MatchString(stored.SecretHash) {
		return nil
	}
	if stored.AuthKind != "token" && stored.AuthKind != "oauth" {
		return nil
	}
	for _, permission := range stored.Permissions {
		if !isValidMCPPermission(permission) {
			return nil
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, stored.CreatedAt); err != nil {
		return nil
	}
	if stored.LastUsedAt != nil {
		if _, err := time.Parse(time.RFC3339Nano, *stored.LastUsedAt); err != nil {
			return nil
		}
	}
	if stored.ExpiresAt != nil {
		if _, err := time.Parse(time.RFC3339Nano, *stored.ExpiresAt); err != nil {
			return nil
		}
	}
	return &stored
}

func (s *mcpCredentialStore) listLocked() []mcpStoredCredential {
	out := make([]mcpStoredCredential, 0, len(s.raw))
	for _, entry := range s.raw {
		if parsed := parseStoredMCPCredential(entry); parsed != nil {
			out = append(out, *parsed)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *mcpCredentialStore) list() []mcpStoredCredential {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listLocked()
}

func (s *mcpCredentialStore) saveLocked() error {
	// Issuance, revocation and last-used updates share this writer. A failed
	// load or an intervening edit must never become a new credential file.
	if s.loadErr != nil {
		return s.loadErr
	}
	current, readErr := os.ReadFile(s.path())
	if s.source == nil && os.IsNotExist(readErr) {
		if _, err := os.Lstat(s.path()); os.IsNotExist(err) {
			readErr = nil
		}
	}
	if readErr != nil || (s.source == nil) != (current == nil) || !bytes.Equal(current, s.source) {
		return newMCPServerError("invalid_config", "mcp-server-credentials.json changed or is unreadable. Check the file and restart the Host.")
	}
	data, err := json.MarshalIndent(mcpCredentialFile{Version: 1, Credentials: s.raw}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := home.WriteAtomic(s.path(), data, 0600); err != nil {
		return err
	}
	s.source = data
	return nil
}

func hashMCPSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomHexString(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return hex.EncodeToString(buf)
}

func randomBase64URL(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func mcpCredentialPayload(stored mcpStoredCredential) map[string]any {
	permissions := stored.Permissions
	if permissions == nil {
		permissions = []string{}
	}
	row := map[string]any{
		"id":           stored.ID,
		"label":        stored.Label,
		"authKind":     stored.AuthKind,
		"permissions":  permissions,
		"createdAt":    stored.CreatedAt,
		"lastUsedAt":   nil,
		"expiresAt":    nil,
		"redirectHost": nil,
	}
	if stored.LastUsedAt != nil {
		row["lastUsedAt"] = *stored.LastUsedAt
	}
	if stored.ExpiresAt != nil {
		row["expiresAt"] = *stored.ExpiresAt
	}
	if stored.RedirectHost != nil {
		row["redirectHost"] = *stored.RedirectHost
	}
	return row
}

func (s *mcpCredentialStore) issue(label, authKind string, permissions []string, expiresAt *string, redirectHost *string) (map[string]any, string, error) {
	permissions = dedupePermissions(permissions)
	if len(permissions) == 0 {
		return nil, "", newMCPServerError("invalid_config", "Choose at least one permission.")
	}
	id := randomHexString(8)
	secret := randomBase64URL(32)
	now := s.now().UTC().Format(time.RFC3339Nano)
	stored := mcpStoredCredential{
		ID: id, Label: label, SecretHash: hashMCPSecret(secret), Permissions: permissions,
		CreatedAt: now, LastUsedAt: nil, ExpiresAt: expiresAt, AuthKind: authKind, RedirectHost: redirectHost,
	}
	s.mu.Lock()
	if len(s.raw) >= mcpServerMaxCredentials {
		s.mu.Unlock()
		return nil, "", &mcpCredentialLimitError{}
	}
	encoded, err := json.Marshal(stored)
	if err != nil {
		s.mu.Unlock()
		return nil, "", err
	}
	s.raw = append(s.raw, encoded)
	if err := s.saveLocked(); err != nil {
		s.raw = s.raw[:len(s.raw)-1]
		s.mu.Unlock()
		return nil, "", err
	}
	listeners := s.listenersLocked()
	s.mu.Unlock()
	notifyMCPListeners(listeners)
	return mcpCredentialPayload(stored), fmt.Sprintf("%s_%s_%s", mcpTokenPrefix, id, secret), nil
}

func (s *mcpCredentialStore) authenticate(token string, accepted map[string]struct{}) *mcpStoredCredential {
	match := mcpTokenPattern.FindStringSubmatch(token)
	if match == nil {
		return nil
	}
	id, secret := match[1], match[2]
	s.mu.Lock()
	now := s.now()
	stored := s.lookupLocked(id, hashMCPSecret(secret), accepted, now)
	if stored == nil {
		s.mu.Unlock()
		return nil
	}
	usedAt := now.UTC().Format(time.RFC3339Nano)
	changed := s.recordUseLocked(stored.ID, now, usedAt)
	listeners := []func(){}
	if changed {
		listeners = s.listenersLocked()
	}
	s.mu.Unlock()
	notifyMCPListeners(listeners)
	copy := *stored
	copy.LastUsedAt = &usedAt
	return &copy
}

func (s *mcpCredentialStore) recordUseLocked(id string, now time.Time, usedAt string) bool {
	if written, ok := s.lastUsedAt[id]; ok && now.Sub(written) < mcpLastUsedWriteInterval {
		return false
	}
	s.lastUsedAt[id] = now
	changed := false
	for i, entry := range s.raw {
		parsed := parseStoredMCPCredential(entry)
		if parsed == nil || parsed.ID != id {
			continue
		}
		parsed.LastUsedAt = &usedAt
		encoded, err := json.Marshal(parsed)
		if err != nil {
			continue
		}
		s.raw[i] = encoded
		changed = true
		break
	}
	if !changed {
		return false
	}
	if err := s.saveLocked(); err != nil {
		return false
	}
	return true
}

func (s *mcpCredentialStore) revoke(id string) bool {
	s.mu.Lock()
	kept := make([]json.RawMessage, 0, len(s.raw))
	removed := false
	for _, entry := range s.raw {
		var partial struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(entry, &partial) == nil && partial.ID == id {
			removed = true
			continue
		}
		kept = append(kept, entry)
	}
	if !removed {
		s.mu.Unlock()
		return false
	}
	previous := s.raw
	s.raw = kept
	if err := s.saveLocked(); err != nil {
		s.raw = previous
		s.mu.Unlock()
		return false
	}
	delete(s.lastUsedAt, id)
	listeners := s.listenersLocked()
	s.mu.Unlock()
	notifyMCPListeners(listeners)
	return true
}

func (s *mcpCredentialStore) credentialsPayload() []map[string]any {
	entries := s.list()
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		out = append(out, mcpCredentialPayload(entry))
	}
	return out
}

func canonicalMCPTimestamp(value string) (string, bool) {
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return "", false
	}
	return parsed.UTC().Format(time.RFC3339Nano), true
}

func cleanMCPLabel(label string) (string, error) {
	trimmed := strings.TrimSpace(label)
	if trimmed == "" || len(trimmed) > mcpServerMaxLabelLength {
		return "", newMCPServerError("invalid_config", "The name must be between 1 and 100 characters.")
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return "", newMCPServerError("invalid_config", "The name cannot contain a NUL character.")
	}
	return trimmed, nil
}

func mcpOAuthSigningKeyPath(homeDir string) string {
	return filepath.Join(homeDir, "mcp-server-oauth-key.json")
}

func osReadFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func osIsNotExist(err error) bool {
	return os.IsNotExist(err)
}

func writeMCPFile(path string, data []byte) error {
	return home.WriteAtomic(path, data, 0o600)
}

func (s *mcpCredentialStore) lookupLocked(id, secretHash string, accepted map[string]struct{}, now time.Time) *mcpStoredCredential {
	var stored *mcpStoredCredential
	for _, entry := range s.raw {
		parsed := parseStoredMCPCredential(entry)
		if parsed != nil && parsed.ID == id {
			stored = parsed
			break
		}
	}
	if stored == nil {
		return nil
	}
	presented := []byte(secretHash)
	expected := []byte(stored.SecretHash)
	if len(presented) != len(expected) || subtle.ConstantTimeCompare(presented, expected) != 1 {
		return nil
	}
	if _, ok := accepted[stored.AuthKind]; !ok {
		return nil
	}

	if stored.ExpiresAt != nil {
		expires, err := time.Parse(time.RFC3339Nano, *stored.ExpiresAt)
		if err != nil || !expires.After(now) {
			return nil
		}
	}

	return stored
}

func (s *mcpCredentialStore) current(credential *mcpStoredCredential, accepted map[string]struct{}) *mcpStoredCredential {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored := s.lookupLocked(credential.ID, credential.SecretHash, accepted, s.now())
	if stored == nil || stored.AuthKind != credential.AuthKind {
		return nil
	}
	return stored
}
