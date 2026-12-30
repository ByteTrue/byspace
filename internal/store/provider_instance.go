package store

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var instanceID = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
var instanceToken = regexp.MustCompile(`^[A-Z2-7]{26}$`)
var errInstance = errors.New("provider instance is unavailable or has changed")

// ProviderInstance is a lease on one configuration generation, never a CLI home.
// Keep it across deferred work. Reopening by ID would target a replacement.
type ProviderInstance struct {
	store                *ConfigStore
	id, generation, base string
}

func (p ProviderInstance) Generation() string { return p.generation }
func (p ProviderInstance) Base() string       { return p.base }

func (s *ConfigStore) withInstanceConfig(run func(map[string]any) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockDaemonConfig(s.homeDir)
	if err != nil {
		return err
	}
	defer unlock()
	disk, err := s.readDaemonConfigDisk()
	if err != nil {
		return err
	}
	return run(disk)
}

func instanceBase(config map[string]any, id string) string {
	if id == "codex" {
		return "codex"
	}
	entries, _ := config["providers"].(map[string]any)
	entry, _ := entries[id].(map[string]any)
	base, _ := entry["extends"].(string)
	if !instanceID.MatchString(base) {
		return ""
	}
	return base
}

func (s *ConfigStore) ProviderInstance(id string) (ProviderInstance, error) {
	return s.providerInstance(id, nil)
}
func (s *ConfigStore) providerInstance(id string, guard func(map[string]any) bool) (ProviderInstance, error) {
	if !instanceID.MatchString(id) {
		return ProviderInstance{}, errInstance
	}
	var result ProviderInstance
	err := s.withInstanceConfig(func(disk map[string]any) error {
		base := instanceBase(daemonConfigFromDisk(disk), id)
		if guard != nil && !guard(disk) {
			return errInstance
		}
		if base == "" {
			return errInstance
		}
		owners, ok := disk["providerOwners"].(map[string]any)
		if !ok {
			if _, present := disk["providerOwners"]; present {
				return errInstance
			}
			owners = map[string]any{}
			disk["providerOwners"] = owners
		}
		if raw, found := owners[id]; found {
			owner, _ := raw.(map[string]any)
			if owner["base"] != base {
				return errInstance
			}
			if _, err := s.ownedDirectory(id, owner); err != nil {
				return err
			}
			result = ProviderInstance{s, id, owner["generation"].(string), base}
			return nil
		}
		root := filepath.Join(s.homeDir, "provider-instances")
		if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if !plainDirectory(root) {
			return errInstance
		}
		generation, proof := rand.Text(), rand.Text()
		dir := filepath.Join(root, id+"-"+generation)
		if err := os.Mkdir(dir, 0700); err != nil {
			return err
		}
		identity := instanceDirectoryIdentity(dir)
		if identity == "" {
			_ = os.Remove(dir)
			return errInstance
		}
		marker := filepath.Join(dir, ".owner")
		file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			_ = os.Remove(dir)
			return err
		}
		_, writeErr := file.WriteString(proof)
		if err := errors.Join(writeErr, file.Close()); err != nil {
			_ = os.Remove(marker)
			_ = os.Remove(dir)
			return err
		}
		owner := map[string]any{"identity": identity, "generation": generation, "base": base, "proof": proof, "home": s.homeDir, "id": id}
		owners[id] = owner
		if err := s.writeDaemonConfigDisk(disk); err != nil {
			s.retireDirectory(id, owner)
			return err
		}
		result = ProviderInstance{s, id, generation, base}
		return nil
	})
	return result, err
}

func instanceDirectoryIdentity(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ""
	}
	identity, err := directoryIdentity(path, info)
	if err != nil {
		return ""
	}
	return identity
}

func plainDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func (s *ConfigStore) ownedDirectory(id string, owner map[string]any) (string, error) {
	generation, _ := owner["generation"].(string)
	proof, _ := owner["proof"].(string)
	if owner["home"] != s.homeDir || owner["id"] != id || !instanceID.MatchString(id) || !instanceToken.MatchString(generation) || !instanceToken.MatchString(proof) {
		return "", errInstance
	}
	root := filepath.Join(s.homeDir, "provider-instances")
	dir := filepath.Join(root, id+"-"+generation)
	identity, _ := owner["identity"].(string)
	if identity == "" || !plainDirectory(root) || instanceDirectoryIdentity(dir) != identity {
		return "", errInstance
	}
	marker := filepath.Join(dir, ".owner")
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(proof)) {
		return "", errInstance
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != proof {
		return "", errInstance
	}
	return dir, nil
}

// WithDirectory holds the home configuration lock until use returns. Do not
// reenter the store, retain the path, or launch a process from the callback.
func (p ProviderInstance) WithDirectory(use func(string) error) error {
	if p.store == nil {
		return errInstance
	}
	return p.store.withInstanceConfig(func(disk map[string]any) error {
		owners, _ := disk["providerOwners"].(map[string]any)
		owner, _ := owners[p.id].(map[string]any)
		if owner["generation"] != p.generation || owner["base"] != p.base || owner["base"] != instanceBase(daemonConfigFromDisk(disk), p.id) {
			return errInstance
		}
		dir, err := p.store.ownedDirectory(p.id, owner)
		if err != nil {
			return err
		}
		return use(dir)
	})
}

// The ledger, not physical cleanup, revokes access. Never recurse into unknown
// files or histories. Interrupted cleanup leaves an unreachable generation.
func (s *ConfigStore) retireDirectory(id string, owner map[string]any, configurations ...any) {
	dir, err := s.ownedDirectory(id, owner)
	if err != nil {
		return
	}
	for _, config := range configurations {
		if referencesDirectory(config, dir) {
			return
		}
	}
	// Only a valid record tied to this exact owner can be erased.
	if generation, _ := owner["generation"].(string); generation != "" {
		retireCredential(dir, generation)
		if owner["base"] == "codex" {
			if r, err := readCodex(dir, generation); err == nil && r.Revision != "empty" {
				_ = os.Remove(filepath.Join(dir, ".codex-setup"))
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".owner" {
		return
	}
	if os.Remove(filepath.Join(dir, ".owner")) == nil {
		_ = os.Remove(dir)
	}
}

// An explicit path in a command, environment or options makes the directory
// ambiguous even if BySpace originally created it. Never stat arbitrary input.
func referencesDirectory(value any, dir string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(strings.ToLower(filepath.ToSlash(v)), strings.ToLower(filepath.ToSlash(dir))) || strings.EqualFold(filepath.Clean(v), dir)
	case []any:
		for _, item := range v {
			if referencesDirectory(item, dir) {
				return true
			}
		}
	case []string:
		for _, item := range v {
			if referencesDirectory(item, dir) {
				return true
			}
		}
	case map[string]any:
		for _, item := range v {
			if referencesDirectory(item, dir) {
				return true
			}
		}
	}
	return false
}
