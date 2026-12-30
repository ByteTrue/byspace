package store

import "errors"

type providerGuard struct {
	revision string
	createID string
}

func providerRevision(disk map[string]any) string {
	if value, present := disk["providerRevision"]; present {
		revision, _ := value.(string)
		return revision
	}
	return "initial"
}

// LoadProviderEditConfig binds the editor revision to the same read as the
// configuration. The revision is opaque and never derived from private values.
func (s *ConfigStore) LoadProviderEditConfig() (map[string]any, string, error) {
	cfg, err := s.LoadDaemonConfigChecked()
	if err != nil {
		return nil, "", err
	}
	return cfg, providerRevision(cfg), nil
}

// SaveProviderEdit commits a previously validated provider patch. For a
// duplicate the caller also supplies the proposed destination ID.
func (s *ConfigStore) SaveProviderEdit(patch map[string]any, revision, createID string) error {
	_, err := s.saveDaemonConfig(patch, &providerGuard{revision, createID}, nil, nil)
	return err
}

func (g *providerGuard) check(disk, config map[string]any) error {
	if g.revision == "" || g.revision != providerRevision(disk) {
		return errors.New("provider settings changed")
	}
	entries, _ := config["providers"].(map[string]any)
	if _, exists := entries[g.createID]; g.createID != "" && exists {
		return errors.New("provider ID already in use")
	}
	return nil
}
