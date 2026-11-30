package server

import (
	"log/slog"

	agenthooks "github.com/ByteTrue/byspace/internal/agent/hooks"
)

// SyncTerminalAgentHooks installs providers stored as enabled and removes providers stored as
// disabled.
//
// Called on daemon startup, never from New: New is also how tests and the offline pairing command
// build a server, and this writes to the real agent config directories.
func (s *Server) SyncTerminalAgentHooks() {
	logTerminalAgentHookResults(agenthooks.Sync(s.store.LoadDaemonConfig()))
}

// applyTerminalAgentHookChange applies the providers whose switch changed in a settings save.
func (s *Server) applyTerminalAgentHookChange(previous, next map[string]any) {
	logTerminalAgentHookResults(agenthooks.ApplyChange(previous, next))
}

func logTerminalAgentHookResults(results map[string]error) {
	for id, err := range results {
		if err != nil {
			slog.Warn("terminal activity hooks not updated", "provider", id, "err", err)
		}
	}
}
