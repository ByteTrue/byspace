package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/ByteTrue/byspace/internal/home"
)

const agentCredentialEnv = "BYSPACE_AGENT_CREDENTIAL"

var agentCredentialHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type agentCredentialRecord struct {
	AgentID   string `json:"agentId"`
	TokenHash string `json:"tokenHash"`
}

type agentCredentialStore struct {
	dir       string
	mu        sync.Mutex
	plaintext map[string]string
	revoked   map[string]struct{}
}

func newAgentCredentialStore(homeDir string) *agentCredentialStore {
	return &agentCredentialStore{
		dir:       filepath.Join(homeDir, "agent-credentials"),
		plaintext: make(map[string]string),
		revoked:   make(map[string]struct{}),
	}
}

func agentCredentialHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *agentCredentialStore) path(agentID string) string {
	digest := sha256.Sum256([]byte(agentID))
	return filepath.Join(s.dir, hex.EncodeToString(digest[:])+".json")
}

func readAgentCredentialRecord(path string) (agentCredentialRecord, bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return agentCredentialRecord{}, false, nil
	}
	if err != nil {
		return agentCredentialRecord{}, false, err
	}
	var rec agentCredentialRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.AgentID == "" || !agentCredentialHashPattern.MatchString(rec.TokenHash) {
		return agentCredentialRecord{}, true, errors.New("invalid credential file")
	}
	return rec, true, nil
}

func (s *agentCredentialStore) ensure(agentID string) (string, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return "", errors.New("agent credential requires an agent ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return "", fmt.Errorf("create agent credential directory: %w", err)
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return "", fmt.Errorf("restrict agent credential directory: %w", err)
	}
	path := s.path(agentID)
	stored, exists, err := readAgentCredentialRecord(path)
	if err != nil {
		return "", fmt.Errorf("read agent credential for %s: %w", agentID, err)
	}
	if exists && stored.AgentID != agentID {
		return "", fmt.Errorf("read agent credential for %s: invalid credential file", agentID)
	}
	if exists {
		if token, ok := s.plaintext[agentID]; ok && token != "" && agentCredentialHash(token) == stored.TokenHash {
			delete(s.revoked, agentID)
			return token, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate agent credential for %s: %w", agentID, err)
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	rec := agentCredentialRecord{AgentID: agentID, TokenHash: agentCredentialHash(token)}
	raw, err := json.Marshal(rec)
	if err != nil {
		return "", fmt.Errorf("encode agent credential for %s: %w", agentID, err)
	}
	if err := home.WriteAtomic(path, raw, 0o600); err != nil {
		return "", fmt.Errorf("persist agent credential for %s: %w", agentID, err)
	}
	s.plaintext[agentID] = token
	delete(s.revoked, agentID)
	return token, nil
}

func (s *agentCredentialStore) authenticate(credential string) (string, bool) {
	if credential == "" {
		return "", false
	}
	hash := agentCredentialHash(credential)
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return "", false
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		rec, exists, err := readAgentCredentialRecord(filepath.Join(s.dir, entry.Name()))
		if err != nil || !exists || rec.AgentID == "" {
			continue
		}
		if filepath.Base(s.path(rec.AgentID)) != entry.Name() {
			continue
		}
		if _, revoked := s.revoked[rec.AgentID]; revoked {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(rec.TokenHash), []byte(hash)) == 1 {
			return rec.AgentID, true
		}
	}
	return "", false
}

func (s *agentCredentialStore) revoke(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked == nil {
		s.revoked = make(map[string]struct{})
	}
	s.revoked[agentID] = struct{}{}
	delete(s.plaintext, agentID)
	if err := os.Remove(s.path(agentID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("revoke agent credential for %s: %w", agentID, err)
	}
	return nil
}

func (s *agentCredentialStore) clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.revoked == nil {
		s.revoked = make(map[string]struct{})
	}
	for agentID := range s.plaintext {
		s.revoked[agentID] = struct{}{}
	}
	s.plaintext = make(map[string]string)
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("clear agent credentials: %w", err)
	}
	var errs []error
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		if rec, exists, readErr := readAgentCredentialRecord(path); readErr == nil && exists && rec.AgentID != "" {
			s.revoked[rec.AgentID] = struct{}{}
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			errs = append(errs, removeErr)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("clear agent credentials: %w", errors.Join(errs...))
	}
	return nil
}

func (s *Server) credentialStore() *agentCredentialStore {
	s.agentCredentialMu.Lock()
	defer s.agentCredentialMu.Unlock()
	if s.agentCredentials == nil {
		s.agentCredentials = newAgentCredentialStore(s.homeDir)
	}
	return s.agentCredentials
}

func (s *Server) ensureAgentCredential(agentID string) (string, error) {
	return s.credentialStore().ensure(agentID)
}

func (s *Server) revokeAgentCredential(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil
	}
	err := s.credentialStore().revoke(agentID)
	s.evictAgentCredentialSessions(agentID)
	return err
}

func (s *Server) revokeAgentCredentialQuietly(agentID string) {
	if err := s.revokeAgentCredential(agentID); err != nil {
		slog.Warn("could not revoke agent credential", "agentId", agentID, "error", err)
	}
}

func (s *Server) clearAgentCredentials() {
	if s == nil {
		return
	}
	var store *agentCredentialStore
	if s.homeDir != "" {
		store = s.credentialStore()
	} else {
		s.agentCredentialMu.Lock()
		store = s.agentCredentials
		s.agentCredentialMu.Unlock()
	}
	if store != nil {
		if err := store.clear(); err != nil {
			slog.Warn("could not clear agent credentials", "error", err)
		}
	}
	s.evictClientSessionsMatching(nil, "Agent credential revoked", func(session *connectedClientSession) bool {
		return session.AuthMethod == "agent_credential"
	})
}

func (s *Server) evictAgentCredentialSessions(agentID string) int {
	principal := "agent:" + strings.TrimSpace(agentID)
	return s.evictClientSessionsMatching(nil, "Agent credential revoked", func(session *connectedClientSession) bool {
		return session.AuthMethod == "agent_credential" && session.PrincipalID == principal
	})
}

func (s *Server) agentIDForCredential(credential string) (string, bool) {
	if credential == "" {
		return "", false
	}
	agentID, ok := s.credentialStore().authenticate(credential)
	if !ok {
		return "", false
	}
	rec, err := s.store.GetAgent(agentID)
	if err != nil || rec == nil {
		return "", false
	}
	if rec.ArchivedAt != nil {
		s.revokeAgentCredentialQuietly(agentID)
		return "", false
	}
	return agentID, true
}
