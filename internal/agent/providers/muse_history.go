package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/msp"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// ListMuseSessions uses Muse's noninteractive session/list operation. It never starts a turn.
func ListMuseSessions(ctx context.Context, cfg LaunchConfig, command string, args []string, limit int) ([]sdk.ImportableSession, error) {
	cfg, err := effectiveLaunchConfig(cfg)
	if err != nil {
		return nil, err
	}
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50
	}
	launchArgs, err := museLaunchArgs(args, cfg.ProviderOptions)
	if err != nil {
		return nil, err
	}
	conn, err := msp.Start(msp.LaunchOptions{Command: command, Args: append(launchArgs, "serve"), Cwd: cfg.Cwd, Env: cfg.Env})
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.Initialize(ctx); err != nil {
		return nil, err
	}
	out := make([]sdk.ImportableSession, 0, limit)
	seen, cursors := map[string]bool{}, map[string]bool{}
	cursor := ""
	for len(out) < limit && len(seen) < 500 {
		params := map[string]any{"limit": min(limit-len(out), 50)}
		if cfg.Cwd != "" {
			params["workspaceRoot"] = cfg.Cwd
		}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := conn.Request(ctx, "session/list", params)
		if err != nil {
			return nil, fmt.Errorf("Muse session/list: %w", err)
		}
		var response struct {
			Sessions   []map[string]any `json:"sessions"`
			NextCursor string           `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			return nil, err
		}
		for _, row := range response.Sessions {
			if museString(row["parentSessionId"]) != "" || museString(row["parentId"]) != "" {
				continue
			}
			id := museString(row["sessionId"])
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			cwd := museString(row["workspaceRoot"])
			if cwd == "" {
				cwd = museString(row["cwd"])
			}
			if cfg.Cwd != "" && cwd != "" && !sameProviderPath(cfg.Cwd, cwd) {
				continue
			}
			title := museString(row["title"])
			if strings.TrimSpace(title) == "" {
				title = museString(row["name"])
			}
			updated := museString(row["updatedAt"])
			if updated == "" {
				updated = time.Unix(0, 0).UTC().Format(time.RFC3339Nano)
			}
			preview := museString(row["firstPrompt"])
			var previewPtr *string
			if preview != "" {
				previewPtr = &preview
			}
			last := museString(row["lastPrompt"])
			var lastPtr *string
			if last != "" {
				lastPtr = &last
			}
			count, _ := museNumber(row["messageCount"])
			out = append(out, sdk.ImportableSession{Provider: "muse", ProviderLabel: "Muse Code", ProviderHandleID: id, Cwd: cwd, Title: title, FirstPromptPreview: previewPtr, LastPromptPreview: lastPtr, LastActivityAt: updated, MessageCount: count})
			if len(out) >= limit {
				break
			}
		}
		next := response.NextCursor
		if next == "" || cursors[next] || len(response.Sessions) == 0 {
			break
		}
		cursors[next] = true
		cursor = next
	}
	return out, nil
}
