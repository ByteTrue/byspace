package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// OpenCode's environment API replaces the shell environment. Only operational
// variables and non-secret identity cross this boundary; credentials stay out of
// both native session state and descendants. This is attribution, not authority.
type openCodeSessionContext struct {
	mu          sync.Mutex
	keys        map[string]bool
	variables   map[string]string
	transport   *OpenCodeSession
	unsupported *OpenCodeSession
	refresh     chan struct{}
	sessions    map[string]bool
	released    bool
}

var errOpenCodeContextInventoryUnsupported = errors.New("OpenCode child context inventory is unsupported")

var openCodeContexts = struct {
	sync.Mutex
	owners map[string]*openCodeSessionContext
}{owners: make(map[string]*openCodeSessionContext)}

func newOpenCodeSessionContext(cfg LaunchConfig) *openCodeSessionContext {
	variables := make(map[string]string)
	spellings := make(map[string]string)
	agentID := ""
	for _, entry := range cfg.Env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !openCodeContextVariable(key) {
			continue
		}
		canonical := openCodeEnvironmentKey(key)
		if previous, exists := spellings[canonical]; exists {
			delete(variables, previous)
		}
		spellings[canonical] = key
		if canonical == "PWD" {
			value = cfg.Cwd
		}
		variables[key] = value
		if canonical == "BYSPACE_AGENT_ID" {
			agentID = value
		}
	}
	if agentID == "" {
		return nil
	}
	delete(variables, spellings["BYSPACE_AGENT_CWD"])
	variables["BYSPACE_AGENT_CWD"] = cfg.Cwd
	return &openCodeSessionContext{variables: variables, sessions: make(map[string]bool), keys: make(map[string]bool), refresh: make(chan struct{}, 1)}
}

func openCodeEnvironmentKey(key string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(key)
	}
	return key
}

func openCodeContextVariable(key string) bool {
	// Explicit names only: accepting arbitrary *_HOME, LC_* or provider-prefixed
	// variables could copy credentials into native session state.
	switch openCodeEnvironmentKey(key) {
	case "PATH", "PATHEXT", "SYSTEMROOT", "WINDIR", "COMSPEC", "HOME", "USERPROFILE", "USER", "USERNAME", "LOGNAME", "SHELL", "PWD",
		"TMP", "TEMP", "TMPDIR", "LANG", "LANGUAGE", "LC_ALL", "LC_COLLATE", "LC_CTYPE", "LC_MESSAGES", "LC_MONETARY", "LC_NUMERIC", "LC_TIME", "TERM", "COLORTERM",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
		"GOPATH", "GOROOT", "GOTOOLDIR", "CARGO_HOME", "RUSTUP_HOME", "JAVA_HOME", "JDK_HOME", "SDKROOT", "DEVELOPER_DIR", "ANDROID_HOME", "ANDROID_SDK_ROOT", "ANDROID_NDK_HOME", "VIRTUAL_ENV", "CONDA_PREFIX", "NVM_DIR", "PNPM_HOME", "BUN_INSTALL",
		"NO_PROXY", "no_proxy", "BYSPACE_HOME", "BYSPACE_HOST", "BYSPACE_AGENT_ID", "BYSPACE_AGENT_CWD":
		return true
	}
	return false
}

func validateExternalOpenCodeEnvironment(env []string) error {
	baseline := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		baseline[openCodeEnvironmentKey(key)] = value
	}
	var incompatible []string
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch openCodeEnvironmentKey(key) {
		case "OPENCODE_SERVER_URL", "OPENCODE_SERVER_PASSWORD", "BYSPACE_AGENT_CREDENTIAL", "BYSPACE_SUBAGENT_REPORT_TOKEN", "BYSPACE_SUBAGENT_REPORT_URL":
			continue
		}
		if !openCodeContextVariable(key) && baseline[openCodeEnvironmentKey(key)] != value {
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
	if id == "" || parent == "" {
		return nil
	}
	return s.adoptOpenCodeContextFrom(ctx, id, parent, nil)
}

func (s *OpenCodeSession) adoptOpenCodeContextFrom(ctx context.Context, id, parent string, transport *OpenCodeSession) error {
	scope := s.sessionContext
	if scope == nil {
		return nil
	}
	scope.mu.Lock()
	defer scope.mu.Unlock()
	if transport != nil && (scope.released || scope.transport != transport) {
		return context.Canceled
	}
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
		for attempt := 0; attempt < 3 && ctx.Err() == nil; attempt++ {
			err := s.recoverOpenCodeChildContexts(ctx)
			if err == nil || err == context.Canceled {
				break
			}
			s.mu.Lock()
			if !s.closed {
				s.lastError = err.Error()
			}
			s.mu.Unlock()
			if attempt == 2 || errors.Is(err, errOpenCodeContextInventoryUnsupported) {
				break
			}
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
	scope := s.sessionContext
	scope.mu.Lock()
	transport := scope.transport
	released := scope.released
	unsupported := scope.unsupported
	scope.mu.Unlock()
	if released || transport == nil {
		return context.Canceled
	}
	if unsupported != nil && unsupported.baseURL == transport.baseURL && unsupported.httpClient == transport.httpClient {
		return errOpenCodeContextInventoryUnsupported
	}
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
			if err := readOpenCodeContextPage(ctx, transport, query, &page); err != nil {
				if errors.Is(err, errOpenCodeContextInventoryUnsupported) {
					scope.mu.Lock()
					if scope.transport == transport {
						scope.unsupported = transport
					}
					scope.mu.Unlock()
				}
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
				if err := s.adoptOpenCodeContextFrom(ctx, child.ID, parent, transport); err != nil {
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

func readOpenCodeContextPage(ctx context.Context, transport *OpenCodeSession, query url.Values, page any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, transport.baseURL+"/api/session?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	resp, err := transport.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return fmt.Errorf("%w: %s", errOpenCodeContextInventoryUnsupported, resp.Status)
	case http.StatusOK:
		return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(page)
	default:
		return fmt.Errorf("OpenCode child context inventory: %s", resp.Status)
	}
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
		canonical := openCodeEnvironmentKey(key)
		if canonical != "BYSPACE_AGENT_ID" && canonical != "BYSPACE_AGENT_CWD" {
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
