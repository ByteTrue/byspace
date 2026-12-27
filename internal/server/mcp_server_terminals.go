package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/terminal"
)

func (r *mcpServerRuntime) mcpListTerminals(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	cwd := ""
	if !mcpBoolField(input, "all") {
		resolved, err := r.mcpResolveCwd(ctx, input)
		if err != nil {
			return nil, err
		}
		cwd = expandUserPath(resolved)
	}
	rows, err := r.s.queries().listTerminals(cwd, "", time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	terminals := make([]any, 0, len(rows))
	for _, row := range rows {
		entry := row.Payload
		terminals = append(terminals, map[string]any{
			"id":   mcpStringField(entry, "id"),
			"name": mcpStringField(entry, "name"),
			"cwd":  mcpStringField(entry, "cwd"),
		})
	}
	return map[string]any{"terminals": terminals}, nil
}

func (r *mcpServerRuntime) mcpCreateTerminal(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	cwd, err := r.mcpResolveCwd(ctx, input)
	if err != nil {
		return nil, err
	}
	commandInput := terminalCreateInput{
		Cwd:  expandUserPath(cwd),
		Name: strings.TrimSpace(mcpStringField(input, "name")),
	}
	if caller := r.mcpCallerAgentRecord(ctx); caller != nil {
		commandInput.AgentID = caller.ID
		if workspaceID := strings.TrimSpace(caller.WorkspaceID); workspaceID != "" {
			commandInput.WorkspaceID = workspaceID
		}
	}
	terminalEntry, err := r.s.commands().createTerminal(ctx, commandInput)
	if err != nil {
		return nil, err
	}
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
	if !r.s.commands().killTerminal(terminalID) {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	return map[string]any{"success": true}, nil
}

func (r *mcpServerRuntime) mcpCaptureTerminal(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	terminalID := strings.TrimSpace(mcpStringField(input, "terminalId"))
	if terminalID == "" {
		return nil, errors.New("terminalId is required")
	}
	stripANSI := true
	if value, ok := input["stripAnsi"].(bool); ok {
		stripANSI = value
	}
	query := terminalCaptureQuery{StripANSI: stripANSI}
	if mcpBoolField(input, "scrollback") {
		start := 0
		query.Start = &start
	} else if value, ok := mcpIntField(input, "start"); ok {
		query.Start = &value
	}
	if value, ok := mcpIntField(input, "end"); ok {
		query.End = &value
	}
	captured, found := r.s.queries().captureTerminal(terminalID, query)
	if !found {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	lines := make([]any, len(captured.Lines))
	for i, line := range captured.Lines {
		lines[i] = line
	}
	return map[string]any{
		"terminalId": terminalID,
		"lines":      lines,
		"totalLines": captured.TotalLines,
	}, nil
}

func (r *mcpServerRuntime) mcpSendTerminalKeys(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	terminalID := strings.TrimSpace(mcpStringField(input, "terminalId"))
	if terminalID == "" {
		return nil, errors.New("terminalId is required")
	}
	sess := r.s.queries().terminalSession(terminalID)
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
	if !r.s.commands().sendTerminalInput(terminalID, &terminalInput{Type: "input", Data: data}, "") {
		return nil, fmt.Errorf("Terminal %s not found", terminalID)
	}
	return map[string]any{"success": true}, nil
}
