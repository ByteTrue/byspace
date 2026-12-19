package providers

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func (s *OpenCodeSession) HandoffCapabilities() sdk.HandoffCapabilities {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sdk.HandoffCapabilities{SeedContext: s.version == 2}
}

func (s *OpenCodeSession) SeedHandoffContext(ctx context.Context, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	s.mu.Lock()
	version, sessionID := s.version, s.sessionID
	s.mu.Unlock()
	if version != 2 {
		return fmt.Errorf("OpenCode v%d cannot seed handoff context", version)
	}
	if sessionID == "" {
		return fmt.Errorf("OpenCode session is not created")
	}
	return s.putOpenCodeV2(ctx, "/api/session/"+url.PathEscape(sessionID)+"/instructions/byspace-handoff", map[string]any{"value": text})
}
