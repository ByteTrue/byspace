package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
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

func providerCatalogConfigHash(cfg map[string]any, piCommandOverride string) string {
	// Include the effective local pickers, not the entire Claude settings files. A
	// gateway may change its available models without any edit to daemon.json.
	entries := providersFromConfig(cfg)
	claude, _ := entries["claude"].(map[string]any)
	pickers := map[string]providers.ClaudePicker{}
	if claude["enabled"] != false {
		pickers["claude"] = providers.ClaudeCatalogSettings(claude)
	}
	for id, raw := range entries {
		entry, _ := raw.(map[string]any)
		if id != "claude" && entry["extends"] == "claude" && entry["enabled"] != false {
			pickers[id] = providers.ClaudeCatalogSettings(entry)
		}
	}
	runtimeIdentity := make(map[string]string, len(providers.BuiltinProviders)+len(entries))
	for _, spec := range providers.BuiltinProviders {
		config, _ := entries[spec.ID].(map[string]any)
		if config["enabled"] != false {
			runtimeIdentity[spec.ID] = providerLaunchIdentity(providerCatalogLaunch(spec.ID, config, piCommandOverride))
		}
	}
	for id, raw := range entries {
		config, _ := raw.(map[string]any)
		if config["enabled"] != false {
			runtimeIdentity[id] = providerLaunchIdentity(providerCatalogLaunch(id, config, piCommandOverride))
		}
	}
	encoded, _ := json.Marshal([]any{entries, pickers, runtimeIdentity, gooseCatalogFingerprint(entries)})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func providerCatalogLaunch(id string, config map[string]any, piCommandOverride string) providers.LaunchConfig {
	launch := providers.LaunchConfig{Provider: id, ProviderConfig: config, Env: providers.ProviderEnvironment(os.Environ(), config)}
	if id == "pi" && providers.ResolveProviderSpecWithConfig(id, config).Protocol == "pi-rpc" {
		launch.CommandOverride = piCommandOverride
	}
	return launch
}

func providerCatalogRuntimeCommand(id string, config map[string]any, piCommandOverride string) string {
	launch := providerCatalogLaunch(id, config, piCommandOverride)
	spec, command, _, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return ""
	}
	if spec.Protocol == "opencode-http" {
		command = strings.TrimSuffix(command, " acp")
	}
	return command
}

func providerLaunchIdentity(launch providers.LaunchConfig) string {
	spec, command, argv, err := providers.ProviderCommandForLaunch(launch)
	if err != nil {
		return "invalid:" + err.Error()
	}
	env := launch.Env
	if env == nil {
		env = providers.ProviderEnvironment(os.Environ(), launch.ProviderConfig)
	}
	environment := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		environment[key] = value
	}
	encoded, _ := json.Marshal([]any{launch.Provider, spec.Protocol, command, argv, launch.ProviderConfig, environment, providerBinaryIdentityEnv(command, env)})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func providerBinaryIdentity(command string) string {
	return providerBinaryIdentityEnv(command, nil)
}

func providerBinaryIdentityEnv(command string, env []string) string {
	if command == "" {
		return ""
	}
	if !strings.ContainsAny(command, `/\`) {
		// Launch may skip an unusable earlier candidate. Fingerprint every candidate
		// rather than running version probes while the catalog lock is held.
		candidates := execres.EnumerateEnv(command, env)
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
	resolved := execres.LookupEnv(command, env)
	if resolved == "" {
		return "missing:" + command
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
