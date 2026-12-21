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
	return &openCodeSessionContext{variables: variables, sessions: make(map[string]bool), keys: make(map[string]bool)}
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
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.released {
		return fmt.Errorf("OpenCode session context is released")
	}
	if err := s.claimOpenCodeContext(scope, s.sessionID); err != nil {
		return err
	}
	if err := s.putOpenCodeContext(ctx, s.sessionID, scope.variables); err != nil {
		return err
	}
	for id := range scope.sessions {
		if id != s.sessionID {
			if err := s.claimOpenCodeContext(scope, id); err != nil {
				return err
			}
			if err := s.putOpenCodeContext(ctx, id, scope.variables); err != nil {
				return err
			}
		}
	}
	return nil
}

// scope.mu serializes binding, reconnect and close, so a delayed event cannot
// reinstall identity after its owner closes.
func (s *OpenCodeSession) claimOpenCodeContext(scope *openCodeSessionContext, id string) error {
	key := s.baseURL + "\x00" + id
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

func (s *OpenCodeSession) putOpenCodeContext(ctx context.Context, id string, variables map[string]string) error {
	return s.putOpenCodeV2(ctx, "/api/session/"+url.PathEscape(id)+"/environment", map[string]any{"variables": variables})
}

func (s *OpenCodeSession) adoptOpenCodeContext(ctx context.Context, id, parent string) error {
	scope := s.sessionContext
	if scope == nil || id == "" || parent == "" {
		return nil
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if scope.released || !scope.sessions[parent] || scope.sessions[id] {
		return nil
	}
	if err := s.claimOpenCodeContext(scope, id); err != nil {
		return err
	}
	return s.putOpenCodeContext(ctx, id, scope.variables)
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
		key := s.baseURL + "\x00" + id
		openCodeContexts.Lock()
		owned := openCodeContexts.owners[key] == scope
		openCodeContexts.Unlock()
		if !owned {
			continue
		}
		if err := s.putOpenCodeContext(ctx, id, baseline); err != nil && firstErr == nil {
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
	return firstErr
}
