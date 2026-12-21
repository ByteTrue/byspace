package providers

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// OpenCode's environment API replaces the shell environment. Only operational
// variables and non-secret identity cross this boundary; credentials stay out of
// both native session state and descendants. This is attribution, not authority.
type openCodeSessionContext struct {
	mu        sync.Mutex
	keys      map[string]bool
	variables map[string]string
	transport *OpenCodeSession
	refresh   chan struct{}
	sessions  map[string]bool
	released  bool
}

var openCodeContexts = struct {
	sync.Mutex
	owners map[string]*openCodeSessionContext
}{owners: make(map[string]*openCodeSessionContext)}

func newOpenCodeSessionContext(cfg LaunchConfig) *openCodeSessionContext {
	variables := make(map[string]string)
	for _, entry := range cfg.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if openCodeContextVariable(key) {
			variables[strings.ToUpper(key)] = value
		}
	}
	if variables["BYSPACE_AGENT_ID"] == "" {
		return nil
	}
	variables["BYSPACE_AGENT_CWD"] = cfg.Cwd
	return &openCodeSessionContext{variables: variables, sessions: make(map[string]bool), keys: make(map[string]bool), refresh: make(chan struct{}, 1)}
}

func openCodeContextVariable(key string) bool {
	switch strings.ToUpper(key) {
	case "PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "COMSPEC", "HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "LANG", "LC_ALL", "TERM", "BYSPACE_HOME", "BYSPACE_HOST", "BYSPACE_AGENT_ID", "BYSPACE_AGENT_CWD":
		return true
	}
	return false
}

func validateExternalOpenCodeEnvironment(env []string) error {
	baseline := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		baseline[strings.ToUpper(key)] = value
	}
	var incompatible []string
	for key, value := range openCodePoolEnv(env) {
		switch strings.ToUpper(key) {
		case "OPENCODE_SERVER_URL", "OPENCODE_SERVER_PASSWORD":
			continue
		}
		if !openCodeContextVariable(key) && baseline[strings.ToUpper(key)] != value {
			incompatible = append(incompatible, key)
		}
	}
	if len(incompatible) == 0 {
		return nil
	}
	sort.Strings(incompatible)
	return fmt.Errorf("OpenCode external server cannot apply process environment: %s", strings.Join(incompatible, ", "))
}

func (s *OpenCodeSession) bindOpenCodeContext(ctx context.Context) error {
	scope := s.sessionContext
	if scope == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.released {
		return fmt.Errorf("OpenCode session context is released")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	scope.transport = &OpenCodeSession{baseURL: s.baseURL, httpClient: s.httpClient}
	s.mu.Unlock()
	if err := s.claimOpenCodeContext(scope, s.sessionID); err != nil {
		return err
	}
	if err := s.putOpenCodeContext(ctx, scope, s.sessionID, scope.variables); err != nil {
		return err
	}
	// Discovery, not the cached roster, decides which descendants still exist.
	// A deleted child must not block the event stream before inventory can run.
	for id := range scope.sessions {
		if id != s.sessionID {
			scope.sessions[id] = false
		}
	}
	return nil
}

// scope.mu serializes binding, reconnect and close, so a delayed event cannot
// reinstall identity after its owner closes.
func (s *OpenCodeSession) claimOpenCodeContext(scope *openCodeSessionContext, id string) error {
	key := scope.transport.baseURL + "\x00" + id
	openCodeContexts.Lock()
	defer openCodeContexts.Unlock()
	if previous := openCodeContexts.owners[key]; previous != nil && previous != scope {
		return fmt.Errorf("OpenCode native session is already owned by another Agent")
	}
	openCodeContexts.owners[key] = scope
	scope.keys[key] = true
	scope.sessions[id] = true
	return nil
}

func (s *OpenCodeSession) putOpenCodeContext(ctx context.Context, scope *openCodeSessionContext, id string, variables map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return scope.transport.putOpenCodeV2(ctx, "/api/session/"+url.PathEscape(id)+"/environment", map[string]any{"variables": variables})
}

func (s *OpenCodeSession) adoptOpenCodeContext(ctx context.Context, id, parent string) error {
	scope := s.sessionContext
	if scope == nil || id == "" || parent == "" {
		return nil
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.released || scope.sessions[id] {
		return nil
	}
	if !scope.sessions[parent] {
		s.requestOpenCodeContextRecovery()
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, retained := scope.sessions[id]
	if err := s.claimOpenCodeContext(scope, id); err != nil {
		return err
	}
	if err := s.putOpenCodeContext(ctx, scope, id, scope.variables); err != nil {
		if retained {
			// A failed rebind does not erase the earlier successful binding's cleanup.
			scope.sessions[id] = false
			return err
		}
		key := scope.transport.baseURL + "\x00" + id
		openCodeContexts.Lock()
		if openCodeContexts.owners[key] == scope {
			delete(openCodeContexts.owners, key)
		}
		openCodeContexts.Unlock()
		delete(scope.keys, key)
		delete(scope.sessions, id)
		return err
	}
	return nil
}

func (s *OpenCodeSession) requestOpenCodeContextRecovery() {
	if scope := s.sessionContext; scope != nil {
		select {
		case scope.refresh <- struct{}{}:
		default:
		}
	}
}

func (s *OpenCodeSession) maintainOpenCodeContext(ctx context.Context) {
	if s.sessionContext == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.sessionContext.refresh:
		}
		backoff := 100 * time.Millisecond
		for ctx.Err() == nil {
			err := s.recoverOpenCodeChildContexts(ctx)
			if err == nil {
				break
			}
			s.mu.Lock()
			s.lastError = err.Error()
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 2*time.Second)
		}
	}
}

