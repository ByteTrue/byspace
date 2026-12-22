package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (r *mcpServerRuntime) mcpRequireWorkspace(workspaceID string) error {
	if strings.TrimSpace(workspaceID) == "" {
		return errors.New("workspaceId is required")
	}
	if ws, ok := r.s.workspaceRecord(strings.TrimSpace(workspaceID)); !ok || ws.ArchivedAt != nil {
		return fmt.Errorf("Workspace %s not found", workspaceID)
	}
	return nil
}

func (r *mcpServerRuntime) mcpListWorkspaceScripts(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	if err := r.mcpRequireWorkspace(workspaceID); err != nil {
		return nil, err
	}
	payload, err := r.invokeRPC(ctx, permissions, "workspace.script.list.request", map[string]any{
		"workspaceId": workspaceID,
	}, nil)
	if err != nil {
		return nil, err
	}
	scripts, ok := payload["scripts"].([]any)
	if !ok || scripts == nil {
		scripts = []any{}
	}
	return map[string]any{"scripts": scripts}, nil
}

func (r *mcpServerRuntime) mcpStartWorkspaceScript(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	scriptName := strings.TrimSpace(mcpStringField(input, "scriptName"))
	if err := r.mcpRequireWorkspace(workspaceID); err != nil {
		return nil, err
	}
	if scriptName == "" {
		return nil, errors.New("scriptName is required")
	}
	payload, err := r.invokeRPC(ctx, permissions, "workspace.script.start.request", map[string]any{
		"workspaceId": workspaceID,
		"scriptName":  scriptName,
	}, nil)
	if err != nil {
		return nil, err
	}
	if problem := mcpPayloadError(payload); problem != "" {
		return nil, errors.New(problem)
	}
	script := mcpMapStringAny(payload["script"])
	if script == nil {
		return nil, fmt.Errorf("Script '%s' did not produce a status record", scriptName)
	}
	return map[string]any{"script": script}, nil
}

func (r *mcpServerRuntime) mcpStopWorkspaceScript(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	scriptName := strings.TrimSpace(mcpStringField(input, "scriptName"))
	if err := r.mcpRequireWorkspace(workspaceID); err != nil {
		return nil, err
	}
	if scriptName == "" {
		return nil, errors.New("scriptName is required")
	}
	snapshot := r.s.workspaceScriptSnapshot(workspaceID, scriptName)
	if snapshot == nil || mcpStringField(snapshot, "lifecycle") != "running" {
		return nil, fmt.Errorf("Script '%s' is not running", scriptName)
	}
	payload, err := r.invokeRPC(ctx, permissions, "workspace.script.stop.request", map[string]any{
		"workspaceId": workspaceID,
		"scriptName":  scriptName,
	}, nil)
	if err != nil {
		return nil, err
	}
	if problem := mcpPayloadError(payload); problem != "" {
		return nil, errors.New(problem)
	}
	script := mcpMapStringAny(payload["script"])
	if script == nil {
		script = r.s.workspaceScriptSnapshot(workspaceID, scriptName)
	}
	if script == nil {
		return nil, fmt.Errorf("Script '%s' did not produce a status record", scriptName)
	}
	return map[string]any{"script": script}, nil
}
