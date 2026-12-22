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
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/home"
)

// Agent MCP capability tokens authenticate local agent processes to
// /_internal/mcp/agents and bind the request to one agent identity. The
// registry persists only SHA-256 hashes; plaintext is kept in memory just long
// enough to hand it to the launching agent and is never written to disk.
const agentMCPTokensFilename = "agent-mcp-tokens.json"

var agentMCPTokenHashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type agentMCPTokenFileEntry struct {
	AgentID   string `json:"agentId"`
	TokenHash string `json:"tokenHash"`
	IssuedAt  string `json:"issuedAt,omitempty"`
}

type agentMCPTokenFile struct {
	Version int                      `json:"version"`
	Tokens  []agentMCPTokenFileEntry `json:"tokens"`
}

type agentMCPTokenRecord struct {
	AgentID  string
	Hash     string
	Token    string // in-memory only; empty after loading a hashed-only registry
	IssuedAt string
}

type agentMCPTokenStore struct {
	homeDir string
	mu      sync.Mutex
	byHash  map[string]*agentMCPTokenRecord
	byAgent map[string]*agentMCPTokenRecord
	now     func() time.Time
}

func newAgentMCPTokenStore(homeDir string) *agentMCPTokenStore {
	store := &agentMCPTokenStore{
		homeDir: homeDir,
		byHash:  make(map[string]*agentMCPTokenRecord),
		byAgent: make(map[string]*agentMCPTokenRecord),
		now:     time.Now,
	}
	store.load()
	return store
}

func (s *agentMCPTokenStore) path() string {
	return filepath.Join(s.homeDir, agentMCPTokensFilename)
}

func (s *agentMCPTokenStore) load() {
	raw, err := os.ReadFile(s.path())
	if err != nil {
		return
	}
	var file agentMCPTokenFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Version != 1 {
		return
	}
	for _, entry := range file.Tokens {
		agentID := strings.TrimSpace(entry.AgentID)
		if agentID == "" || !agentMCPTokenHashPattern.MatchString(entry.TokenHash) {
			continue
		}
		if _, duplicate := s.byHash[entry.TokenHash]; duplicate {
			continue
		}
		if _, duplicate := s.byAgent[agentID]; duplicate {
			continue
		}
		record := &agentMCPTokenRecord{
			AgentID: agentID, Hash: entry.TokenHash, IssuedAt: entry.IssuedAt,
		}
		s.byAgent[agentID] = record
		s.byHash[entry.TokenHash] = record
	}
}

func (s *agentMCPTokenStore) saveLocked() error {
	agents := make([]string, 0, len(s.byAgent))
	for agentID := range s.byAgent {
		agents = append(agents, agentID)
	}
	sort.Strings(agents)
	entries := make([]agentMCPTokenFileEntry, 0, len(agents))
	for _, agentID := range agents {
		record := s.byAgent[agentID]
		if record == nil {
			continue
		}
		entries = append(entries, agentMCPTokenFileEntry{
			AgentID: record.AgentID, TokenHash: record.Hash, IssuedAt: record.IssuedAt,
		})
	}
	raw, err := json.MarshalIndent(agentMCPTokenFile{Version: 1, Tokens: entries}, "", "  ")
	if err != nil {
		return err
	}
	return home.WriteAtomic(s.path(), append(raw, '\n'), 0o600)
}

func agentMCPTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *agentMCPTokenStore) issue(agentID string) (string, error) {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return "", errors.New("agent MCP token requires an agent ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing := s.byAgent[agentID]
	if existing != nil && existing.Token != "" {
		return existing.Token, nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate agent MCP token for %s: %w", agentID, err)
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	hash := agentMCPTokenHash(token)
	if _, collision := s.byHash[hash]; collision {
		return "", fmt.Errorf("generate agent MCP token for %s: hash collision", agentID)
	}
	previous := existing
	if previous != nil {
		delete(s.byHash, previous.Hash)
	}
	record := &agentMCPTokenRecord{
		AgentID: agentID, Hash: hash, Token: token,
		IssuedAt: s.now().UTC().Format(time.RFC3339Nano),
	}
	s.byAgent[agentID] = record
	s.byHash[hash] = record
	if err := s.saveLocked(); err != nil {
		delete(s.byAgent, agentID)
		delete(s.byHash, hash)
		if previous != nil {
			s.byAgent[agentID] = previous
			s.byHash[previous.Hash] = previous
		}
		return "", fmt.Errorf("persist agent MCP token for %s: %w", agentID, err)
	}
	return token, nil
}

func (s *agentMCPTokenStore) get(agentID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record := s.byAgent[agentID]; record != nil {
		return record.Token
	}
	return ""
}

// resolveByAgent reports whether an entry exists and returns its in-memory
// plaintext when this process issued it.
func (s *agentMCPTokenStore) resolveByAgent(agentID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.byAgent[agentID]
	if record == nil {
		return "", false
	}
	return record.Token, true
}

func (s *agentMCPTokenStore) resolve(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := agentMCPTokenHash(token)
	record := s.byHash[hash]
	if record == nil || record.AgentID == "" {
		return "", false
	}
	if record.Token != "" && subtle.ConstantTimeCompare([]byte(record.Token), []byte(token)) != 1 {
		return "", false
	}
	return record.AgentID, true
}

func (s *agentMCPTokenStore) revoke(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record := s.byAgent[agentID]
	if record == nil {
		return nil
	}
	delete(s.byAgent, agentID)
	delete(s.byHash, record.Hash)
	if len(s.byAgent) == 0 {
		if err := os.Remove(s.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("revoke agent MCP token for %s: %w", agentID, err)
		}
		return nil
	}
	if err := s.saveLocked(); err != nil {
		return fmt.Errorf("revoke agent MCP token for %s: %w", agentID, err)
	}
	return nil
}

func (s *agentMCPTokenStore) clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byAgent = make(map[string]*agentMCPTokenRecord)
	s.byHash = make(map[string]*agentMCPTokenRecord)
	if err := os.Remove(s.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear agent MCP tokens: %w", err)
	}
	return nil
}

func (s *Server) agentMCPTokenStore() *agentMCPTokenStore {
	s.agentMCPMu.Lock()
	defer s.agentMCPMu.Unlock()
	if s.agentMCPTokens == nil {
		s.agentMCPTokens = newAgentMCPTokenStore(s.homeDir)
	}
	return s.agentMCPTokens
}

func (s *Server) issueAgentMCPToken(agentID string) (string, error) {
	return s.agentMCPTokenStore().issue(agentID)
}

func (s *Server) revokeAgentMCPToken(agentID string) error {
	if strings.TrimSpace(agentID) == "" {
		return nil
	}
	return s.agentMCPTokenStore().revoke(agentID)
}

func (s *Server) revokeAgentMCPTokenQuietly(agentID string) {
	if err := s.revokeAgentMCPToken(agentID); err != nil {
		slog.Warn("could not revoke agent MCP capability token", "agentId", agentID, "error", err)
	}
}

func (s *Server) resolveAgentMCPToken(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	return s.agentMCPTokenStore().resolve(token)
}

func (s *Server) setAgentMCPLaunching(agentID string, launching bool) {
	if strings.TrimSpace(agentID) == "" {
		return
	}
	s.agentMCPMu.Lock()
	defer s.agentMCPMu.Unlock()
	if s.agentMCPLaunching == nil {
		s.agentMCPLaunching = make(map[string]bool)
	}
	if launching {
		s.agentMCPLaunching[agentID] = true
	} else {
		delete(s.agentMCPLaunching, agentID)
	}
}

// isAgentMCPCallerActive mirrors the reference active-agent boundary: the
// caller must be launching or loaded, and its durable record must not be
// archived. Closed, archived, deleted, and never-loaded records are rejected.
func (s *Server) isAgentMCPCallerActive(agentID string) bool {
	agentID = strings.TrimSpace(agentID)
	if agentID == "" {
		return false
	}
	s.mu.Lock()
	loaded := s.agents != nil && s.agents[agentID] != nil
	s.mu.Unlock()
	s.agentMCPMu.Lock()
	launching := s.agentMCPLaunching != nil && s.agentMCPLaunching[agentID]
	s.agentMCPMu.Unlock()
	if !loaded && !launching {
		return false
	}
	if s.store != nil {
		if record, err := s.store.GetAgent(agentID); err == nil && record != nil && record.ArchivedAt != nil {
			return false
		}
	}
	return true
}
