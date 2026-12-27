package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/webui"
)

type nativeJobsPeerState struct {
	Running  bool `json:"running"`
	FailList bool `json:"failList"`
	FailStop bool `json:"failStop"`
}

type nativeJobsHTTPFixture struct {
	server      *Server
	agentID     string
	workspaceID string
	mu          sync.Mutex
	state       nativeJobsPeerState
	pauseList   <-chan struct{}
	listEntered chan<- struct{}
	stopCalls   int
}

// The native peer is a real, test-owned loopback HTTP service. It never invokes a provider
// executable, reaches an account, or inherits a server URL or credential from the environment.
func newNativeJobsHTTPFixture(t *testing.T, ui *webui.Handler) *nativeJobsHTTPFixture {
	t.Helper()
	f := &nativeJobsHTTPFixture{agentID: "native-jobs-http", state: nativeJobsPeerState{Running: true, FailStop: true}}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/event" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/api/shell" && r.Method == http.MethodGet {
			f.mu.Lock()
			pause, entered := f.pauseList, f.listEntered
			f.pauseList, f.listEntered = nil, nil
			f.mu.Unlock()
			if pause != nil {
				entered <- struct{}{}
				select {
				case <-pause:
				case <-r.Context().Done():
					return
				}
			}
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /api/shell":
			if f.state.FailList {
				http.Error(w, "controlled inventory failure", http.StatusServiceUnavailable)
				return
			}
			rows := []any{
				map[string]any{"id": "read-only", "command": "native-read-only", "description": "Read-only native work", "status": "running", "canStop": false, "metadata": map[string]any{"sessionID": "owned"}},
				map[string]any{"id": "foreign", "command": "foreign-work", "status": "running", "metadata": map[string]any{"sessionID": "foreign"}},
			}
			if f.state.Running {
				rows = append(rows, map[string]any{"id": "shell", "command": "native-build", "description": "Native build", "status": "running", "metadata": map[string]any{"sessionID": "owned"}})
			}
			_ = json.NewEncoder(w).Encode(rows)
		case "DELETE /api/shell/shell":
			f.stopCalls++
			if f.state.FailStop {
				http.Error(w, "controlled stop failure", http.StatusConflict)
				return
			}
			f.state.Running = false
			w.WriteHeader(http.StatusNoContent)
		case "GET /api/permission":
			_ = json.NewEncoder(w).Encode([]any{})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(peer.Close)
	t.Setenv("OPENCODE_SERVER_PASSWORD", "")
	home, cwd := t.TempDir(), t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", WebUI: ui}))
	if err != nil {
		t.Fatal(err)
	}
	f.server = srv
	t.Cleanup(func() { _ = srv.Close() })
	ws := idleTestWorkspace(t, srv, cwd)
	f.workspaceID = ws.WorkspaceID
	if err := srv.store.UpsertProject(store.ProjectRecord{ProjectID: ws.ProjectID, RootPath: cwd, Kind: "non_git", DisplayName: "Native jobs fixture"}); err != nil {
		t.Fatal(err)
	}
	rec := idleTestAgentRecord(ws, f.agentID, "opencode", time.Now())
	title := "Native jobs fixture"
	rec.Title = &title
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	session, err := providers.StartOpenCodeSession(providers.LaunchConfig{Provider: "opencode", Cwd: cwd, HomeDir: home, SessionHandle: "owned"}, peer.URL)
	if err != nil {
		t.Fatal(err)
	}
	srv.agents[rec.ID] = &managedAgent{record: rec, session: session}
	return f
}

func TestNativeJobsRPCStopFailureAndSuccess(t *testing.T) {
	f := newNativeJobsHTTPFixture(t, nil)
	call := func(task string) map[string]any {
		t.Helper()
		sink := &recordingSink{}
		f.server.SetSinkPermissions(sink, []string{"workspace.read", "workspace.write"})
		raw, _ := json.Marshal(map[string]any{"type": "agent.pi.manage_background_terminal.request", "requestId": "r", "agentId": f.agentID, "taskId": task})
		f.server.handleSessionMessage(t.Context(), sink, raw)
		var envelope struct {
			Message struct {
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if len(sink.texts) != 1 {
			t.Fatal(sink.texts)
		}
		if err := json.Unmarshal([]byte(sink.texts[0]), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Message.Payload
	}
	if result := call(""); result["error"] != nil || len(result["tasks"].([]any)) != 2 {
		t.Fatal(result)
	}
	if result := call("shell"); result["error"] == nil {
		t.Fatal("failed native request acknowledged success")
	}
	f.mu.Lock()
	f.state.FailStop = false
	f.mu.Unlock()
	if result := call("shell"); result["error"] != nil || len(result["tasks"].([]any)) != 1 {
		t.Fatal(result)
	}
	if result := call("shell"); result["error"] == nil {
		t.Fatal("terminal native job remained stoppable")
	}
	if result := call("read-only"); result["error"] == nil {
		t.Fatal("read-only job became stoppable")
	}
	if result := call("foreign"); result["error"] == nil {
		t.Fatal("foreign job became stoppable")
	}
}

func TestNativeJobsRPCRechecksWriteAccessAfterInventory(t *testing.T) {
	f := newNativeJobsHTTPFixture(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	f.mu.Lock()
	f.listEntered = entered
	f.pauseList = release
	f.mu.Unlock()
	sink := &recordingSink{}
	f.server.SetSinkPermissions(sink, []string{"workspace.read", "workspace.write"})
	raw, _ := json.Marshal(map[string]any{"type": "agent.pi.manage_background_terminal.request", "requestId": "revoked", "agentId": f.agentID, "taskId": "shell"})
	done := make(chan struct{})
	go func() { f.server.handleSessionMessage(t.Context(), sink, raw); close(done) }()
	<-entered
	f.server.SetSinkPermissions(sink, []string{"workspace.read"})
	close(release)
	<-done
	if len(sink.texts) != 1 || !strings.Contains(sink.texts[0], "workspace.write") {
		t.Fatal(sink.texts)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopCalls != 0 || !f.state.Running {
		t.Fatal("revoked request reached native stop")
	}
}

// Opt-in fixture ONLY for playwright.native-jobs.config.ts. Ordinary Go tests never start
// a browser or bind a daemon port. The runner supplies absolute paths under its own temp dir.
func TestNativeJobsBrowserFixture(t *testing.T) {
	assets := os.Getenv("BYSPACE_NATIVE_JOBS_BROWSER_ASSETS")
	if assets == "" {
		t.Skip("isolated browser fixture is opt-in")
	}
	ready, stop := os.Getenv("BYSPACE_NATIVE_JOBS_BROWSER_READY"), os.Getenv("BYSPACE_NATIVE_JOBS_BROWSER_STOP")
	for _, path := range []string{assets, ready, stop} {
		if !filepath.IsAbs(path) {
			t.Fatal("browser fixture paths must be absolute")
		}
	}
	if info, err := os.Stat(filepath.Join(assets, "index.html")); err != nil || !info.Mode().IsRegular() {
		t.Fatal("built browser assets are required")
	}
	f := newNativeJobsHTTPFixture(t, webui.NewHandler(assets))
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__fixture/native-jobs" && r.Method == http.MethodPost {
			var state nativeJobsPeerState
			if err := json.NewDecoder(r.Body).Decode(&state); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			f.mu.Lock()
			f.state = state
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		f.server.ServeHTTP(w, r)
	})
	host := httptest.NewServer(handler)
	defer host.Close()
	raw, _ := json.Marshal(map[string]any{"url": host.URL, "serverId": f.server.ServerID(), "agentId": f.agentID, "workspaceId": f.workspaceID})
	if err := os.WriteFile(ready, raw, 0600); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-t.Context().Done():
			return
		case <-ticker.C:
			if _, err := os.Stat(stop); err == nil {
				return
			}
		}
	}
}
