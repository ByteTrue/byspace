package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func (r *mcpServerRuntime) mcpRequireWorkspace(workspaceID string) (workspaceScriptsQueryResult, error) {
	if strings.TrimSpace(workspaceID) == "" {
		return workspaceScriptsQueryResult{}, errors.New("workspaceId is required")
	}
	result, err := r.s.queries().workspaceScripts(workspaceID)
	if err != nil {
		return workspaceScriptsQueryResult{}, err
	}
	if !result.Found || !result.Active {
		return workspaceScriptsQueryResult{}, fmt.Errorf("Workspace %s not found", strings.TrimSpace(workspaceID))
	}
	return result, nil
}

func (r *mcpServerRuntime) mcpListWorkspaceScripts(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	result, err := r.mcpRequireWorkspace(workspaceID)
	if err != nil {
		return nil, err
	}
	scripts := make([]any, 0, len(result.Scripts))
	for _, script := range result.Scripts {
		scripts = append(scripts, script)
	}
	return map[string]any{"scripts": scripts}, nil
}

func (r *mcpServerRuntime) mcpStartWorkspaceScript(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	scriptName := strings.TrimSpace(mcpStringField(input, "scriptName"))
	if _, err := r.mcpRequireWorkspace(workspaceID); err != nil {
		return nil, err
	}
	if scriptName == "" {
		return nil, errors.New("scriptName is required")
	}
	script, err := r.s.commands().startWorkspaceScript(ctx, workspaceID, scriptName)
	if err != nil {
		return nil, err
	}
	if script == nil {
		return nil, fmt.Errorf("Script '%s' did not produce a status record", scriptName)
	}
	return map[string]any{"script": script}, nil
}

func (r *mcpServerRuntime) mcpStopWorkspaceScript(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	workspaceID := strings.TrimSpace(mcpStringField(input, "workspaceId"))
	scriptName := strings.TrimSpace(mcpStringField(input, "scriptName"))
	if _, err := r.mcpRequireWorkspace(workspaceID); err != nil {
		return nil, err
	}
	if scriptName == "" {
		return nil, errors.New("scriptName is required")
	}
	snapshot := r.s.queries().workspaceScriptSnapshot(workspaceID, scriptName)
	if snapshot == nil || mcpStringField(snapshot, "lifecycle") != "running" {
		return nil, fmt.Errorf("Script '%s' is not running", scriptName)
	}
	script := r.s.commands().stopWorkspaceScript(workspaceID, scriptName)
	if script == nil {
		return nil, fmt.Errorf("Script '%s' did not produce a status record", scriptName)
	}
	return map[string]any{"script": script}, nil
}
