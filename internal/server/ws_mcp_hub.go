package server

import (
	"context"
	"encoding/json"
	"log"

	"github.com/ByteTrue/byspace/internal/mcphub"
	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// The MCP Hub's configuration lives in its own file, $BYSPACE_HOME/mcp-hub.json, not in the
// daemon config: that one is sent whole to clients and read by host sync, and the Hub's file
// holds vendor credentials. These RPCs never send a secret's value; see mcphub.Settings.

// mcpHubErrorCode is the stable failure code a response carries. The settings page words each
// one; the error's detail (paths, vendor names, causes) goes to the daemon log only.
type mcpHubErrorCode string

const (
	mcpHubConfigUnreadable mcpHubErrorCode = "config_unreadable"
	mcpHubRequestInvalid   mcpHubErrorCode = "request_invalid"
	mcpHubSettingsRejected mcpHubErrorCode = "settings_rejected"
	mcpHubWriteFailed      mcpHubErrorCode = "write_failed"
	mcpHubInternal         mcpHubErrorCode = "internal"
)

func mcpHubErrorCodeOf(err error) mcpHubErrorCode {
	switch config.FailureKindOf(err) {
	case config.FailureUnreadable:
		return mcpHubConfigUnreadable
	case config.FailureRejected:
		return mcpHubSettingsRejected
	case config.FailureWrite:
		return mcpHubWriteFailed
	default:
		return mcpHubInternal
	}
}

func (s *Server) handleMCPHubConfigGet(ctx context.Context, sink frameSink, requestID string) {
	cfg, err := config.Load(s.homeDir)
	s.sendMCPHubConfig(ctx, sink, "mcp_hub.config.get.response", requestID, cfg, err)
}

// handleMCPHubConfigSet takes the request id from the envelope the dispatcher already read, so
// a body that doesn't decode still gets an answer the client can match.
func (s *Server) handleMCPHubConfigSet(ctx context.Context, sink frameSink, requestID string, raw json.RawMessage) {
	var update mcphub.SettingsUpdate
	if err := json.Unmarshal(raw, &update); err != nil {
		s.sendMCPHubError(ctx, sink, "mcp_hub.config.set.response", requestID, mcpHubRequestInvalid, err)
		return
	}
	cfg, err := config.Update(s.homeDir, update.Apply)
	s.sendMCPHubConfig(ctx, sink, "mcp_hub.config.set.response", requestID, cfg, err)
}

func (s *Server) sendMCPHubConfig(ctx context.Context, sink frameSink, responseType, requestID string, cfg *config.Config, err error) {
	var entry string
	if err == nil {
		entry, err = mcphub.ConnectJSON(s.homeDir, cfg)
	}
	if err != nil {
		s.sendMCPHubError(ctx, sink, responseType, requestID, mcpHubErrorCodeOf(err), err)
		return
	}
	_ = sendSessionMsg(ctx, sink, responseType, map[string]any{
		"status":       "ok",
		"requestId":    requestID,
		"config":       mcphub.SettingsOf(cfg),
		"connectEntry": entry,
		"setupPrompts": mcphub.SetupPromptsFor(entry),
	})
}

func (s *Server) sendMCPHubError(ctx context.Context, sink frameSink, responseType, requestID string, code mcpHubErrorCode, err error) {
	log.Printf("%s %s: %s: %v", responseType, requestID, code, err)
	_ = sendSessionMsg(ctx, sink, responseType, map[string]any{
		"status":    "error",
		"requestId": requestID,
		"error":     code,
	})
}
