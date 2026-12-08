package server

import (
	"context"
	"encoding/json"

	"github.com/ByteTrue/byspace/internal/mcphub"
	"github.com/ByteTrue/byspace/internal/mcphub/config"
)

// The MCP Hub's configuration lives in its own file, $BYSPACE_HOME/mcp-hub.json, not in the
// daemon config: that one is sent whole to clients and read by host sync, and the Hub's file
// holds vendor credentials. These RPCs never send a secret's value; see mcphub.Settings.

func (s *Server) handleMCPHubConfigGet(ctx context.Context, sink frameSink, requestID string) {
	cfg, err := config.Load(s.homeDir)
	s.sendMCPHubConfig(ctx, sink, "mcp_hub.config.get.response", requestID, cfg, err)
}

func (s *Server) handleMCPHubConfigSet(ctx context.Context, sink frameSink, raw json.RawMessage) {
	var req struct {
		RequestID string `json:"requestId"`
		mcphub.SettingsUpdate
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		s.sendMCPHubConfig(ctx, sink, "mcp_hub.config.set.response", req.RequestID, nil, err)
		return
	}
	cfg, err := config.Update(s.homeDir, req.Apply)
	s.sendMCPHubConfig(ctx, sink, "mcp_hub.config.set.response", req.RequestID, cfg, err)
}

func (s *Server) sendMCPHubConfig(ctx context.Context, sink frameSink, responseType, requestID string, cfg *config.Config, err error) {
	var entry string
	if err == nil {
		entry, err = mcphub.ConnectJSON(s.homeDir, cfg.Capabilities)
	}
	if err != nil {
		_ = sendSessionMsg(ctx, sink, responseType, map[string]any{
			"requestId": requestID, "config": nil, "connectEntry": nil, "setupPrompts": nil, "error": err.Error(),
		})
		return
	}
	_ = sendSessionMsg(ctx, sink, responseType, map[string]any{
		"requestId":    requestID,
		"config":       mcphub.SettingsOf(cfg),
		"connectEntry": entry,
		"setupPrompts": mcphub.SetupPromptsFor(entry),
		"error":        nil,
	})
}
