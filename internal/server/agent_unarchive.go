package server

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func nativeSessionHandle(rec store.AgentRecord) string {
	if rec.Persistence == nil {
		return ""
	}
	if handle, ok := rec.Persistence.NativeHandle.(string); ok && handle != "" {
		return handle
	}
	if rec.Persistence.SessionID != "" {
		if _, err := os.Stat(rec.Persistence.SessionID); err == nil {
			return rec.Persistence.SessionID
		}
	}
	return ""
}

// unarchiveAgent restores the native thread before exposing the local record as
// runnable. A failed native unarchive therefore leaves both sides archived.
func (s *Server) unarchiveAgent(ctx context.Context, agentID string) (*store.AgentRecord, error) {
	defer s.beginLifecycleMutation(agentID)()
	if err := s.retryArchiveClose(agentID); err != nil {
		return nil, err
	}
	rec, err := s.store.GetAgent(agentID)
	if err != nil {
		return nil, err
	}
	if rec == nil {
		return nil, fmt.Errorf("agent not found: %s", agentID)
	}
	if rec.ArchivedAt == nil {
		return rec, nil
	}
	revert, err := s.prepareAgentUnarchive(ctx, *rec)
	if err != nil {
		return nil, err
	}
	unarchived, err := s.store.UnarchiveAgent(agentID)
	if err != nil || unarchived == nil {
		if err == nil {
			err = errSessionChanged
		}
		return nil, errors.Join(err, revert())
	}
	s.broadcastAgentUpdate(*unarchived)
	return unarchived, nil
}

// Prepare native state without publishing a runnable Agent until local commit.
func (s *Server) prepareAgentUnarchive(ctx context.Context, rec store.AgentRecord) (func() error, error) {
	selection, err := selectProvider(rec.Provider, s.store.LoadDaemonConfig())
	if err != nil {
		return nil, err
	}
	launch, err := s.nativeArchiveLaunch(rec, nativeSessionHandle(rec), selection)
	if err != nil {
		return nil, err
	}
	applied, err := providers.UnarchiveNativeSession(ctx, launch)
	if err != nil {
		s.revokeAgentCredentialQuietly(rec.ID)
		return nil, err
	}
	return func() error {
		var err error
		if applied {
			rollback, cancel := context.WithTimeout(context.WithoutCancel(ctx), nativeArchiveTimeout)
			defer cancel()
			if _, revertErr := providers.ArchiveNativeSession(rollback, launch); revertErr != nil {
				err = fmt.Errorf("restore native archive: %w", revertErr)
			}
		}
		return errors.Join(err, s.revokeAgentCredential(rec.ID))
	}, nil
}
