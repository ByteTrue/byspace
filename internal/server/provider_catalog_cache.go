package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/home"
)

const providerCatalogCacheVersion = 1

type providerCatalogCacheEntry struct {
	Entries     []map[string]any  `json:"entries"`
	Hash        string            `json:"hash"`
	FetchedAt   map[string]string `json:"fetchedAt,omitempty"`
	GeneratedAt string            `json:"generatedAt"`
	Compact     map[string]any    `json:"compact,omitempty"`
}

type providerCatalogCacheSnapshot struct {
	Version    int                                  `json:"version"`
	ConfigHash string                               `json:"configHash"`
	Catalogs   map[string]providerCatalogCacheEntry `json:"catalogs"`
}

func providerCatalogCachePath(homeDir string) string {
	return filepath.Join(homeDir, "provider-catalog.json")
}

func providerCatalogConfigHash(cfg map[string]any) string {
	// Claude's model picker lives outside daemon.json. Include only its digest so a local
	// settings.json edit invalidates a discovered catalog without copying credentials into cache.
	payload := struct {
		Providers      map[string]any `json:"providers"`
		ClaudeSettings string         `json:"claudeSettings"`
	}{
		Providers:      providersFromConfig(cfg),
		ClaudeSettings: providers.ClaudeSettingsFingerprint(),
	}
	encoded, _ := json.Marshal(payload)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func (s *Server) loadProviderCatalogCache() {
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheLoaded {
		s.providerCatalogMu.Unlock()
		return
	}
	s.providerCatalogCacheLoaded = true
	floor := s.providerCatalogFloor
	s.providerCatalogMu.Unlock()

	data, err := os.ReadFile(providerCatalogCachePath(s.homeDir))
	if err != nil {
		return
	}
	var snapshot providerCatalogCacheSnapshot
	if json.Unmarshal(data, &snapshot) != nil || snapshot.Version != providerCatalogCacheVersion {
		return
	}
	if snapshot.ConfigHash != providerCatalogConfigHash(s.store.LoadDaemonConfig()) {
		return
	}

	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if floor != s.providerCatalogFloor {
		return
	}
	if s.providerCatalogs == nil {
		s.providerCatalogs = make(map[string]*providerCatalog)
	}
	for key, entry := range snapshot.Catalogs {
		if s.providerCatalogs[key] != nil {
			continue
		}
		s.providerCatalogs[key] = &providerCatalog{
			entries: entry.Entries, hash: entry.Hash, fetchedAt: entry.FetchedAt,
			generatedAt: entry.GeneratedAt, compact: entry.Compact,
		}
		if s.providerCatalogDiscovered == nil {
			s.providerCatalogDiscovered = make(map[string]bool)
		}
		s.providerCatalogDiscovered[key] = true
	}
}

// persistProviderCatalogCacheLocked snapshots only probed commits, never the static fallback.
// The caller holds providerCatalogMu so concurrent probes cannot write an older snapshot last.
func (s *Server) persistProviderCatalogCacheLocked() {
	if s.providerCatalogCacheClosed {
		return
	}
	snapshot := providerCatalogCacheSnapshot{
		Version:    providerCatalogCacheVersion,
		ConfigHash: providerCatalogConfigHash(s.store.LoadDaemonConfig()),
		Catalogs:   make(map[string]providerCatalogCacheEntry, len(s.providerCatalogs)),
	}
	for key, catalog := range s.providerCatalogs {
		if catalog == nil || !s.providerCatalogDiscovered[key] {
			continue
		}
		snapshot.Catalogs[key] = providerCatalogCacheEntry{
			Entries: catalog.entries, Hash: catalog.hash, FetchedAt: catalog.fetchedAt,
			GeneratedAt: catalog.generatedAt, Compact: catalog.compact,
		}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		log.Printf("provider catalog cache: marshal: %v", err)
		return
	}
	if err := home.WriteAtomic(providerCatalogCachePath(s.homeDir), data, 0o600); err != nil {
		log.Printf("provider catalog cache: write: %v", err)
	}
}

// closeProviderCatalogCache drains an in-flight write and rejects late background probe commits.
func (s *Server) closeProviderCatalogCache() {
	s.providerCatalogMu.Lock()
	s.providerCatalogCacheClosed = true
	s.providerCatalogMu.Unlock()
}

func (s *Server) clearProviderCatalogCache() {
	if err := os.Remove(providerCatalogCachePath(s.homeDir)); err != nil && !os.IsNotExist(err) {
		log.Printf("provider catalog cache: remove: %v", err)
	}
}
