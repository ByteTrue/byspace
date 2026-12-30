package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/execres"
	"github.com/ByteTrue/byspace/internal/home"
)

// Version 1 could persist generic ACP defaults as discovered mode inventories.
// Version 3 persists each cached mode's explicit unattended decision in a private
// encoding; older caches are discarded rather than reloaded without that guard.
// Version 4 tracks Goose file metadata independently for each configured alias.
const providerCatalogCacheVersion = 4

// providerCatalogCacheMode is the internal cache representation of a mode. The
// public ModeDefinition omits UnattendedExplicit from JSON so it stays off the
// wire; here a required pointer distinguishes an explicit false observation from
// a cache entry whose decision is unknown and must not be trusted.
type providerCatalogCacheMode struct {
	ID                 string `json:"id"`
	Label              string `json:"label"`
	Description        string `json:"description,omitempty"`
	Icon               string `json:"icon,omitempty"`
	ColorTier          string `json:"colorTier,omitempty"`
	PermissionTier     string `json:"permissionTier,omitempty"`
	IsUnattended       bool   `json:"isUnattended,omitempty"`
	UnattendedExplicit *bool  `json:"unattendedExplicit"`
}

type providerCatalogCacheEntry struct {
	Entries               []map[string]any  `json:"entries"`
	Hash                  string            `json:"hash"`
	FetchedAt             map[string]string `json:"fetchedAt,omitempty"`
	GeneratedAt           string            `json:"generatedAt"`
	Compact               map[string]any    `json:"compact,omitempty"`
	MetadataModeProviders map[string]bool   `json:"metadataModeProviders,omitempty"`
	GooseFingerprint      gooseFingerprints `json:"gooseFingerprint,omitempty"`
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
		spec, _, resolveErr := providers.ProviderSpecForLaunch(id, entry)
		if id != "claude" && resolveErr == nil && spec.Protocol == "claude-stream" && entry["enabled"] != false {
			pickers[id] = providers.ClaudeCatalogSettings(entry)
		}
	}
	runtimeIdentity := make(map[string]string, len(entries))
	for _, spec := range providers.BuiltinProviders() {
		if _, configured := entries[spec.ID]; configured {
			continue
		}
		runtimeIdentity[spec.ID] = providerLaunchIdentity(providerCatalogLaunch(spec.ID, nil, piCommandOverride))
	}
	for id, raw := range entries {
		config, _ := raw.(map[string]any)
		if config["enabled"] != false {
			runtimeIdentity[id] = providerLaunchIdentity(providerCatalogLaunch(id, config, piCommandOverride))
		}
	}
	encoded, _ := json.Marshal([]any{entries, pickers, runtimeIdentity})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func providerCatalogLaunch(id string, config map[string]any, piCommandOverride string) providers.LaunchConfig {
	return providers.LaunchConfig{Provider: id, ProviderConfig: config, PiCommand: piCommandOverride, Env: providers.ProviderEnvironment(os.Environ(), config)}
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
		if _, statErr := os.Stat(command); statErr != nil {
			return "missing:" + command
		}
		resolved = command
	}
	return providerBinaryFileIdentity(resolved)
}