func (s *OpenCodeSession) recoverOpenCodeChildContexts(ctx context.Context) error {
	if s.sessionContext == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s.mu.Lock()
	transport := &OpenCodeSession{baseURL: s.baseURL, httpClient: s.httpClient}
	s.mu.Unlock()
	parents := []string{s.sessionID}
	seen := map[string]bool{s.sessionID: true}
	pages := 0
	for i := 0; i < len(parents); i++ {
		parent := parents[i]
		cursor := ""
		cursors := make(map[string]bool)
		for {
			pages++
			if pages > 256 || len(parents) > 1024 {
				return fmt.Errorf("OpenCode child context inventory exceeds recovery limit")
			}
			query := url.Values{"parentID": {parent}, "limit": {"100"}}
			if cursor != "" {
				query = url.Values{"cursor": {cursor}, "limit": {"100"}}
			}
			var page struct {
				Data   []struct{ ID, ParentID string }
				Cursor *struct{ Next string }
			}
			if err := transport.readV2Session(ctx, "?"+query.Encode(), &page); err != nil {
				return err
			}
			if page.Data == nil || page.Cursor == nil {
				return fmt.Errorf("OpenCode child context inventory is incomplete")
			}
			if len(page.Data) > 100 {
				return fmt.Errorf("OpenCode child context page exceeds recovery limit")
			}
			for _, child := range page.Data {
				if child.ID == "" || child.ParentID != parent || seen[child.ID] {
					continue
				}
				if len(parents) == 1024 {
					return fmt.Errorf("OpenCode child context inventory exceeds recovery limit")
				}
				if err := s.adoptOpenCodeContext(ctx, child.ID, parent); err != nil {
					return err
				}
				seen[child.ID] = true
				parents = append(parents, child.ID)
			}
			cursor = page.Cursor.Next
			if cursor == "" {
				break
			}
			if cursors[cursor] {
				return fmt.Errorf("OpenCode child context inventory repeated cursor")
			}
			cursors[cursor] = true
		}
	}
	return nil
}

func (s *OpenCodeSession) releaseOpenCodeContext() error {
	scope := s.sessionContext
	if scope == nil {
		return nil
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.released {
		return nil
	}
	scope.released = true
	baseline := make(map[string]string, len(scope.variables))
	for key, value := range scope.variables {
		if key != "BYSPACE_AGENT_ID" && key != "BYSPACE_AGENT_CWD" {
			baseline[key] = value
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var firstErr error
	for id := range scope.sessions {
		key := scope.transport.baseURL + "\x00" + id
		openCodeContexts.Lock()
		owned := openCodeContexts.owners[key] == scope
		openCodeContexts.Unlock()
		if !owned {
			continue
		}
		if err := s.putOpenCodeContext(ctx, scope, id, baseline); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	openCodeContexts.Lock()
	for key := range scope.keys {
		if openCodeContexts.owners[key] == scope {
			delete(openCodeContexts.owners, key)
		}
	}
	openCodeContexts.Unlock()
	clear(scope.keys)
	clear(scope.sessions)
	return firstErr
}
