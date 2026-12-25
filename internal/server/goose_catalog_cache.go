package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// gooseCatalogFingerprint reads only file metadata, never configuration or credential contents.
// Missing/inaccessible files leave discovery and its diagnostics to Goose itself.
func gooseCatalogFingerprint(entries map[string]any) string {
	entry, ok := entries["goose"].(map[string]any)
	if !ok {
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
func (s *Server) invalidateChangedGooseCatalogs() string {
	if s.store == nil {
		return ""
	}
	cfg := s.store.LoadDaemonConfig()
	fingerprint := gooseCatalogFingerprint(providersFromConfig(cfg))
	s.providerCatalogMu.Lock()
	stale := false
	needsFilter := false
	for _, catalog := range s.providerCatalogs {
		if catalog == nil || catalog.gooseFingerprint == fingerprint {
			continue
		}
		stale = true
		if providerCatalogHasProvider(catalog.entries, "goose") {
			needsFilter = true
			break
		}
	}
	s.providerCatalogMu.Unlock()
	if !stale || !needsFilter {
		return fingerprint
	}
	configIdentity := providerCatalogConfigHash(cfg, s.piCommand)
	s.providerCatalogMu.Lock()
	if s.providerCatalogCacheClosed {
		s.providerCatalogMu.Unlock()
		return fingerprint
	}
	selective := true
	for _, catalog := range s.providerCatalogs {
		if catalog != nil && catalog.baseConfigIdentity != "" && catalog.baseConfigIdentity != configIdentity {
			selective = false
			break
		}
	}
	if !selective {
		s.providerCatalogMu.Unlock()
		s.invalidateProviderCatalogs()
		return fingerprint
	}
	s.dropStaleGooseCatalogEntriesLocked(fingerprint, configIdentity)
	s.providerCatalogMu.Unlock()
	return fingerprint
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
