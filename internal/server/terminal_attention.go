package server

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/attention"
	"github.com/ByteTrue/byspace/internal/terminal"
)

// Activity and sidebar attention stay independent of each device's OS notification choices.
func (s *Server) terminalActivityChanged(terminalID, cwd, workspaceID, reason string) {
	s.broadcastTerminalsChanged(cwd, workspaceID)
	if reason != "needs_input" && reason != "finished" {
		return
	}
	s.mu.Lock()
	slot, ok := s.terminalSlotsByID[terminalID]
	session := s.terminals[slot]
	s.mu.Unlock()
	if !ok || session == nil {
		return
	}
	title := "Terminal finished"
	if reason == "needs_input" {
		title = "Terminal needs input"
	}
	sinks, states := s.presenceSnapshot()
	plan := attention.ComputePlan(states, &attention.FocusTarget{Kind: "terminal", ID: terminalID}, true, time.Now())
	timestamp := time.Now().UTC().Format(time.RFC3339Nano)
	preview := terminalAttentionPreview(session)
	recipient := s.notifyAttention(pushEvent{TerminalID: terminalID, Reason: reason, Timestamp: timestamp, Preview: preview}, plan)
	for i, sink := range sinks {
		_ = s.sendSessionMsg(context.Background(), sink, "terminal_attention_required", map[string]any{
			"serverId": s.serverID, "terminalId": terminalID, "workspaceId": workspaceID,
			"cwd": cwd, "reason": reason, "timestamp": timestamp,
			"title": title, "body": preview, "shouldNotify": i == recipient,
		})
	}
}

func terminalAttentionPreview(session *terminal.Session) string {
	if session.ManagedByWorker() {
		lines := session.CaptureRows(true)
		return formatTerminalPreview(lines[max(0, len(lines)-8):], session.Name)
	}
	grid := session.VT()
	if grid == nil {
		return session.Name
	}
	snapshot, _ := grid.SnapshotWithScrollback(0, 8)
	rows := append(snapshot.Scrollback, snapshot.Grid...)
	lines := make([]string, 0, 8)
	for i := len(rows) - 1; i >= 0 && len(lines) < 8; i-- {
		var line strings.Builder
		for _, cell := range rows[i] {
			line.WriteString(cell.Char)
		}
		if text := strings.TrimSpace(line.String()); text != "" {
			lines = append(lines, text)
		}
	}
	if len(lines) == 0 {
		return session.Name
	}
	slices.Reverse(lines)
	return formatTerminalPreview(lines, session.Name)
}

func formatTerminalPreview(lines []string, fallback string) string {
	preview := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	if preview == "" {
		return fallback
	}
	runes := []rune(preview)
	if len(runes) > 220 {
		return string(runes[:217]) + "..."
	}
	return preview
}
