package server

import (
	"strings"

	"github.com/ByteTrue/byspace/internal/schedule"
	"github.com/ByteTrue/byspace/internal/terminal"
)

// queryPort is the shared read surface for WebSocket RPC handlers and MCP tool executors.
// It hides which Server maps/store back the answer; adapters only shape the returned data.
type queryPort struct {
	s *Server
}

func (s *Server) queries() *queryPort { return &queryPort{s: s} }

func (q *queryPort) hostsDirectory() (map[string]any, error) {
	if q.s.connectedHosts == nil {
		return nil, newHostError("host_error", "Connected hosts are unavailable")
	}
	return q.s.connectedHosts.list(), nil
}

func (q *queryPort) terminalSession(terminalID string) *terminal.Session {
	s := q.s
	s.mu.Lock()
	defer s.mu.Unlock()
	_, sess := s.terminalSessionLocked(terminalID)
	return sess
}

func (s *Server) terminalSessionLocked(id string) (uint8, *terminal.Session) {
	slot, ok := s.terminalSlotsByID[id]
	if !ok {
		return 0, nil
	}
	sess := s.terminals[slot]
	if sess == nil || sess.ID != id {
		return 0, nil
	}
	return slot, sess
}

type terminalListRow struct {
	Session *terminal.Session
	Payload map[string]any
}

// listTerminals snapshots terminal sessions and applies the shared directory/workspace scope
// filter. Callers add any additional per-connection session scope filtering.
func (q *queryPort) listTerminals(cwd, workspaceID string, nowMs int64) ([]terminalListRow, error) {
	root := cwd
	if workspaceID != "" {
		workspaces, err := q.s.store.ListWorkspaces()
		if err != nil {
			return nil, err
		}
		for _, ws := range workspaces {
			if ws.WorkspaceID == workspaceID {
				root = ws.Cwd
				break
			}
		}
	}

	s := q.s
	s.mu.Lock()
	all := make([]*terminal.Session, 0, len(s.terminals))
	for _, t := range s.terminals {
		all = append(all, t)
	}
	s.mu.Unlock()

	rows := make([]terminalListRow, 0, len(all))
	for _, t := range all {
		if !terminalInScope(t, root, workspaceID) {
			continue
		}
		rows = append(rows, terminalListRow{Session: t, Payload: terminalInfoPayload(t, nowMs)})
	}
	return rows, nil
}

// terminalInScope reports whether a terminal belongs to the workspace the caller asked about.
//
// Filtering on workspaceId alone is not enough: unscoped terminals would leak into every list.
// A workspace owns the terminals whose cwd sits at or below its root, and the terminal's own
// workspaceId must agree when both sides know it.
func terminalInScope(t *terminal.Session, root, workspaceID string) bool {
	if workspaceID != "" && t.WorkspaceID != "" && t.WorkspaceID != workspaceID {
		return false
	}
	if root == "" {
		return true
	}
	return pathWithinRoot(root, t.Cwd)
}

type terminalCaptureQuery struct {
	Start     *int
	End       *int
	StripANSI bool
}

// captureTerminal reads a terminal's scrollback slice. The bool reports whether the terminal
// exists; callers choose their transport contract for a missing terminal (WS returns empty lines,
// MCP returns a tool error).
func (q *queryPort) captureTerminal(terminalID string, query terminalCaptureQuery) (terminal.CaptureResult, bool) {
	sess := q.terminalSession(terminalID)
	allLines := []string{}
	found := sess != nil
	if found {
		if res := sess.ResumeSince(0); res != nil && res.Data != "" {
			allLines = strings.Split(strings.TrimRight(res.Data, "\r\n"), "\n")
		}
	}
	captured := terminal.CaptureLines(allLines, terminal.CaptureOptions{
		Start:     query.Start,
		End:       query.End,
		StripANSI: query.StripANSI,
	})
	return captured, found
}

type workspaceScriptsQueryResult struct {
	Scripts []map[string]any
	Found   bool
	Active  bool
}

func (q *queryPort) workspaceScripts(workspaceID string) (workspaceScriptsQueryResult, error) {
	trimmed := strings.TrimSpace(workspaceID)
	if trimmed == "" {
		return workspaceScriptsQueryResult{Scripts: []map[string]any{}}, nil
	}
	workspaces, err := q.s.store.ListWorkspaces()
	if err != nil {
		return workspaceScriptsQueryResult{}, err
	}
	var cwd string
	found := false
	active := false
	for _, ws := range workspaces {
		if ws.WorkspaceID == trimmed {
			found = true
			active = ws.ArchivedAt == nil
			cwd = ws.Cwd
			break
		}
	}
	scripts := q.s.workspaceScriptsPayload(trimmed, cwd)
	if scripts == nil {
		scripts = []map[string]any{}
	}
	return workspaceScriptsQueryResult{Scripts: scripts, Found: found, Active: active}, nil
}

func (q *queryPort) workspaceScriptSnapshot(workspaceID, name string) map[string]any {
	return q.s.workspaceScriptSnapshot(workspaceID, name)
}

func (q *queryPort) listSchedules(checker *scopeChecker) ([]schedule.Summary, error) {
	list, err := q.s.schedules.List()
	if err != nil {
		return nil, err
	}
	summaries := make([]schedule.Summary, 0, len(list))
	for _, item := range list {
		if checker != nil && !checker.allowsScheduleTarget(item.Target) {
			continue
		}
		summaries = append(summaries, item.ToSummary())
	}
	return summaries, nil
}

func (q *queryPort) inspectSchedule(id string) (*schedule.StoredSchedule, error) {
	return q.s.schedules.Inspect(id)
}

func (q *queryPort) scheduleLogs(id string) ([]schedule.Run, error) {
	return q.s.schedules.Logs(id)
}
