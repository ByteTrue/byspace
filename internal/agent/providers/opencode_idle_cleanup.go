package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

func (s *OpenCodeSession) CanStopRuntime(ctx context.Context) (bool, error) {
	s.mu.Lock()
	if !s.idleRuntimeReadyLocked() {
		s.mu.Unlock()
		return false, nil
	}
	generation, stream, turn := s.serverGeneration, s.streamGeneration, s.turnCounter
	sessionID, directory, pool := s.sessionID, s.cwd, s.pool
	probe := openCodeIdleProbe{baseURL: s.baseURL, client: s.httpClient}
	s.mu.Unlock()
	owner, current := probe.currentOwner(pool, generation)
	if !current {
		return false, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	idle, err := probe.familyIdle(ctx, sessionID, directory)
	if err != nil || !idle {
		return false, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	latest, current := probe.currentOwner(pool, generation)
	if !current || latest != owner {
		return false, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sameEpoch := s.serverGeneration == generation && s.streamGeneration == stream && s.turnCounter == turn
	sameSession := s.sessionID == sessionID && s.cwd == directory
	sameTransport := s.pool == pool && s.baseURL == probe.baseURL && s.httpClient == probe.client
	if !s.idleRuntimeReadyLocked() || !sameEpoch || !sameSession || !sameTransport {
		return false, nil
	}
	return true, nil
}

func (s *OpenCodeSession) idleRuntimeReadyLocked() bool {
	// Close never releases a pooled server. Reject a direct process handle, whose Close can kill
	// unrelated native work, rather than inventing a server-wide ownership proof for that path.
	connected := !s.closed && s.terminalErr == nil && s.version == 2 && s.baseURL != "" && s.httpClient != nil
	identified := s.sessionID != "" && s.cwd != ""
	idle := s.status == "idle" && s.activeTurnID == "" && len(s.pendingPermissions) == 0
	settled := !s.v2Execution.submitting && !s.v2Execution.verify && s.v2Execution.stopping == nil && s.v2Execution.pending == nil
	return connected && identified && idle && settled && s.cmd == nil
}

func (p openCodeIdleProbe) currentOwner(pool *OpenCodePool, generation int) (*OpenCodeServer, bool) {
	if pool == nil {
		return nil, true // An external server is never stopped by session Close.
	}
	pool.mu.Lock()
	defer pool.mu.Unlock()
	server := pool.current
	current := !pool.shuttingDown && server != nil && !server.retired && !server.exitedAlready() && server.generation == generation && server.URL == p.baseURL
	return server, current
}

// A proof uses one immutable transport, never the session's replacement server halfway through.
// Reference a657c855: opencode/v2/session.ts:829–862 and opencode-agent.ts:5186.
type openCodeIdleProbe struct {
	baseURL string
	client  *http.Client
}

type openCodeIdleSession struct {
	ID, ParentID string
	Location     struct{ Directory string }
}

func (p openCodeIdleProbe) familyIdle(ctx context.Context, sessionID, directory string) (bool, error) {
	active, err := p.active(ctx)
	if err != nil {
		return false, err
	}
	var root openCodeIdleSession
	if err := p.state(ctx, "/api/session/"+url.PathEscape(sessionID), &root); err != nil {
		return false, err
	}
	if root.ID != sessionID || root.Location.Directory != directory {
		return false, fmt.Errorf("OpenCode root inventory is incomplete")
	}
	family := []openCodeIdleSession{root}
	seen := map[string]openCodeIdleSession{sessionID: root}
	childCounts := map[string]int{}
	pagesLeft := 1024
	for i := 0; i < len(family); i++ {
		owner := family[i]
		if _, busy := active[owner.ID]; busy {
			return false, nil
		}
		for _, kind := range []string{"inbox", "permission", "form"} {
			var pending []json.RawMessage
			if err := p.state(ctx, "/api/session/"+url.PathEscape(owner.ID)+"/"+kind, &pending); err != nil {
				return false, err
			}
			if pending == nil {
				return false, fmt.Errorf("OpenCode %s inventory is incomplete", kind)
			}
			if len(pending) != 0 {
				return false, nil
			}
		}
		children, err := p.children(ctx, owner.ID, &pagesLeft)
		if err != nil {
			return false, err
		}
		childCounts[owner.ID] = len(children)
		for _, child := range children {
			if _, exists := seen[child.ID]; exists {
				return false, fmt.Errorf("OpenCode family ownership is ambiguous")
			}
			seen[child.ID] = child
			family = append(family, child)
			if len(family) > 1024 {
				return false, fmt.Errorf("OpenCode family inventory exceeds proof budget")
			}
		}
	}
	directories := map[string]bool{}
	for _, owner := range family {
		directory := owner.Location.Directory
		if directories[directory] {
			continue
		}
		directories[directory] = true
		var shells struct {
			Location struct{ Directory string }
			Data     []struct{ ID, Status string }
		}
		if err := p.read(ctx, "/api/shell?directory="+url.QueryEscape(directory), &shells); err != nil {
			return false, err
		}
		if shells.Data == nil || shells.Location.Directory != directory {
			return false, fmt.Errorf("OpenCode shell inventory is incomplete")
		}
		for _, shell := range shells.Data {
			if shell.ID == "" || shell.Status != "exited" {
				return false, nil
			}
		}
	}
	for _, owner := range family {
		var current openCodeIdleSession
		if err := p.state(ctx, "/api/session/"+url.PathEscape(owner.ID), &current); err != nil {
			return false, err
		}
		if current != owner {
			return false, fmt.Errorf("OpenCode family ownership changed during proof")
		}
		children, err := p.children(ctx, owner.ID, &pagesLeft)
		if err != nil {
			return false, err
		}
		if len(children) != childCounts[owner.ID] {
			return false, fmt.Errorf("OpenCode family changed during proof")
		}
		for _, child := range children {
			if seen[child.ID] != child {
				return false, fmt.Errorf("OpenCode family changed during proof")
			}
		}
	}
	// Activity can start while the family and shell inventories are read. This remains a probe,
	// not a native lock, but never approve an execution that the closing snapshot can see.
	active, err = p.active(ctx)
	if err != nil {
		return false, err
	}
	for _, owner := range family {
		if _, busy := active[owner.ID]; busy {
			return false, nil
		}
	}
	return true, nil
}

func (p openCodeIdleProbe) children(ctx context.Context, owner string, pagesLeft *int) ([]openCodeIdleSession, error) {
	var children []openCodeIdleSession
	seen, cursors := map[string]bool{}, map[string]bool{}
	cursor := ""
	for {
		if *pagesLeft == 0 {
			return nil, fmt.Errorf("OpenCode family inventory exceeds proof budget")
		}
		*pagesLeft -= 1
		query := url.Values{"limit": {"100"}}
		if cursor == "" {
			query.Set("parentID", owner)
		} else {
			query.Set("cursor", cursor)
		}
		var page struct {
			Data   []openCodeIdleSession
			Cursor *struct{ Next string }
		}
		if err := p.read(ctx, "/api/session?"+query.Encode(), &page); err != nil {
			return nil, err
		}
		if page.Data == nil || page.Cursor == nil {
			return nil, fmt.Errorf("OpenCode family inventory is incomplete")
		}
		for _, child := range page.Data {
			if child.ID == "" || child.ParentID != owner || child.Location.Directory == "" || seen[child.ID] {
				return nil, fmt.Errorf("OpenCode family ownership is ambiguous")
			}
			seen[child.ID] = true
			children = append(children, child)
			if len(children) > 1024 {
				return nil, fmt.Errorf("OpenCode family inventory exceeds proof budget")
			}
		}
		cursor = page.Cursor.Next
		if cursor == "" {
			return children, nil
		}
		if cursors[cursor] {
			return nil, fmt.Errorf("OpenCode family cursor repeated")
		}
		cursors[cursor] = true
	}
}

func (p openCodeIdleProbe) active(ctx context.Context) (map[string]map[string]json.RawMessage, error) {
	var active map[string]map[string]json.RawMessage
	if err := p.state(ctx, "/api/session/active", &active); err != nil {
		return nil, err
	}
	if active == nil {
		return nil, fmt.Errorf("OpenCode active inventory is incomplete")
	}
	for id, execution := range active {
		if id == "" || execution == nil {
			return nil, fmt.Errorf("OpenCode active inventory is incomplete")
		}
	}
	return active, nil
}

func (p openCodeIdleProbe) state(ctx context.Context, path string, out any) error {
	var raw json.RawMessage
	if err := p.read(ctx, path, &raw); err != nil {
		return err
	}
	var envelope struct{ Data json.RawMessage }
	if len(raw) > 0 && raw[0] == '{' {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return err
		}
		if envelope.Data != nil {
			raw = envelope.Data
		}
	}
	return json.Unmarshal(raw, out)
}

func (p openCodeIdleProbe) read(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("OpenCode idle inventory: %s", resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}
