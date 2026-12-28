package store

import (
	"os"
	"sync"

	"github.com/ByteTrue/byspace/internal/home"
)

// Store manages the file-backed JSON stores under $BYSPACE_HOME. Its five responsibility domains
// live in embedded services: configuration, projects/workspaces, labels, Agents and schedules.
type Store struct {
	*ConfigStore
	*ProjectStore
	*LabelStore
	*AgentStore
	*ScheduleStore
	core *storeCore
}

type storeCore struct {
	// serverID prefixes path-derived project keys so two hosts' local projects never collide.
	serverID      string
	mu            sync.RWMutex
	homeDir       string
	inboxRevision uint64
	// writeFile is an optional test adapter; production uses atomic home writes.
	writeFile func(path string, data []byte, perm os.FileMode) error
	// labelRecoveryErr blocks workspace and label publication after an interrupted label commit
	// could not be recovered. Retrying a label operation or RecoverLabelCommit clears it once the
	// journal can be completed or repaired.
	labelRecoveryErr error
	// A delayed provider write can carry the parent it read before Detach.
	// Only snapshots held by this daemon can predate that durable update.
	detached map[string]chiefAdoption
}

type chiefAdoption struct {
	id         string
	adoptionID string
	reviewKey  *string
}

// New creates a Store rooted at homeDir.
func New(homeDir string) *Store {
	core := &storeCore{homeDir: homeDir}
	store := &Store{core: core}
	store.ConfigStore = &ConfigStore{storeCore: core, store: store}
	store.ProjectStore = &ProjectStore{storeCore: core, store: store}
	store.LabelStore = &LabelStore{storeCore: core, store: store, writeLabelFile: home.WriteAtomic}
	store.AgentStore = &AgentStore{storeCore: core, store: store}
	store.ScheduleStore = newScheduleStore(core, store)
	return store
}

// SetAtomicWriter installs a transaction writer for isolated persistence-failure tests.
// The store lock serializes installation with registry commits.
func (s *Store) SetAtomicWriter(write func(string, []byte, os.FileMode) error) {
	s.core.mu.Lock()
	defer s.core.mu.Unlock()
	s.core.writeFile = write
}

// ReadBackup holds the same read transaction as workspace and label queries.
// The reader copies file contents only. Compression and publication run after it returns.
func (s *Store) ReadBackup(read func() error) error {
	s.core.mu.RLock()
	defer s.core.mu.RUnlock()
	if s.core.labelRecoveryErr != nil {
		return s.core.labelRecoveryErr
	}
	return read()
}
