package server

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ByteTrue/byspace/internal/terminal"
)

func (s *Server) mcpTerminalSession(terminalID string) *terminal.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot, ok := s.terminalSlotsByID[terminalID]
	if !ok {
		return nil
	}
	return s.terminals[slot]
}

func (r *mcpServerRuntime) mcpListTerminals(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	showAll := mcpBoolField(input, "all")
	request := map[string]any{}
	if !showAll {
		cwd, err := r.mcpResolveCwd(ctx, input)
		if err != nil {
			return nil, err
		}
		request["cwd"] = expandUserPath(cwd)
	}
	payload, err := r.invokeRPC(ctx, permissions, "list_terminals_request", request, nil)
	if err != nil {
		return nil, err
	}
	terminals := make([]any, 0)
	if raw, ok := payload["terminals"].([]any); ok {
		for _, item := range raw {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			terminals = append(terminals, map[string]any{
				"id":   mcpStringField(entry, "id"),
				"name": mcpStringField(entry, "name"),
				"cwd":  mcpStringField(entry, "cwd"),
			})
		}
	}
	return map[string]any{"terminals": terminals}, nil
}

func (r *mcpServerRuntime) mcpCreateTerminal(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	cwd, err := r.mcpResolveCwd(ctx, input)
	if err != nil {
		return nil, err
	}
	request := map[string]any{"cwd": expandUserPath(cwd)}
	if caller := r.mcpCallerAgentRecord(ctx); caller != nil {
		request["agentId"] = caller.ID
		if workspaceID := strings.TrimSpace(caller.WorkspaceID); workspaceID != "" {
			request["workspaceId"] = workspaceID
		}
	}
	if name := strings.TrimSpace(mcpStringField(input, "name")); name != "" {
		request["name"] = name
	}
	payload, err := r.invokeRPC(ctx, permissions, "create_terminal_request", request, nil)
	if err != nil {
		return nil, err
	}
	terminalEntry := mcpMapStringAny(payload["terminal"])
	if terminalEntry == nil {
		return nil, errors.New("Terminal was not created")
	}
	return map[string]any{
		"id":   mcpStringField(terminalEntry, "id"),
		"name": mcpStringField(terminalEntry, "name"),
		"cwd":  mcpStringField(terminalEntry, "cwd"),
	}, nil
}

func (r *mcpServerRuntime) mcpKillTerminal(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	terminalID := strings.TrimSpace(mcpStringField(input, "terminalId"))
	if terminalID == "" {
		return nil, errors.New("terminalId is required")
	}
	if r.s.mcpTerminalSession(terminalID) == nil {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	payload, err := r.invokeRPC(ctx, permissions, "kill_terminal_request", map[string]any{"terminalId": terminalID}, nil)
	if err != nil {
		return nil, err
	}
	if success, ok := payload["success"].(bool); ok && !success {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpCaptureTerminal(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	terminalID := strings.TrimSpace(mcpStringField(input, "terminalId"))
	if terminalID == "" {
		return nil, errors.New("terminalId is required")
	}
	if r.s.mcpTerminalSession(terminalID) == nil {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	request := map[string]any{
		"terminalId": terminalID,
		"stripAnsi":  true,
	}
	if value, ok := input["stripAnsi"].(bool); ok {
		request["stripAnsi"] = value
	}
	if mcpBoolField(input, "scrollback") {
		request["start"] = 0
	} else if value, ok := mcpIntField(input, "start"); ok {
		request["start"] = value
	}
	if value, ok := mcpIntField(input, "end"); ok {
		request["end"] = value
	}
	payload, err := r.invokeRPC(ctx, permissions, "capture_terminal_request", request, nil)
	if err != nil {
		return nil, err
	}
	lines, _ := payload["lines"].([]any)
	if lines == nil {
		lines = []any{}
	}
	totalLines := 0
	if value, ok := mcpIntField(payload, "totalLines"); ok {
		totalLines = value
	}
	return map[string]any{
		"terminalId": terminalID,
		"lines":      lines,
		"totalLines": totalLines,
	}, nil
}

func (r *mcpServerRuntime) mcpSendTerminalKeys(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	terminalID := strings.TrimSpace(mcpStringField(input, "terminalId"))
	if terminalID == "" {
		return nil, errors.New("terminalId is required")
	}
	sess := r.s.mcpTerminalSession(terminalID)
	if sess == nil {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	keys, _ := input["keys"].(string)
	literal := mcpBoolField(input, "literal")
	preamble := ""
	if sess.VT() != nil {
		preamble = sess.VT().ReplayPreamble()
	}
	data := terminal.ResolveTerminalKeyToken(keys, literal, preamble)
	if _, err := r.invokeRPC(ctx, permissions, "terminal_input", map[string]any{
		"terminalId": terminalID,
		"message":    map[string]any{"type": "input", "data": data},
	}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"success": true}, nil
}
