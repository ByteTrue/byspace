package providers

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Wire shapes are pinned to reference a657c855, opencode/v2/session.ts:829–862
// and opencode-agent.ts:5186. No provider process or user state is involved.
func newOpenCodeIdlePeer(t *testing.T, replies map[string]string, onRead func(http.ResponseWriter, *http.Request) bool) *OpenCodeSession {
	t.Helper()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("idle proof sent %s %s", r.Method, r.URL)
			http.Error(w, "read only", http.StatusMethodNotAllowed)
			return
		}
		if onRead != nil && onRead(w, r) {
			return
		}
		key := r.URL.RequestURI()
		if reply, ok := replies[key]; ok {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, reply)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(peer.Close)
	return &OpenCodeSession{
		baseURL: peer.URL, version: 2, httpClient: peer.Client(),
		status: "idle", sessionID: "root", cwd: "/repo",
		pendingPermissions: map[string]*openCodePending{},
	}
}

func openCodeIdleReplies() map[string]string {
	return map[string]string{
		"/api/session/active":                        `{"data":{}}`,
		"/api/session/root":                          `{"data":{"id":"root","location":{"directory":"/repo"}}}`,
		"/api/session?limit=100&parentID=root":       `{"data":[],"cursor":{}}`,
		"/api/session/root/inbox":                    `{"data":[]}`,
		"/api/session/root/permission":               `{"data":[]}`,
		"/api/session/root/form":                     `{"data":[]}`,
		"/api/shell?location%5Bdirectory%5D=%2Frepo": `{"location":{"directory":"/repo"},"data":[]}`,
	}
}

func TestOpenCodeCanStopRuntimeVetoesPaginatedNestedWork(t *testing.T) {
	replies := openCodeIdleReplies()
	replies["/api/session/active"] = `{"data":{"nested":{"type":"running"}}}`
	replies["/api/session?limit=100&parentID=root"] = `{"data":[],"cursor":{"next":"second"}}`
	replies["/api/session?cursor=second&limit=100"] = `{"data":[{"id":"child","parentID":"root","location":{"directory":"/child"}}],"cursor":{}}`
	replies["/api/session/child/inbox"] = `{"data":[]}`
	replies["/api/session/child/permission"] = `{"data":[]}`
	replies["/api/session/child/form"] = `{"data":[]}`
	replies["/api/session?limit=100&parentID=child"] = `{"data":[{"id":"nested","parentID":"child","location":{"directory":"/nested"}}],"cursor":{}}`
	s := newOpenCodeIdlePeer(t, replies, nil)
	if ok, err := s.CanStopRuntime(context.Background()); err != nil || ok {
		t.Fatalf("nested active work = %t, %v; want false, nil", ok, err)
	}
}

func TestOpenCodeCanStopRuntimeRequiresSettledFamily(t *testing.T) {
	for _, tc := range []struct {
		name, path, reply string
		wantIdle          bool
	}{
		{name: "own active turn", path: "/api/session/active", reply: `{"data":{"root":{"type":"running"}}}`},
		{name: "own pending permission", path: "/api/session/root/permission", reply: `{"data":[{"id":"approval","sessionID":"root"}]}`},
		{name: "known idle family", wantIdle: true},
		{name: "nested inbox", path: "/api/session/nested/inbox", reply: `{"data":[{"id":"report","sessionID":"nested"}]}`},
		{name: "nested permission", path: "/api/session/nested/permission", reply: `{"data":[{"id":"approval","sessionID":"nested"}]}`},
		{name: "nested form", path: "/api/session/nested/form", reply: `{"data":[{"id":"question","sessionID":"nested"}]}`},
		{name: "root shell without session metadata", path: "/api/shell?location%5Bdirectory%5D=%2Frepo", reply: `{"location":{"directory":"/repo"},"data":[{"id":"shell","status":"running","metadata":{}}]}`},
		{name: "descendant directory shell", path: "/api/shell?location%5Bdirectory%5D=%2Fnested", reply: `{"location":{"directory":"/nested"},"data":[{"id":"shell","status":"running"}]}`},
		{name: "exited shell", path: "/api/shell?location%5Bdirectory%5D=%2Fnested", reply: `{"location":{"directory":"/nested"},"data":[{"id":"shell","status":"exited"}]}`, wantIdle: true},
		{name: "direct inbox array", path: "/api/session/nested/inbox", reply: `[]`, wantIdle: true},
		{name: "unrelated shared server work", path: "/api/session/active", reply: `{"data":{"unrelated":{"type":"running"}}}`, wantIdle: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := openCodeIdleFamilyReplies()
			if tc.path != "" {
				replies[tc.path] = tc.reply
			}
			s := newOpenCodeIdlePeer(t, replies, nil)
			ok, err := s.CanStopRuntime(context.Background())
			if err != nil || ok != tc.wantIdle {
				t.Fatalf("CanStopRuntime = %t, %v; want %t, nil", ok, err, tc.wantIdle)
			}
		})
	}
}

