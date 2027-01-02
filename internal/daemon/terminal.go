package daemon

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/ByteTrue/byspace/internal/terminal"
)

type terminalRequest struct {
	AgentID    string
	Start, End *int
	StripANSI  *bool
	Message    terminal.Input
	Restore    struct {
		Mode            string
		ScrollbackLines *int
	}
	Type, RequestID, WorkspaceID, Cwd, Name, TerminalID, Command, Title string
	Args                                                                []string
	Size                                                                *terminal.Size
}

func (a *access) restoreTerminals() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.terminals = make(map[string]*terminal.Handle)
	for _, h := range terminal.Discover(a.home) {
		// A crash between committing an archive and signalling its worker
		// must never make the archived stream available on the next start.
		var archived bool
		err := a.db.QueryRow("SELECT archived IS NOT NULL FROM workspaces WHERE id=? AND cwd=?", h.Info.WorkspaceID, h.Info.Cwd).Scan(&archived)
		if err != nil || archived {
			if archived {
				h.Kill()
			}
			go h.Wait()
			continue
		}
		a.track(h)
	}
}

func (a *access) track(h *terminal.Handle) {
	id := h.Info.ID
	a.terminals[id] = h
	if h.Info.ExitCode != nil {
		return
	}
	if h.Info.IsScript && h.Info.Port > 0 {
		if a.serviceHealth == nil {
			a.serviceHealth = map[string]string{}
		}
		a.monitorService(id, 0)
	}
	go func() {
		update := func(activity *terminal.Activity) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if a.terminals[id] != h {
				return
			}
			h.Info.Activity = activity
			a.terminalAttention(h.Info)
			a.terminalsChanged()
		}
		if h.Info.IsScript {
			// A script stop can wait for the PTY to exit while holding a.mu.
			// Keep draining its monitor until exit, even then.
			updates := make(chan *terminal.Activity, 1)
			go func() {
				h.WaitActivity(func(activity *terminal.Activity) {
					select {
					case <-updates:
					default:
					}
					updates <- activity
				})
				close(updates)
			}()
			for activity := range updates {
				update(activity)
			}
		} else {
			h.WaitActivity(update)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.terminals[id] == h {
			a.detachService(id)
			delete(a.terminals, id)
			if h.Info.IsScript {
				if done, e := h.Completed(); e == nil {
					a.terminals[id] = done
				}
				a.scriptsChanged(h.Info.WorkspaceID)
			}
			a.terminalsChanged()
		}
	}()
}

var terminalID = regexp.MustCompile("^[A-Za-z0-9_-]{1,256}$")

func (a *access) terminalDirectory(id, cwd string) (string, string, error) {
	var path string
	var err error
	if id == "" {
		err = a.db.QueryRow("SELECT id,cwd FROM workspaces WHERE cwd=? AND archived IS NULL ORDER BY seq DESC LIMIT 1", cwd).Scan(&id, &path)
	} else {
		err = a.db.QueryRow("SELECT cwd FROM workspaces WHERE id=? AND archived IS NULL", id).Scan(&path)
	}
	if err != nil || !filepath.IsAbs(path) || !isDir(path) || cwd != "" && filepath.Clean(cwd) != path {
		return "", "", errors.New("workspace_not_found")
	}
	return id, path, nil
}

func (a *access) createTerminal(r terminalRequest) (terminal.Info, error) {
	if r.AgentID != "" {
		return terminal.Info{}, errors.New("Agent-backed terminals are no longer supported for agent " + r.AgentID)
	}
	id, path, err := a.terminalDirectory(r.WorkspaceID, r.Cwd)
	if err != nil {
		return terminal.Info{}, err
	}
	if r.TerminalID == "" {
		r.TerminalID = rand.Text()
	}
	if !terminalID.MatchString(r.TerminalID) {
		return terminal.Info{}, invalid
	}
	if a.terminals[r.TerminalID] != nil {
		return terminal.Info{}, errors.New("terminal_id_in_use")
	}
	if r.Name == "" {
		r.Name = "Terminal"
	}
	if r.Size == nil {
		r.Size = &terminal.Size{Rows: 24, Cols: 80}
	}
	info := terminal.Info{ID: r.TerminalID, Cwd: path, WorkspaceID: id, Name: r.Name, CreatedAt: nowISO()}
	// Scripts use workspaceEnv directly and do not inherit interactive profiles.
	keys := slices.Clone(xdgLocations)
	for _, group := range providerLocations {
		keys = append(keys, group...)
	}
	slices.Sort(keys)
	env := append(a.workspaceEnv(id, path), locationEnv(slices.Compact(keys))...)
	h, err := terminal.Start(a.home, terminal.Launch{Info: info, Env: env, Command: r.Command, Args: r.Args, Size: *r.Size})
	if err != nil {
		return terminal.Info{}, err
	}
	a.track(h)
	a.terminalAttention(h.Info)
	return h.Info, nil
}

func (a *access) terminalList(r terminalRequest) []terminal.Info {
	list := []terminal.Info{}
	for _, h := range a.terminals {
		i := h.Info
		if r.WorkspaceID != "" && i.WorkspaceID == r.WorkspaceID || r.WorkspaceID == "" && (r.Cwd == "" || i.Cwd == r.Cwd) {
			list = append(list, i)
		}
	}
	slices.SortFunc(list, func(a, b terminal.Info) int { return strings.Compare(a.CreatedAt, b.CreatedAt) })
	return list
}

