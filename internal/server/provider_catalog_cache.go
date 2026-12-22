package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/home"
)

// Version 1 could persist generic ACP defaults as discovered mode inventories.
const providerCatalogCacheVersion = 2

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

func providerCatalogConfigHash(cfg map[string]any, piCommandOverride string) string {
	// Include the effective local pickers, not the entire Claude settings files. A
	// gateway may change its available models without any edit to daemon.json.
	entries := providersFromConfig(cfg)
	claude, _ := entries["claude"].(map[string]any)
	pickers := map[string]providers.ClaudePicker{"claude": providers.ClaudeCatalogSettings(claude)}
	for id, raw := range entries {
		entry, _ := raw.(map[string]any)
		if id != "claude" && entry["extends"] == "claude" {
			pickers[id] = providers.ClaudeCatalogSettings(entry)
		}
	}
	runtimeIdentity := make(map[string]string, len(providers.BuiltinProviders)+len(entries))
	for _, spec := range providers.BuiltinProviders {
		command := providerCatalogRuntimeCommand(spec.ID, nil, piCommandOverride)
		runtimeIdentity[spec.ID] = providerBinaryIdentity(command)
	}
	for id, raw := range entries {
		config, _ := raw.(map[string]any)
		command := providerCatalogRuntimeCommand(id, config, piCommandOverride)
		runtimeIdentity[id] = providerBinaryIdentity(command)
	}
	encoded, _ := json.Marshal([]any{entries, pickers, runtimeIdentity, gooseCatalogFingerprint(entries)})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func providerCatalogRuntimeCommand(id string, config map[string]any, piCommandOverride string) string {
	launch := providers.LaunchConfig{Provider: id, ProviderConfig: config}
	if id == "pi" {
		launch.CommandOverride = piCommandOverride
	}
	spec, command, _, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return ""
	}
	if spec.Protocol == "opencode-http" {
		command = strings.TrimSuffix(command, " acp")
	}
	return command
}

func providerBinaryIdentity(command string) string {
	if command == "" {
		return ""
	}
	if !strings.ContainsAny(command, `/\`) {
		// Launch may skip an unusable earlier candidate. Fingerprint every candidate
		// rather than running version probes while the catalog lock is held.
		candidates := execres.Enumerate(command)
		if len(candidates) > 0 {
			identities := make([]string, 0, len(candidates))
			for _, candidate := range candidates {
				// PATH=. can enumerate a bare filename; it is already resolved.
				identities = append(identities, providerBinaryFileIdentity(candidate))
			}
			encoded, _ := json.Marshal(identities)
			return string(encoded)
		}
	}
	resolved, err := exec.LookPath(command)
	if err != nil {
		if _, statErr := os.Stat(command); statErr == nil {
			resolved = command
		} else {
			return "missing:" + command
		}
	}
	return providerBinaryFileIdentity(resolved)
}

func providerBinaryFileIdentity(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "unstatable:" + path
	}
	return fmt.Sprintf("%s:%d:%d", path, info.Size(), info.ModTime().UnixNano())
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
	if snapshot.ConfigHash != providerCatalogConfigHash(s.store.LoadDaemonConfig(), s.piCommand) {
		return
	}

	gooseFingerprint := gooseCatalogFingerprint(providersFromConfig(s.store.LoadDaemonConfig()))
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
			generatedAt: entry.GeneratedAt, compact: entry.Compact, gooseFingerprint: gooseFingerprint,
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
		ConfigHash: providerCatalogConfigHash(s.store.LoadDaemonConfig(), s.piCommand),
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
	if s.providerCatalogSchedule != nil {
		s.providerCatalogSchedule.stop()
	}
	s.providerCatalogPublishMu.Lock()
	defer s.providerCatalogPublishMu.Unlock()
	s.providerCatalogMu.Lock()
	s.providerCatalogCacheClosed = true
	if s.providerCatalogInvalidated != nil {
		close(s.providerCatalogInvalidated)
		s.providerCatalogInvalidated = nil
	}
	s.providerCatalogMu.Unlock()
}

func (s *Server) clearProviderCatalogCache() {
	if err := os.Remove(providerCatalogCachePath(s.homeDir)); err != nil && !os.IsNotExist(err) {
		log.Printf("provider catalog cache: remove: %v", err)
	}
}