func providerBinaryFileIdentity(path string) string {
	return execres.FileIdentity(path)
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
	snapshot, err := decodeProviderCatalogCacheSnapshot(data)
	if err != nil || snapshot.Version != providerCatalogCacheVersion {
		return
	}
	cfg := s.store.LoadDaemonConfig()
	configHash := providerCatalogConfigHash(cfg, s.piCommand)
	if snapshot.ConfigHash != configHash {
		return
	}
	gooseFingerprint := gooseCatalogFingerprint(providersFromConfig(cfg))
	var fallback *providerCatalog
	var declared []string
	if len(s.providerCredentials) > 0 {
		fallback = s.buildCatalog(cfg, nil)
		for id := range s.providerCredentials {
			declared = append(declared, id)
		}
	}
	loaded := make(map[string]providerCatalogCacheEntry, len(snapshot.Catalogs))
	for key, entry := range snapshot.Catalogs {
		entries, err := decodeProviderCatalogCacheEntries(entry.Entries)
		if err != nil {
			// A malformed, unknown, or legacy-encoded mode cannot be allowed to
			// reload without its explicit unattended decision: fail closed.
			return
		}
		if !maps.Equal(entry.GooseFingerprint, gooseFingerprint) {
			filtered, metadata, valid := gooseFingerprint.filter(entries, entry.MetadataModeProviders, entry.GooseFingerprint)
			if len(filtered) != len(entries) {
				if len(filtered) == 0 {
					continue
				}
				refreshed := providerCatalogFromEntries(filtered, entry.GeneratedAt, metadata)
				entry.Hash = refreshed.hash
				entry.FetchedAt = refreshed.fetchedAt
				entry.Compact = refreshed.compact
				entry.MetadataModeProviders = refreshed.metadataModeProviders
				entries = filtered
			}
			entry.GooseFingerprint = valid
		}
		if fallback != nil {
			entries = slices.DeleteFunc(entries, func(e map[string]any) bool {
				id, _ := e["provider"].(string)
				_, ok := s.providerCredentials[id]
				return ok
			})
			clean := providerCatalogFromEntries(entries, entry.GeneratedAt, entry.MetadataModeProviders)
			refreshed := mergeProviderCatalogEntries(clean, fallback, declared)
			entry.Hash, entry.FetchedAt, entry.Compact = refreshed.hash, refreshed.fetchedAt, refreshed.compact
			entry.MetadataModeProviders = refreshed.metadataModeProviders
			entries = refreshed.entries
		}
		entry.Entries = entries
		loaded[key] = entry
	}

	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	if floor != s.providerCatalogFloor {
		return
	}
	if s.providerCatalogs == nil {
		s.providerCatalogs = make(map[string]*providerCatalog)
	}
	for key, entry := range loaded {
		if s.providerCatalogs[key] != nil {
			continue
		}
		s.providerCatalogs[key] = &providerCatalog{
			entries: entry.Entries, hash: entry.Hash, fetchedAt: entry.FetchedAt,
			generatedAt: entry.GeneratedAt, compact: entry.Compact, gooseFingerprint: entry.GooseFingerprint,
			baseConfigIdentity:    configHash,
			metadataModeProviders: cloneMetadataModeProviders(entry.MetadataModeProviders),
		}
		if s.providerCatalogDiscovered == nil {
			s.providerCatalogDiscovered = make(map[string]bool)
		}
		s.providerCatalogDiscovered[key] = true
	}
}

func decodeProviderCatalogCacheSnapshot(data []byte) (providerCatalogCacheSnapshot, error) {
	var snapshot providerCatalogCacheSnapshot
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&snapshot); err != nil {
		return providerCatalogCacheSnapshot{}, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected trailing cache data")
		}
		return providerCatalogCacheSnapshot{}, err
	}
	return snapshot, nil
}

func decodeProviderCatalogCacheEntries(entries []map[string]any) ([]map[string]any, error) {
	decoded := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		clone := make(map[string]any, len(entry))
		for key, value := range entry {
			clone[key] = value
		}
		raw, hasModes := entry["modes"]
		if hasModes {
			if raw == nil {
				return nil, fmt.Errorf("provider catalog cache: modes is null")
			}
			modes, err := decodeProviderCatalogCacheModes(raw)
			if err != nil {
				return nil, err
			}
			clone["modes"] = modes
		}
		decoded = append(decoded, clone)
	}
	return decoded, nil
}

func decodeProviderCatalogCacheModes(raw any) ([]providers.ModeDefinition, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	var cached []providerCatalogCacheMode
	if err := decoder.Decode(&cached); err != nil {
		return nil, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected trailing mode data")
		}
		return nil, err
	}
	modes := make([]providers.ModeDefinition, 0, len(cached))
	for _, mode := range cached {
		if mode.ID == "" {
			return nil, fmt.Errorf("provider catalog cache: mode is missing id")
		}
		if mode.UnattendedExplicit == nil {
			return nil, fmt.Errorf("provider catalog cache: mode %q is missing unattendedExplicit", mode.ID)
		}
		modes = append(modes, providers.ModeDefinition{
			ID: mode.ID, Label: mode.Label, Description: mode.Description,
			Icon: mode.Icon, ColorTier: mode.ColorTier, PermissionTier: mode.PermissionTier,
			IsUnattended: mode.IsUnattended, UnattendedExplicit: *mode.UnattendedExplicit,
		})
	}
	return modes, nil
}

func encodeProviderCatalogCacheEntries(entries []map[string]any) ([]map[string]any, error) {
	encoded := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		clone := make(map[string]any, len(entry))
		for key, value := range entry {
			clone[key] = value
		}
		if raw, ok := entry["modes"]; ok {
			modes, known, err := catalogModesForCacheEncoding(raw)
			if err != nil {
				return nil, err
			}
			if !known {
				// Unknown modes must not be serialized as JSON null or as an
				// explicit empty inventory; omitting the key reloads as unknown.
				delete(clone, "modes")
			} else {
				cached := make([]providerCatalogCacheMode, 0, len(modes))
				for _, mode := range modes {
					explicit := mode.UnattendedExplicit
					cached = append(cached, providerCatalogCacheMode{
						ID: mode.ID, Label: mode.Label, Description: mode.Description,
						Icon: mode.Icon, ColorTier: mode.ColorTier, PermissionTier: mode.PermissionTier,
						IsUnattended: mode.IsUnattended, UnattendedExplicit: &explicit,
					})
				}
				clone["modes"] = cached
			}
		}
		encoded = append(encoded, clone)
	}
	return encoded, nil
}

