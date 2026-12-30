package store

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
)

// The setup and its optional key are one private atomic record. Neither
// config.json nor the Codex home contains a copy of the key.
type CodexSetup struct {
	CredentialPresence
	Mode      string            `json:"mode"`
	Path      string            `json:"path"`
	Share     bool              `json:"share"`
	Source    string            `json:"source"`
	BaseURL   string            `json:"baseUrl"`
	Variables map[string]string `json:"variables"`
}

type codexRecord struct {
	CodexSetup
	Key   string
	Links map[string]string `json:"links,omitempty"`
}

func readCodex(dir, generation string) (codexRecord, error) {
	empty := codexRecord{CodexSetup: CodexSetup{CredentialPresence: CredentialPresence{Generation: generation, Revision: "empty"}, Mode: "default", Source: "cli_login", Variables: map[string]string{}}}
	if dir == "" {
		return empty, nil
	}
	path := filepath.Join(dir, ".codex-setup")
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return empty, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 131072 {
		return codexRecord{}, errCredential
	}
	data, err := os.ReadFile(path)
	var r codexRecord
	if err != nil || json.Unmarshal(data, &r) != nil || r.Generation != generation || !instanceToken.MatchString(r.Revision) || r.Present != (r.Key != "") || (r.Present && !validCredential(r.Key)) {
		return codexRecord{}, errCredential
	}
	return r, nil
}

// A read before first use needs no directory. Bind that draft to the roster
// revision so removal and recreation invalidate it even before allocation.
func (s *ConfigStore) ReadCodexSetup(id string) (CodexSetup, string, error) {
	var out CodexSetup
	var home string
	err := s.withInstanceConfig(func(disk map[string]any) error {
		if !instanceID.MatchString(id) || instanceBase(daemonConfigFromDisk(disk), id) != "codex" {
			return errInstance
		}
		owners, ok := disk["providerOwners"].(map[string]any)
		if _, present := disk["providerOwners"]; present && !ok {
			return errInstance
		}
		raw, exists := owners[id]
		var dir string
		generation := "new-" + providerRevision(disk)
		if exists {
			owner, _ := raw.(map[string]any)
			if owner["base"] != "codex" {
				return errInstance
			}
			var err error
			dir, err = s.ownedDirectory(id, owner)
			if err != nil {
				return err
			}
			generation = owner["generation"].(string)
			home = filepath.Join(dir, "codex")
		}
		r, err := readCodex(dir, generation)
		out = r.CodexSetup
		return err
	})
	return out, home, err
}

func (s *ConfigStore) SaveCodexSetup(id string, next CodexSetup, value *string, clear bool, allowed func() bool) error {
	if allowed == nil || !allowed() || (value != nil && (!validCredential(*value) || clear || next.Source != "api_key")) {
		return errCredential
	}
	owner, err := s.providerInstance(id, func(disk map[string]any) bool {
		if !allowed() || instanceBase(daemonConfigFromDisk(disk), id) != "codex" {
			return false
		}
		owners, _ := disk["providerOwners"].(map[string]any)
		if raw, found := owners[id]; found {
			owner, _ := raw.(map[string]any)
			return next.Generation == owner["generation"]
		}
		return next.Generation == "new-"+providerRevision(disk) && next.Revision == "empty" && !next.Present
	})
	if err != nil || owner.Base() != "codex" {
		return errInstance
	}
	return owner.WithDirectory(func(dir string) error {
		r, err := readCodex(dir, owner.Generation())
		if err != nil {
			return err
		}
		if next.Revision == "empty" && !instanceToken.MatchString(next.Generation) {
			next.Generation = owner.Generation()
		}
		if r.CredentialPresence != next.CredentialPresence {
			return errCredentialChanged
		}
		if value != nil {
			r.Key = *value
		} else if clear {
			r.Key = ""
		}
		next.Revision = rand.Text()
		next.Present = r.Key != ""
		disable := r.Share && !next.Share
		previous := r.Links
		if disable {
			r.Links = nil
		}
		r.CodexSetup = next
		data, err := json.Marshal(r)
		if err != nil || len(data) > 131072 || !allowed() {
			return errCredential
		}
		commit := func() error {
			if !allowed() {
				return errCredential
			}
			return s.writeAtomic(filepath.Join(dir, ".codex-setup"), data, 0600)
		}
		if disable {
			return disableCodexSharing(dir, previous, commit)
		}
		return commit()
	})
}

// ApplyCodexSetup checks ownership again at the launch boundary. The private
// key is delivered only for API launches and never goes into provider config.
func (s *ConfigStore) ApplyCodexSetup(id string, expected CredentialPresence, apply func(string, string) error) error {
	p := ProviderInstance{s, id, expected.Generation, "codex"}
	return p.WithDirectory(func(dir string) error {
		r, err := readCodex(dir, p.Generation())
		if err != nil || r.CredentialPresence != expected {
			return errCredentialChanged
		}
		key := ""
		if r.Source == "api_key" {
			if !r.Present {
				return errCredential
			}
			key = r.Key
		}
		home := r.Path
		if r.Mode == "managed" {
			home = filepath.Join(dir, "codex")
			if err := os.Mkdir(home, 0700); err != nil && !os.IsExist(err) {
				return errInstance
			}
			if !plainDirectory(home) {
				return errInstance
			}
		}
		if r.Mode == "managed" && r.Share {
			if err := s.shareCodexFiles(dir, r); err != nil {
				return errInstance
			}
		}
		return apply(home, key)
	})
}