func (a *access) terminalFrame(p *peer, b []byte) bool {
	var r terminalRequest
	if json.Unmarshal(b, &r) != nil {
		return false
	}
	perm := "workspace.write"
	switch r.Type {
	case "create_terminal_request", "kill_terminal_request", "terminal.rename.request":
	case "terminal_input":
		for _, st := range p.streams {
			if st.h.Info.ID == r.TerminalID {
				a.sendTerminal(p, st, r.Message)
				break
			}
		}
		return true
	case "capture_terminal_request", "list_terminals_request", "subscribe_terminal_request", "unsubscribe_terminal_request", "subscribe_terminals_request", "unsubscribe_terminals_request":
		perm = "workspace.read"
	default:
		return false
	}
	if !a.caller(p).can(perm) {
		p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "permission_denied", "error": denied.Error()})
		return true
	}
	if r.WorkspaceID != "" && (r.Type == "list_terminals_request" || r.Type == "subscribe_terminals_request") {
		if _, _, err := a.terminalDirectory(r.WorkspaceID, r.Cwd); err != nil {
			p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "workspace_not_found", "error": err.Error()})
			return true
		}
	}
	out := result{}
	if r.RequestID != "" {
		out["requestId"] = r.RequestID
	}
	switch r.Type {
	case "terminal.rename.request":
		h := a.terminals[r.TerminalID]
		title := strings.TrimSpace(r.Title)
		out["success"] = false
		switch {
		case title == "":
			out["error"] = "Title is required"
		case len(utf16.Encode([]rune(title))) > 200:
			out["error"] = "Title is too long"
		case h == nil:
			out["error"] = "Terminal not found"
		case h.Rename(title) != nil:
			out["error"] = "Unable to rename terminal"
		default:
			out["success"], out["error"] = true, nil
		}
		p.emit("terminal.rename.response", out)
		if out["success"] == true {
			a.terminalsChanged()
		}
		return true
	case "capture_terminal_request":
		h := a.terminals[r.TerminalID]
		if h == nil {
			p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "terminal_not_found", "error": "Terminal not found"})
			return true
		}
		res, err := capture(h, r.Start, r.End, r.StripANSI != nil && !*r.StripANSI)
		if err != nil {
			p.emit("rpc_error", result{"requestId": r.RequestID, "requestType": r.Type, "code": "terminal_unavailable", "error": err.Error()})
			return true
		}
		out = res
		out["requestId"] = r.RequestID
	case "subscribe_terminal_request":
		a.attachTerminal(p, r)
		return true
	case "unsubscribe_terminal_request":
		for _, st := range p.streams {
			if st.h.Info.ID == r.TerminalID {
				p.releaseTerminal(st.id)
			}
		}
		return true
	case "subscribe_terminals_request":
		if p.terminalViews == nil {
			p.terminalViews = map[string]terminalRequest{}
		}
		p.subscribe(out, "terminals")
		id := out["subscriptionId"].(string)
		p.terminalViews[id] = r
		a.terminalView(p, r, out)
		return true
	case "unsubscribe_terminals_request":
		for id, v := range p.terminalViews {
			if v.Cwd == r.Cwd && v.WorkspaceID == r.WorkspaceID {
				p.releaseTerminal(id)
			}
		}
		return true
	case "list_terminals_request":
		if r.Cwd != "" {
			out["cwd"] = r.Cwd
		}
		out["terminals"] = a.terminalList(r)
	case "create_terminal_request":
		out["terminal"], out["error"] = nil, nil
		info, err := a.createTerminal(r)
		if err != nil {
			out["error"] = err.Error()
		} else {
			out["terminal"] = info
		}
	case "kill_terminal_request":
		h := a.terminals[r.TerminalID]
		ok := h != nil && a.killTerminal(h) == nil
		out["terminalId"], out["success"] = r.TerminalID, ok
	}
	p.emit(strings.TrimSuffix(r.Type, "_request")+"_response", out)
	if out["terminal"] != nil || out["success"] == true {
		a.terminalsChanged()
	}
	return true
}

func (a *access) killTerminal(h *terminal.Handle) error {
	if err := h.Kill(); err != nil {
		return err
	}
	a.detachService(h.Info.ID)
	if h.Info.IsScript && h.Info.ExitCode == nil {
		// Restart subscribers can reuse the port immediately after the stop
		// event. Wait for exit and discard the explicitly closed replay.
		if err := h.WaitForExit(); err != nil {
			return err
		}
		if done, err := h.Completed(); err == nil {
			done.Forget()
		}
	}
	delete(a.terminals, h.Info.ID)
	if h.Info.IsScript {
		// Removing the handle also suppresses track's natural exit event.
		a.scriptsChanged(h.Info.WorkspaceID)
	}
	return nil
}

func (a *access) archiveTerminals(workspaceID string) {
	changed := false
	for id, h := range a.terminals {
		if h.Info.WorkspaceID != workspaceID {
			continue
		}
		for p := range a.peers {
			for _, st := range p.streams {
				if st.h == h {
					p.releaseTerminal(st.id)
					p.emit("terminal_stream_exit", result{"terminalId": id, "subscriptionId": st.id})
				}
			}
		}
		a.detachService(id)
		h.Kill()
		if h.Info.IsScript && h.Info.ExitCode == nil {
			if h.WaitForExit() == nil {
				if done, e := h.Completed(); e == nil {
					done.Forget()
				}
			}
		}
		delete(a.terminals, id)
		changed = true
	}
	if changed {
		a.terminalsChanged()
	}
}