func catalogModesForCacheEncoding(raw any) ([]providers.ModeDefinition, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	if typed, ok := raw.([]providers.ModeDefinition); ok {
		if typed == nil {
			return nil, false, nil
		}
		return append([]providers.ModeDefinition{}, typed...), true, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, false, err
	}
	var modes []providers.ModeDefinition
	if err := json.Unmarshal(data, &modes); err != nil {
		return nil, false, err
	}
	if modes == nil {
		return nil, false, nil
	}
	return modes, true, nil
}

// providerCatalogCacheDataLocked encodes the cache snapshot without touching the
// filesystem or the store. The caller holds providerCatalogMu; the returned bytes
// are written after the lock is released, serialized by catalogCacheWriteMu.
func (s *Server) providerCatalogCacheDataLocked(configHash string) ([]byte, bool) {
	if s.providerCatalogCacheClosed {
		return nil, false
	}
	snapshot := providerCatalogCacheSnapshot{
		Version:    providerCatalogCacheVersion,
		ConfigHash: configHash,
		Catalogs:   make(map[string]providerCatalogCacheEntry, len(s.providerCatalogs)),
	}
	for key, catalog := range s.providerCatalogs {
		if catalog == nil || !s.providerCatalogDiscovered[key] {
			continue
		}
		// A private setting can change independently of the saved command.
		// Never restore a declared provider's observations across generations.
		if len(s.providerCredentials) > 0 {
			filtered := slices.DeleteFunc(slices.Clone(catalog.entries), func(entry map[string]any) bool {
				id, _ := entry["provider"].(string)
				_, declared := s.providerCredentials[id]
				return declared
			})
			if len(filtered) != len(catalog.entries) {
				clean := providerCatalogFromEntries(filtered, catalog.generatedAt, cloneMetadataModeProviders(catalog.metadataModeProviders))
				clean.gooseFingerprint = catalog.gooseFingerprint
				catalog = clean
			}
		}
		entries, err := encodeProviderCatalogCacheEntries(catalog.entries)
		if err != nil {
			log.Printf("provider catalog cache: encode %q: %v", key, err)
			return nil, false
		}
		snapshot.Catalogs[key] = providerCatalogCacheEntry{
			Entries: entries, Hash: catalog.hash, FetchedAt: catalog.fetchedAt,
			GeneratedAt: catalog.generatedAt, Compact: catalog.compact,
			MetadataModeProviders: cloneMetadataModeProviders(catalog.metadataModeProviders),
			GooseFingerprint:      catalog.gooseFingerprint,
		}
	}
	data, err := json.Marshal(snapshot)
	if err != nil {
		log.Printf("provider catalog cache: marshal: %v", err)
		return nil, false
	}
	return data, true
}

// writeProviderCatalogCache writes one encoded cache snapshot. Callers serialize
// writes with catalogCacheWriteMu, not providerCatalogMu, so readers never wait
// for disk I/O and an older snapshot cannot overwrite a newer one.
func (s *Server) writeProviderCatalogCache(data []byte) {
	if err := home.WriteAtomic(providerCatalogCachePath(s.homeDir), data, 0o600); err != nil {
		log.Printf("provider catalog cache: write: %v", err)
	}
}

// closeProviderCatalogCache drains an in-flight write and rejects late background probe commits.
func (s *Server) closeProviderCatalogCache() {
	if s.providerCatalogSchedule != nil {
		s.providerCatalogSchedule.stop()
	}
	s.catalogCacheWriteMu.Lock()
	defer s.catalogCacheWriteMu.Unlock()
	s.providerCatalogPublishMu.Lock()
	defer s.providerCatalogPublishMu.Unlock()
	s.providerCatalogMu.Lock()
	defer s.providerCatalogMu.Unlock()
	s.providerCatalogCacheClosed = true
	if s.providerCatalogInvalidated != nil {
		close(s.providerCatalogInvalidated)
		s.providerCatalogInvalidated = nil
	}
}

func (s *Server) clearProviderCatalogCache() {
	if err := os.Remove(providerCatalogCachePath(s.homeDir)); err != nil && !os.IsNotExist(err) {
		log.Printf("provider catalog cache: remove: %v", err)
	}
}
