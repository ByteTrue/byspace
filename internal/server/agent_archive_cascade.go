package server

import (
	"errors"

	"github.com/ByteTrue/byspace/internal/store"
)

// OpenAgentTabLabelPrefix marks labels recording that a user opened this agent in a tab.
//
// Ported from @bytetrue/protocol/agent-labels. The label matters when a parent is archived: a
// child the user is looking at must not vanish, so it is detached instead of archived.
const OpenAgentTabLabelPrefix = store.OpenAgentTabLabelPrefix

// agentArchivePersistenceError distinguishes a durable local write failure from a provider
// shutdown failure when workspace archive decides whether the workspace itself may be archived.
type agentArchivePersistenceError struct {
	err error
}

func (e *agentArchivePersistenceError) Error() string { return e.err.Error() }

func (e *agentArchivePersistenceError) Unwrap() error { return e.err }

func wrapAgentArchivePersistenceError(err error) error {
	if err == nil {
		return nil
	}
	var existing *agentArchivePersistenceError
	if errors.As(err, &existing) {
		return err
	}
	return &agentArchivePersistenceError{err: err}
}

func isAgentArchivePersistenceError(err error) bool {
	var target *agentArchivePersistenceError
	return errors.As(err, &target)
}
