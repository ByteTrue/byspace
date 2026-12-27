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
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/ByteTrue/byspace/internal/home"
)

const agentCredentialEnv = "BYSPACE_AGENT_CREDENTIAL"

var agentCredentialHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type agentCredentialRecord struct {
	AgentID   string `json:"agentId"`
	TokenHash string `json:"tokenHash"`
}

// agentCredentialTombstone keeps a revoked agent credential's digest invalid across restarts
// when the credential file could not be removed. Its presence, rather than a writable record,
// is authoritative; TokenHash is best-effort metadata for cleanup and never contains the token.
type agentCredentialTombstone struct {
	AgentID   string `json:"agentId"`
	TokenHash string `json:"tokenHash,omitempty"`
}

// Authentication sees an immutable deny list. A clear denies every record until
// the directory scan finishes, including records inherited from an earlier process.
type credentialRevocations struct {
	revoked  map[string]struct{}
	clearing bool
}

type agentCredentialStore struct {
	dir  string
	view atomic.Pointer[credentialRevocations]

	// Serialize file transactions and their private working set. Once initialized,
	// readers never take this lock or share the writer's mutable maps.
	writeMu          sync.Mutex
	plaintext        map[string]string
	revoked          map[string]struct{}
	tombstones       map[string]agentCredentialTombstone
	revocationLoaded bool
	revision         atomic.Uint64
}

func newAgentCredentialStore(homeDir string) *agentCredentialStore {
	return &agentCredentialStore{
		dir:        filepath.Join(homeDir, "agent-credentials"),
		plaintext:  make(map[string]string),
		revoked:    make(map[string]struct{}),
		tombstones: make(map[string]agentCredentialTombstone),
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

func (s *agentCredentialStore) tombstonePath(agentID string) string {
	digest := sha256.Sum256([]byte(agentID))
	return filepath.Join(s.dir, hex.EncodeToString(digest[:])+".revoked")
}

func readAgentCredentialTombstone(path string) (agentCredentialTombstone, bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return agentCredentialTombstone{}, false, nil
	}
	if err != nil {
		return agentCredentialTombstone{}, false, err
	}
	var tomb agentCredentialTombstone
	if err := json.Unmarshal(raw, &tomb); err != nil || tomb.AgentID == "" ||
		(tomb.TokenHash != "" && !agentCredentialHashPattern.MatchString(tomb.TokenHash)) {
		return agentCredentialTombstone{}, true, errors.New("invalid credential tombstone")
	}
	return tomb, true, nil
}

func (s *agentCredentialStore) publishRevocations(clearing bool) {
	if s.revocationLoaded {
		s.view.Store(&credentialRevocations{revoked: maps.Clone(s.revoked), clearing: clearing})
	}
}

func (s *agentCredentialStore) revocations() *credentialRevocations {
	if view := s.view.Load(); view != nil {
		return view
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.loadRevocationStateLocked(); err != nil {
		return nil
	}
	return s.view.Load()
}

// loadRevocationStateLocked reads durable tombstones once and removes tombstones whose revoked
// credential is already gone. A tombstone with a newer record digest is obsolete too: the old
// token was replaced and must not keep blocking the new one.
func (s *agentCredentialStore) loadRevocationStateLocked() error {
	if s.revoked == nil {
		s.revoked = make(map[string]struct{})
	}
	if s.tombstones == nil {
		s.tombstones = make(map[string]agentCredentialTombstone)
	}
	if s.revocationLoaded {
		return nil
	}
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		s.revocationLoaded = true
		s.publishRevocations(false)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read agent credential revocations: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".revoked" {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		tomb, exists, readErr := readAgentCredentialTombstone(path)
		if readErr != nil || !exists {
			if readErr == nil {
				readErr = errors.New("invalid credential tombstone")
			}
			return fmt.Errorf("read agent credential revocations: %w", readErr)
		}
		if filepath.Base(s.tombstonePath(tomb.AgentID)) != entry.Name() {
			return errors.New("read agent credential revocations: invalid credential tombstone")
		}
		s.tombstones[tomb.AgentID] = tomb
		s.revoked[tomb.AgentID] = struct{}{}
	}
	s.revocationLoaded = true
	if cleanupErr := s.cleanupTombstonesLocked(); cleanupErr != nil {
		slog.Warn("could not clean agent credential revocation tombstones", "error", cleanupErr)
	}
	s.publishRevocations(false)
	return nil
}

func (s *agentCredentialStore) cleanupTombstonesLocked() error {
	if len(s.tombstones) == 0 {
		return nil
	}
	var errs []error
	for agentID, tomb := range s.tombstones {
		recordPath := s.path(agentID)
		rec, exists, readErr := readAgentCredentialRecord(recordPath)
		if readErr != nil {
			// An unreadable record may still contain the revoked digest; keep the tombstone.
			continue
		}
		if exists && tomb.TokenHash != "" && rec.TokenHash != tomb.TokenHash {
			if removeErr := os.Remove(s.tombstonePath(agentID)); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				errs = append(errs, removeErr)
				continue
			}
			delete(s.tombstones, agentID)
			delete(s.revoked, agentID)
			continue
		}
		if exists {
			if removeErr := os.Remove(recordPath); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				continue
			}
		}
		if removeErr := os.Remove(s.tombstonePath(agentID)); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			errs = append(errs, removeErr)
			continue
		}
		delete(s.tombstones, agentID)
	}
	if len(errs) > 0 {
		return fmt.Errorf("clean agent credential revocations: %w", errors.Join(errs...))
	}
	return nil
}

