package server

import (
	"strings"

	"github.com/ByteTrue/byspace/internal/store"
)

// systemPromptFor composes the daemon-side prompt appended to the provider's own.
func (s *Server) systemPromptFor(rec store.AgentRecord) string {
	var parts []string
	if rec.Config != nil && rec.Config.SystemPrompt != nil && *rec.Config.SystemPrompt != "" {
		parts = append(parts, *rec.Config.SystemPrompt)
	}
	if cfg := s.store.LoadDaemonConfig(); cfg != nil {
		if appendPrompt, ok := cfg["appendSystemPrompt"].(string); ok && strings.TrimSpace(appendPrompt) != "" {
			parts = append(parts, appendPrompt)
		}
	}
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, "\n\n")
}