func openCodeIdleFamilyReplies() map[string]string {
	replies := openCodeIdleReplies()
	replies["/api/session?limit=100&parentID=root"] = `{"data":[],"cursor":{"next":"second"}}`
	replies["/api/session?cursor=second&limit=100"] = `{"data":[{"id":"child","parentID":"root","location":{"directory":"/child"}}],"cursor":{}}`
	replies["/api/session?limit=100&parentID=child"] = `{"data":[{"id":"nested","parentID":"child","location":{"directory":"/nested"}}],"cursor":{}}`
	replies["/api/session?limit=100&parentID=nested"] = `{"data":[],"cursor":{}}`
	for _, owner := range []string{"child", "nested"} {
		for _, kind := range []string{"inbox", "permission", "form"} {
			replies["/api/session/"+owner+"/"+kind] = `{"data":[]}`
		}
		replies["/api/session/"+owner] = strings.ReplaceAll(`{"data":{"id":"OWNER","parentID":"PARENT","location":{"directory":"/OWNER"}}}`, "OWNER", owner)
		parent := "root"
		if owner == "nested" {
			parent = "child"
		}
		replies["/api/session/"+owner] = strings.ReplaceAll(replies["/api/session/"+owner], "PARENT", parent)
		replies["/api/shell?location%5Bdirectory%5D=%2F"+owner] = strings.ReplaceAll(`{"location":{"directory":"/OWNER"},"data":[]}`, "OWNER", owner)
	}
	return replies
}

