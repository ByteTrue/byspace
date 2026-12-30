package server

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

const nativeArchiveTimeout = 20 * time.Second

func (s *Server) nativeArchiveLaunchConfig(rec store.AgentRecord) (providers.LaunchConfig, error) {
	handle := nativeSessionHandle(rec)
	if handle == "" {
		return providers.LaunchConfig{}, nil
	}
	// A local-only archive needs no runnable provider or credential.
	selection, err := resolveCatalogProvider(rec.Provider, s.store.LoadDaemonConfig())
	if err != nil {
		return providers.LaunchConfig{}, err
	}
	return s.nativeArchiveLaunch(rec, handle, selection)
}

func (s *Server) nativeArchiveLaunch(rec store.AgentRecord, handle string, selection providers.ResolvedProvider) (providers.LaunchConfig, error) {
	driver, ok := providers.DriverForProtocol(selection.Spec().Protocol)
	if handle == "" || !ok || !driver.SupportsNativeArchive() {
		return providers.LaunchConfig{}, nil
	}
	// A restricted Pi session has no native archive operation. Never hand
	// its persisted identity to a newly configured native archive driver.
	if toolExecution(rec) != "" {
		return providers.LaunchConfig{}, errors.New("cannot change providers under an Agent tool policy")
	}
	if err := selection.CheckSelection(); err != nil {
		return providers.LaunchConfig{}, err
	}
	config := selection.Config()
	env, err := s.agentEnvForLaunch(rec, config)
	if err != nil {
		return providers.LaunchConfig{}, err
	}
	return providers.LaunchConfig{
		Provider: rec.Provider, ProviderConfig: config, Cwd: rec.Cwd,
		SessionHandle: handle, Env: env,
		ProviderOptions: providerOptionsOf(rec), HomeDir: s.homeDir,
	}, nil
}

// nativeArchiveEntry records which runtime/native session received the archive.
// Compensation must target that exact runtime and session; an agent ID may have
// been reused by a newer runtime or native session by the time it runs.
type nativeArchiveEntry struct {
	snapshot store.AgentRecord
	launch   *providers.LaunchConfig
	runtime  *managedAgent
	session  providers.ManagedSession
}

// archiveNativeRecord reports whether a provider-native archive was actually
// requested. Protocols without native archive support return a nil entry.
func (s *Server) archiveNativeRecord(ctx context.Context, rec store.AgentRecord, owner archiveOwner) (*nativeArchiveEntry, error) {
	mp, mpSession := owner.runtime, owner.session
	if mp != nil && mpSession != nil {
		if native, ok := mpSession.(interface {
			ArchiveNative(context.Context, bool) error
		}); ok {
			if err := native.ArchiveNative(ctx, true); err != nil {
				return nil, err
			}
			return &nativeArchiveEntry{snapshot: rec, runtime: mp, session: mpSession}, nil
		}
	}
	launch, err := s.nativeArchiveLaunchConfig(rec)
	if err != nil {
		return nil, err
	}
	applied, err := providers.ArchiveNativeSession(ctx, launch)
	if err != nil {
		return nil, err
	}
	if !applied {
		return nil, nil
	}
	return &nativeArchiveEntry{snapshot: rec, launch: &launch}, nil
}

func sameNativeSession(left, right providers.ManagedSession) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftType := reflect.TypeOf(left)
	if leftType != reflect.TypeOf(right) || !leftType.Comparable() {
		return false
	}
	return left == right
}

func (s *Server) restoreNativeRecord(ctx context.Context, entry nativeArchiveEntry) error {
	if entry.runtime != nil && entry.session != nil {
		s.mu.Lock()
		mp := s.agents[entry.snapshot.ID]
		var current providers.ManagedSession
		if mp != nil {
			current = mp.session
		}
		s.mu.Unlock()
		if mp == entry.runtime && sameNativeSession(current, entry.session) {
			if native, ok := current.(interface {
				ArchiveNative(context.Context, bool) error
			}); ok {
				return native.ArchiveNative(ctx, false)
			}
		}
	}
	// The original runtime is gone or replaced. Restore only the persisted handle
	// captured at archive time; never dispatch an unarchive to a new runtime merely
	// because it now owns the same agent ID.
	launch := entry.launch
	if launch == nil {
		cfg, err := s.nativeArchiveLaunchConfig(entry.snapshot)
		if err != nil {
			return err
		}
		launch = &cfg
	}
	_, err := providers.UnarchiveNativeSession(ctx, *launch)
	return err
}

// nativeArchiveBatch tracks completed native archives so a later local failure
// can restore only the native sessions whose local records stayed active.
type nativeArchiveBatch struct {
	s        *Server
	archived []nativeArchiveEntry
}

// restoreActive unarchives native sessions whose local records stayed active.
// Local archives that succeeded keep their native archive. If the store cannot
// be read, no entry can be classified as active: leave native state untouched
// and surface the error instead of unarchiving archived records blindly.
func (b *nativeArchiveBatch) restoreActive(ctx context.Context) error {
	entries := b.archived
	b.archived = nil
	if len(entries) == 0 {
		return nil
	}
	agents, err := b.s.store.ListAgents()
	if err != nil {
		return wrapAgentArchivePersistenceError(err)
	}
	byID := make(map[string]store.AgentRecord, len(agents))
	for _, rec := range agents {
		byID[rec.ID] = rec
	}
	// Compensation must finish after caller cancellation, but a stalled provider
	// must not hold Undo or archive retries open forever.
	restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), nativeArchiveTimeout)
	defer cancel()
	var restoreErr error
	for i := len(entries) - 1; i >= 0; i-- {
		rec, exists := byID[entries[i].snapshot.ID]
		if !exists || !sameSessionOwner(&rec, entries[i].snapshot) {
			continue
		}
		if err := b.s.restoreNativeRecord(restoreCtx, entries[i]); err != nil {
			restoreErr = errors.Join(restoreErr, err)
		}
	}
	return restoreErr
}
