package server

import (
	"strings"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

// systemPromptFor composes the daemon-side prompt appended to the provider's own. A Chief session
// is the exception: its instructions live in the context region of its workspace, which the
// provider reads from its working directory, and nothing is layered on top of that.
func (s *Server) systemPromptFor(rec store.AgentRecord) string {
	if agentlabels.IsChiefSession(rec.Labels) {
		return ""
	}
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