func TestOpenCodeCanStopRuntimeRejectsUnprovenInventory(t *testing.T) {
	for _, tc := range []struct{ name, path, reply string }{
		{"malformed active entry", "/api/session/active", `{"data":{"error":"unavailable"}}`},
		{"missing active map", "/api/session/active", `{"data":null}`},
		{"missing list", "/api/session?limit=100&parentID=root", `{"cursor":{}}`},
		{"missing cursor", "/api/session?limit=100&parentID=root", `{"data":[]}`},
		{"wrong list shape", "/api/session?limit=100&parentID=root", `{"data":{},"cursor":{}}`},
		{"repeated cursor", "/api/session?cursor=second&limit=100", `{"data":[],"cursor":{"next":"second"}}`},
		{"cycle", "/api/session?limit=100&parentID=nested", `{"data":[{"id":"root","parentID":"nested","location":{"directory":"/repo"}}],"cursor":{}}`},
		{"foreign child", "/api/session?cursor=second&limit=100", `{"data":[{"id":"child","parentID":"foreign","location":{"directory":"/child"}}],"cursor":{}}`},
		{"duplicate child", "/api/session?cursor=second&limit=100", `{"data":[{"id":"child","parentID":"root","location":{"directory":"/child"}},{"id":"child","parentID":"root","location":{"directory":"/child"}}],"cursor":{}}`},
		{"missing directory", "/api/session?cursor=second&limit=100", `{"data":[{"id":"child","parentID":"root"}],"cursor":{}}`},
		{"missing inbox", "/api/session/nested/inbox", `{"data":null}`},
		{"missing permissions", "/api/session/nested/permission", `{}`},
		{"missing forms", "/api/session/nested/form", `null`},
		{"missing shells", "/api/shell?location%5Bdirectory%5D=%2Fnested", `{"location":{"directory":"/nested"}}`},
		{"foreign shell directory", "/api/shell?location%5Bdirectory%5D=%2Fnested", `{"location":{"directory":"/foreign"},"data":[]}`},
		{"unknown shell status", "/api/shell?location%5Bdirectory%5D=%2Fnested", `{"location":{"directory":"/nested"},"data":[{"id":"shell","status":"unknown"}]}`},
		{"invalid JSON", "/api/session/nested/inbox", `{`},
		{"root moved", "/api/session/root", `{"data":{"id":"root","location":{"directory":"/other"}}}`},
		{"child reparented", "/api/session/child", `{"data":{"id":"child","parentID":"foreign","location":{"directory":"/child"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replies := openCodeIdleFamilyReplies()
			replies[tc.path] = tc.reply
			s := newOpenCodeIdlePeer(t, replies, nil)
			if ok, _ := s.CanStopRuntime(context.Background()); ok {
				t.Fatal("incomplete or ambiguous native inventory was accepted")
			}
		})
	}
}

func TestOpenCodeCanStopRuntimeInventoryFailureAndCancellation(t *testing.T) {
	for _, cancelRequest := range []bool{false, true} {
		t.Run(fmt.Sprint("cancel=", cancelRequest), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s := newOpenCodeIdlePeer(t, openCodeIdleFamilyReplies(), func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/api/session/nested/inbox" {
					return false
				}
				if cancelRequest {
					cancel()
					<-r.Context().Done()
				} else {
					http.Error(w, "inventory unavailable", http.StatusServiceUnavailable)
				}
				return true
			})
			if ok, err := s.CanStopRuntime(ctx); ok || err == nil {
				t.Fatalf("failed inventory = %t, %v; want false and error", ok, err)
			} else if cancelRequest && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation error = %v", err)
			}
		})
	}
}

func TestOpenCodeCanStopRuntimeRejectsChangedLocalOwner(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*OpenCodeSession)
	}{
		{"generation", func(s *OpenCodeSession) { s.serverGeneration++ }},
		{"stream recovery", func(s *OpenCodeSession) { s.streamGeneration++ }},
		{"completed intervening turn", func(s *OpenCodeSession) { s.turnCounter++ }},
		{"endpoint", func(s *OpenCodeSession) { s.baseURL += "/replacement" }},
		{"transport", func(s *OpenCodeSession) { s.httpClient = &http.Client{} }},
		{"terminal error", func(s *OpenCodeSession) { s.terminalErr = errors.New("disconnected") }},
		{"pool changed", func(s *OpenCodeSession) { s.pool = &OpenCodePool{} }},
		{"local pending permission", func(s *OpenCodeSession) { s.pendingPermissions["new"] = &openCodePending{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			s := newOpenCodeIdlePeer(t, openCodeIdleReplies(), func(_ http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/shell" {
					close(entered)
					<-release
				}
				return false
			})
			changed := make(chan struct{})
			go func() {
				select {
				case <-entered:
					s.mu.Lock()
					tc.change(s)
					s.mu.Unlock()
				case <-time.After(5 * time.Second):
					t.Error("idle proof never reached shell inventory")
				}
				close(release)
				close(changed)
			}()
			ok, err := s.CanStopRuntime(context.Background())
			<-changed
			if ok {
				t.Fatalf("changed owner accepted: %t, %v", ok, err)
			}
		})
	}
}

func TestOpenCodeCanStopRuntimeRejectsUnknownLocalRuntime(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(*OpenCodeSession)
	}{
		{"unsupported version", func(s *OpenCodeSession) { s.version = 1 }},
		{"terminal error", func(s *OpenCodeSession) { s.terminalErr = errors.New("disconnected") }},
		{"running turn", func(s *OpenCodeSession) { s.activeTurnID = "turn" }},
		{"submitting prompt", func(s *OpenCodeSession) { s.v2Execution.submitting = true }},
		{"verifying replacement", func(s *OpenCodeSession) { s.v2Execution.verify = true }},
		{"interrupt in progress", func(s *OpenCodeSession) { s.v2Execution.stopping = make(chan struct{}) }},
		{"unreconciled terminal", func(s *OpenCodeSession) { s.v2Execution.pending = &openCodeTerminal{} }},
		{"dedicated MCP helper", func(s *OpenCodeSession) { s.ownedPool = &OpenCodePool{} }},
		{"direct process handle", func(s *OpenCodeSession) { s.cmd = &exec.Cmd{} }},
		{"retired owner", func(s *OpenCodeSession) {
			s.pool = &OpenCodePool{current: &OpenCodeServer{URL: s.baseURL, retired: true}}
		}},
		{"exited owner", func(s *OpenCodeSession) {
			s.pool = &OpenCodePool{current: &OpenCodeServer{URL: s.baseURL, hasExited: true}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newOpenCodeIdlePeer(t, nil, func(_ http.ResponseWriter, r *http.Request) bool {
				t.Errorf("unproven runtime sent %s", r.URL)
				return true
			})
			tc.setup(s)
			if ok, _ := s.CanStopRuntime(context.Background()); ok {
				t.Fatal("unproven local runtime was accepted")
			}
		})
	}
}

func TestOpenCodeCanStopRuntimeBoundsFreshCursors(t *testing.T) {
	pages := 0
	s := newOpenCodeIdlePeer(t, openCodeIdleReplies(), func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/session" {
			return false
		}
		pages++
		fmt.Fprintf(w, `{"data":[],"cursor":{"next":"page-%d"}}`, pages)
		return true
	})
	if ok, err := s.CanStopRuntime(context.Background()); ok || err == nil {
		t.Fatalf("unbounded pagination = %t, %v", ok, err)
	}
	if pages > 1024 {
		t.Fatalf("read %d pages beyond the proof budget", pages)
	}
}

func TestOpenCodeCanStopRuntimeRechecksNativeActivity(t *testing.T) {
	reads := 0
	s := newOpenCodeIdlePeer(t, openCodeIdleReplies(), func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/session/active" {
			return false
		}
		reads++
		if reads == 1 {
			return false
		}
		fmt.Fprint(w, `{"data":{"root":{"type":"running"}}}`)
		return true
	})
	if ok, err := s.CanStopRuntime(context.Background()); ok || err != nil {
		t.Fatalf("new native activity = %t, %v", ok, err)
	}
}

func TestOpenCodeCanStopRuntimeRejectsExpandedNativeFamily(t *testing.T) {
	reads := 0
	s := newOpenCodeIdlePeer(t, openCodeIdleReplies(), func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/api/session" {
			return false
		}
		reads++
		if reads == 1 {
			return false
		}
		fmt.Fprint(w, `{"data":[{"id":"new-child","parentID":"root","location":{"directory":"/child"}}],"cursor":{}}`)
		return true
	})
	if ok, err := s.CanStopRuntime(context.Background()); ok {
		t.Fatalf("expanded native family accepted: %t, %v", ok, err)
	}
}

func TestOpenCodeCanStopRuntimeRejectsReplacedPoolOwner(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	s := newOpenCodeIdlePeer(t, openCodeIdleReplies(), func(_ http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/shell" {
			close(entered)
			<-release
		}
		return false
	})
	pool := &OpenCodePool{current: &OpenCodeServer{URL: s.baseURL}}
	s.pool = pool
	changed := make(chan struct{})
	go func() {
		select {
		case <-entered:
			pool.mu.Lock()
			pool.current = &OpenCodeServer{URL: s.baseURL}
			pool.mu.Unlock()
		case <-time.After(5 * time.Second):
			t.Error("idle proof never reached shell inventory")
		}
		close(release)
		close(changed)
	}()
	ok, err := s.CanStopRuntime(context.Background())
	<-changed
	if ok {
		t.Fatalf("replacement pool owner accepted: %t, %v", ok, err)
	}
}

func TestOpenCodeIdleCollectionLeavesSharedPeerRunning(t *testing.T) {
	replies := openCodeIdleReplies()
	replies["/api/session/active"] = `{"data":{"unrelated":{"type":"running"}}}`
	s := newOpenCodeIdlePeer(t, replies, nil)
	s.pool = &OpenCodePool{current: &OpenCodeServer{URL: s.baseURL}}
	if ok, err := s.CanStopRuntime(context.Background()); !ok || err != nil {
		t.Fatalf("shared idle session = %t, %v", ok, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := s.httpClient.Get(s.baseURL + "/api/session/active")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("shared peer stopped after Close: %s", resp.Status)
	}
}
