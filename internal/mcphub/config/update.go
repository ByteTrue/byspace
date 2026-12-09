package config

import (
	"encoding/json"
	"fmt"
	"sync"

	byspacehome "github.com/ByteTrue/byspace/internal/home"
)

// updateMu serializes this process's read-modify-write cycles, so two saves from the settings
// page can't interleave and drop one another's change.
var updateMu sync.Mutex

// Update applies change to the home's Hub configuration and writes the result: atomically, by a
// temp file and rename, so a serve process rereading the file never sees half of it, and readable
// only by its owner, because it holds vendor credentials. An absent file starts from the
// defaults. A file Load can't parse is an error and is left as it is, never overwritten.
func Update(home string, change func(*Config) error) (*Config, error) {
	updateMu.Lock()
	defer updateMu.Unlock()
	cfg, err := Load(home)
	if err != nil {
		return nil, err
	}
	if err := change(cfg); err != nil {
		return nil, failed(FailureRejected, err)
	}
	cfg.Version = currentVersion
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	// Decode what is about to be written, so a change Load would refuse never reaches the disk.
	saved, err := decode(data)
	if err != nil {
		return nil, failed(FailureRejected, err)
	}
	if err := byspacehome.WriteAtomic(Path(home), append(data, '\n'), 0o600); err != nil {
		return nil, failed(FailureWrite, fmt.Errorf("write MCP Hub config %s: %w", Path(home), err))
	}
	return saved, nil
}
