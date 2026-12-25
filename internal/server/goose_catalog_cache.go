package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

type gooseFingerprints map[string]string

// Each alias can override its environment, including GOOSE_PATH_ROOT.
func gooseCatalogFingerprint(entries map[string]any) gooseFingerprints {
	result := make(gooseFingerprints)
	for id, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if fingerprint := gooseEntryFingerprint(id, entry); fingerprint != "" {
			result[id] = fingerprint
		}
	}
	return result
}

func (current gooseFingerprints) staleIDs(previous gooseFingerprints) []string {
	var ids []string
	for id, identity := range current {
		if previous[id] != identity {
			ids = append(ids, id)
		}
	}
	return ids
}

// Read only file metadata, never configuration or credential contents.
func gooseEntryFingerprint(id string, entry map[string]any) string {
	if entry == nil || !providers.UsesGooseConfig(id, entry) {
		return ""
	}
	env, _ := entry["env"].(map[string]any)
	getenv := func(key string) string {
		if value, ok := env[key].(string); ok {
			return value
		}
		return os.Getenv(key)
	}
	directory := gooseConfigDirectory(getenv)
	files := []string{filepath.Join(directory, "config.yaml"), filepath.Join(directory, "secrets.yaml")}
	customDir := filepath.Join(directory, "custom_providers")
	custom, _ := os.ReadDir(customDir)
	for _, file := range custom {
		if strings.HasSuffix(file.Name(), ".json") {
			files = append(files, filepath.Join(customDir, file.Name()))
		}
	}
	var metadata []any
	for _, file := range files {
		var identity any
		if info, err := os.Stat(file); err == nil && info.Mode().IsRegular() {
			identity = []any{info.Size(), info.ModTime().UnixNano(), gooseFileChangeIdentity(file, info)}
		}
		metadata = append(metadata, []any{file, identity})
	}
	encoded, _ := json.Marshal(metadata)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// invalidateChangedGooseCatalogs also guards the model/mode reads used directly by Agent controls.
func (s *Server) invalidateChangedGooseCatalogs() gooseFingerprints {
	if s.store == nil {
		return nil
	}
	cfg := s.store.LoadDaemonConfig()
	current := gooseCatalogFingerprint(providersFromConfig(cfg))
	s.providerCatalogMu.Lock()
	stale := false
	for _, catalog := range s.providerCatalogs {
		if catalog != nil && !maps.Equal(catalog.gooseFingerprint, current) {
			for _, entry := range catalog.entries {
				id, _ := entry["provider"].(string)
				if current[id] != catalog.gooseFingerprint[id] {
					stale = true
					break
				}
			}
		}
		if stale {
			break
		}
	}
	s.providerCatalogMu.Unlock()
	if !stale {
		return current
	}
	configIdentity := providerCatalogConfigHash(cfg, s.piCommand)
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed {
		s.providerCatalogMu.Unlock()
		return current
	}
	for _, catalog := range s.providerCatalogs {
		if catalog != nil && catalog.baseConfigIdentity != "" && catalog.baseConfigIdentity != configIdentity {
			s.providerCatalogMu.Unlock()
			s.invalidateProviderCatalogs()
			return current
		}
	}
	s.dropStaleGooseCatalogEntriesLocked(current, configIdentity)
	s.providerCatalogMu.Unlock()
	return current
}

func gooseConfigDirectory(getenv func(string) string) string {
	if root := getenv("GOOSE_PATH_ROOT"); filepath.IsAbs(root) {
		return filepath.Join(root, "config")
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		roaming := getenv("APPDATA")
		if roaming == "" {
			if profile := getenv("USERPROFILE"); profile != "" {
				home = profile
			}
			roaming = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(roaming, "Block", "goose", "config")
	}
	configHome := getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(configHome) {
		if value := getenv("HOME"); value != "" {
			home = value
		}
		configHome = filepath.Join(home, ".config")
	}
	return filepath.Join(configHome, "goose")
}