func (s *agentCredentialStore) writeTombstoneLocked(agentID, tokenHash string) error {
	if s.tombstones == nil {
		s.tombstones = make(map[string]agentCredentialTombstone)
	}
	tomb := agentCredentialTombstone{AgentID: agentID, TokenHash: tokenHash}
	raw, err := json.Marshal(tomb)
	if err != nil {
		return fmt.Errorf("persist agent credential revocation for %s: %w", agentID, err)
	}
	if err := home.WriteAtomic(s.tombstonePath(agentID), raw, 0o600); err != nil {
		return fmt.Errorf("persist agent credential revocation for %s: %w", agentID, err)
	}
	s.tombstones[agentID] = tomb
	return nil
}

func (s *agentCredentialStore) removeTombstoneLocked(agentID string) error {
	if err := os.Remove(s.tombstonePath(agentID)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("clear agent credential revocation for %s: %w", agentID, err)
	}
	delete(s.tombstones, agentID)
	return nil
}

func (s *agentCredentialStore) currentRevision() uint64 {
	if s == nil {
		return 0
	}
	return s.revision.Load()
}

func (s *agentCredentialStore) ensure(agentID string) (string, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return "", errors.New("agent credential requires an agent ID")
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.loadRevocationStateLocked(); err != nil {
		return "", fmt.Errorf("load agent credential revocations: %w", err)
	}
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
		_, revoked := s.revoked[agentID]
		_, hasTombstone := s.tombstones[agentID]
		if !revoked && !hasTombstone {
			if token, ok := s.plaintext[agentID]; ok && token != "" && agentCredentialHash(token) == stored.TokenHash {
				return token, nil
			}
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
	if _, hasTombstone := s.tombstones[agentID]; hasTombstone {
		if err := s.removeTombstoneLocked(agentID); err != nil {
			s.revision.Add(1)
			return "", err
		}
	}
	s.plaintext[agentID] = token
	delete(s.revoked, agentID)
	s.publishRevocations(false)
	s.revision.Add(1)
	return token, nil
}

func (s *agentCredentialStore) authenticate(credential string) (string, bool) {
	if credential == "" {
		return "", false
	}
	return s.authenticateHash(agentCredentialHash(credential))
}

func (s *agentCredentialStore) authenticateHash(hash string) (string, bool) {
	if !agentCredentialHashPattern.MatchString(hash) {
		return "", false
	}
	view := s.revocations()
	if view == nil || view.clearing {
		return "", false
	}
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
		if _, revoked := view.revoked[rec.AgentID]; revoked {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(rec.TokenHash), []byte(hash)) == 1 {
			// Rotation, clear or revocation may have invalidated the file we read.
			// Re-read a match if the writer published during the scan.
			if current := s.view.Load(); current != view {
				if current.clearing {
					return "", false
				}
				if _, denied := current.revoked[rec.AgentID]; denied {
					return "", false
				}
				latest, exists, err := readAgentCredentialRecord(s.path(rec.AgentID))
				if err != nil || !exists || latest != rec || s.view.Load() != current {
					return "", false
				}
			}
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
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	loadErr := s.loadRevocationStateLocked()
	if s.revoked == nil {
		s.revoked = make(map[string]struct{})
	}
	s.revoked[agentID] = struct{}{}
	delete(s.plaintext, agentID)
	s.publishRevocations(false)
	s.revision.Add(1)
	path := s.path(agentID)
	rec, exists, readErr := readAgentCredentialRecord(path)
	tokenHash := ""
	if readErr == nil && exists && rec.AgentID == agentID {
		tokenHash = rec.TokenHash
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		revokeErr := fmt.Errorf("revoke agent credential for %s: %w", agentID, err)
		tombErr := s.writeTombstoneLocked(agentID, tokenHash)
		return errors.Join(revokeErr, tombErr, loadErr)
	}
	if err := s.removeTombstoneLocked(agentID); err != nil {
		return errors.Join(err, loadErr)
	}
	return loadErr
}

func (s *agentCredentialStore) clear() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	var errs []error
	if err := s.loadRevocationStateLocked(); err != nil {
		errs = append(errs, err)
	}
	if s.revoked == nil {
		s.revoked = make(map[string]struct{})
	}
	if s.tombstones == nil {
		s.tombstones = make(map[string]agentCredentialTombstone)
	}
	s.publishRevocations(true)
	defer s.publishRevocations(false)
	for agentID := range s.plaintext {
		s.revoked[agentID] = struct{}{}
	}
	s.plaintext = make(map[string]string)
	s.revision.Add(1)
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		if len(errs) > 0 {
			return fmt.Errorf("clear agent credentials: %w", errors.Join(errs...))
		}
		return nil
	}
	if err != nil {
		errs = append(errs, err)
		return fmt.Errorf("clear agent credentials: %w", errors.Join(errs...))
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) == ".revoked" {
			continue
		}
		path := filepath.Join(s.dir, entry.Name())
		agentID := ""
		tokenHash := ""
		if rec, exists, readErr := readAgentCredentialRecord(path); readErr == nil && exists && rec.AgentID != "" {
			agentID = rec.AgentID
			tokenHash = rec.TokenHash
			s.revoked[agentID] = struct{}{}
		}
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
			if agentID != "" {
				if tombErr := s.writeTombstoneLocked(agentID, tokenHash); tombErr != nil {
					errs = append(errs, tombErr)
				}
			}
			errs = append(errs, removeErr)
		}
	}
	if cleanupErr := s.cleanupTombstonesLocked(); cleanupErr != nil {
		errs = append(errs, cleanupErr)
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

func (s *Server) agentCredentialRevision() uint64 {
	if s == nil {
		return 0
	}
	s.agentCredentialMu.Lock()
	store := s.agentCredentials
	s.agentCredentialMu.Unlock()
	return store.currentRevision()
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
	return s.agentIDForCredentialHash(agentCredentialHash(credential))
}

func (s *Server) agentIDForCredentialHash(hash string) (string, bool) {
	if hash == "" {
		return "", false
	}
	agentID, ok := s.credentialStore().authenticateHash(hash)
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
