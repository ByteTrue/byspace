package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf16"

	"github.com/ByteTrue/byspace/internal/terminal"
)

type TerminalCommand struct {
	Action, ID, Name, Profile, WorkspaceID, Cwd, Data string
	Start, End                                        *int
	ANSI                                              bool
}

func Terminal(ctx context.Context, home string, r TerminalCommand) (result, error) {
	data, err := exchange(ctx, request{Home: home, Action: "terminal", Terminal: &r})
	if data == nil && err == nil {
		return nil, errors.New("DAEMON_STOPPED: start the daemon first")
	}
	return data, err
}

func (a *access) terminalCLI(c *TerminalCommand) (result, error) {
	if c == nil {
		return nil, invalid
	}
	r := terminalRequest{WorkspaceID: c.WorkspaceID, Cwd: c.Cwd, Name: c.Name}
	switch c.Action {
	case "ls":
		return result{"terminals": a.terminalList(r)}, nil
	case "create":
		if c.Profile != "" {
			if err := a.profile(&r, c.Profile); err != nil {
				return nil, err
			}
		}
		if r.WorkspaceID == "" {
			data, err := a.directory(nil, directoryRequest{Type: "open_project_request", Cwd: r.Cwd})
			if err != nil {
				return nil, err
			}
			w, ok := data["workspace"].(result)
			if !ok {
				return nil, errors.New("WORKSPACE_NOT_FOUND: invalid directory")
			}
			r.WorkspaceID = w["id"].(string)
		}
		info, err := a.createTerminal(r)
		if err != nil {
			return nil, err
		}
		a.terminalsChanged()
		return result{"id": info.ID, "workspaceId": info.WorkspaceID, "cwd": info.Cwd, "name": info.Name}, nil
	}
	h := a.terminals[c.ID]
	if h == nil && c.ID != "" {
		for id, candidate := range a.terminals {
			if strings.HasPrefix(id, c.ID) || candidate.Info.Name == c.ID {
				if h != nil {
					return nil, errors.New("TERMINAL_AMBIGUOUS: choose a unique ID")
				}
				h = candidate
			}
		}
	}
	if h == nil {
		return nil, errors.New("TERMINAL_NOT_FOUND: no such terminal")
	}
	if _, _, err := a.terminalDirectory(h.Info.WorkspaceID, h.Info.Cwd); err != nil {
		return nil, err
	}
	switch c.Action {
	case "kill":
		if err := h.Kill(); err != nil {
			return nil, err
		}
		a.releaseService(h.Info.ID)
		delete(a.scriptRevision, h.Info.ID)
		delete(a.terminals, h.Info.ID)
		a.terminalsChanged()
		return result{"terminalId": h.Info.ID, "success": true}, nil
	case "capture":
		return capture(h, c.Start, c.End, c.ANSI)
	case "send-keys":
		conn, _, err := h.Attach(-2, false)
		if err != nil {
			return nil, err
		}
		defer conn.Close()
		err = json.NewEncoder(conn).Encode(terminal.Input{Type: "input", Data: c.Data})
		return result{"terminalId": h.Info.ID, "keysSent": len(utf16.Encode([]rune(c.Data)))}, err
	}
	return nil, invalid
}

func (a *access) profile(r *terminalRequest, id string) error {
	var profiles []struct {
		ID, Name, Command string
		Args              []string
	}
	if value, ok := a.relay.live.Value("daemon.terminalProfiles"); ok {
		b, _ := json.Marshal(value)
		if json.Unmarshal(b, &profiles) != nil {
			return invalid
		}
	} else {
		switch id {
		case "claude", "codex", "opencode", "pi":
			r.Command = id
			if r.Name == "" {
				r.Name = map[string]string{"claude": "Claude Code", "codex": "Codex", "opencode": "OpenCode", "pi": "Pi"}[id]
			}
			return nil
		}
	}
	for _, p := range profiles {
		if p.ID != id {
			continue
		}
		const prompt = "{{{prompt}}}"
		r.Command = strings.ReplaceAll(p.Command, prompt, "")
		if r.Command == "" {
			return invalid
		}
		if r.Name == "" {
			r.Name = p.Name
		}
		for _, arg := range p.Args {
			if _, tail, ok := strings.Cut(arg, "="); arg != prompt && (!ok || tail != prompt) {
				r.Args = append(r.Args, strings.ReplaceAll(arg, prompt, ""))
			}
		}
		return nil
	}
	return errors.New("TERMINAL_PROFILE_NOT_FOUND: profile not configured")
}

var ansi = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|[@-_])")

func capture(h *terminal.Handle, start, end *int, keep bool) (result, error) {
	c, s, err := h.Attach(-1, !keep)
	if err != nil {
		return nil, err
	}
	c.Close()
	lines := strings.Split(strings.ReplaceAll(string(s.Bytes), "\r\n", "\n"), "\n")
	for len(lines) < max(s.Rows, s.TotalRows) {
		lines = append(lines, "")
	}
	total := len(lines)
	index := func(n *int, fallback int) int {
		if n == nil {
			return fallback
		}
		i := *n
		if i < 0 {
			i += total
		}
		return min(total-1, max(i, 0))
	}
	first, last := index(start, 0), index(end, total-1)
	lines = lines[first:max(first, last+1)]
	for i, line := range lines {
		if !keep {
			line = ansi.ReplaceAllString(line, "")
		}
		lines[i] = strings.TrimRight(line, " ")
	}
	return result{"terminalId": h.Info.ID, "totalLines": total, "lines": lines}, nil
}
