package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The page/cursor contract is from pinned Paseo a657c855, v2/children.ts:331.
// Unknown routes fail instead of teaching the adapter a fictitious native API.
func TestOpenCodeContextRejectsIncompleteAndUnboundedInventory(t *testing.T) {
	oversized := make([]map[string]string, 101)
	for i := range oversized {
		oversized[i] = map[string]string{"id": fmt.Sprintf("child-%d", i), "parentID": "root"}
	}
	largePage, err := json.Marshal(map[string]any{"data": oversized, "cursor": map[string]any{"next": nil}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, page, failure string }{
		{"missing cursor", `{"data":[]}`, "incomplete"},
		{"oversized page", string(largePage), "exceeds recovery limit"},
		{"repeated cursor", `{"data":[],"cursor":{"next":"repeat"}}`, "repeated cursor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var childWrites atomic.Int32
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/event":
					w.(http.Flusher).Flush()
					<-r.Context().Done()
				case r.URL.Path == "/api/session":
					_, _ = w.Write([]byte(tc.page))
				case strings.HasSuffix(r.URL.Path, "/environment"):
					if r.URL.Path != "/api/session/root/environment" {
						childWrites.Add(1)
					}
					w.WriteHeader(http.StatusNoContent)
				default:
					_, _ = w.Write([]byte(`{"data":[]}`))
				}
			}))
			defer peer.Close()
			cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root", Env: []string{"BYSPACE_AGENT_ID=owner"}}
			session, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
			if err != nil {
				t.Fatal(err)
			}
			defer session.Close()
			deadline := time.Now().Add(3 * time.Second)
			for !strings.Contains(session.LastError(), tc.failure) {
				if time.Now().After(deadline) {
					t.Fatalf("invalid inventory was accepted: %q", session.LastError())
				}
				time.Sleep(time.Millisecond)
			}
			if childWrites.Load() != 0 {
				t.Fatal("invalid inventory installed child context")
			}
		})
	}
}

func TestOpenCodeControlInitializationFailureReleasesContext(t *testing.T) {
	for _, handle := range []string{"", "root"} {
		t.Run("resume="+handle, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/event" {
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				}
				if r.URL.Path == "/api/session" && r.Method == http.MethodPost {
					_, _ = w.Write([]byte(`{"data":{"id":"root"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
			}))
			defer peer.Close()
			cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: handle, Env: []string{"BYSPACE_AGENT_ID=owner"}, ProviderOptions: map[string]any{"permission": "unsupported"}}
			failed, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
			if err == nil || failed != nil || !strings.Contains(err.Error(), "permission rules are not supported") {
				t.Fatalf("control error was masked: session=%v, err=%v", failed, err)
			}
			cfg.SessionHandle = "root"
			cfg.ProviderOptions = nil
			session, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
			if err != nil {
				t.Fatalf("failed control setup retained native context: %v", err)
			}
			defer session.Close()
		})
	}
}

func TestOpenCodeFailedChildContextDoesNotRetainOwnership(t *testing.T) {
	var lists atomic.Int32
	retrying := make(chan struct{}, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/event":
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.URL.Path == "/api/session" && r.URL.Query().Get("parentID") == "root" && r.URL.Query().Get("limit") == "100":
			if lists.Add(1) > 1 {
				select {
				case retrying <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"child","parentID":"root"}],"cursor":{"next":null}}`))
		case r.URL.Path == "/api/session/child/environment":
			var body struct{ Variables map[string]string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Variables["BYSPACE_AGENT_ID"] == "owner" {
				http.Error(w, "controlled refusal", http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
		}
	}))
	defer peer.Close()
	cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root", Env: []string{"BYSPACE_AGENT_ID=owner"}}
	root, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	select {
	case <-retrying:
	case <-time.After(3 * time.Second):
		t.Fatal("failed adoption did not settle and retry")
	}
	cfg.SessionHandle, cfg.Env = "child", []string{"BYSPACE_AGENT_ID=replacement"}
	replacement, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatalf("failed child adoption retained ownership: %v", err)
	}
	defer replacement.Close()
}

func TestOpenCodeCloseCancelsStalledChildAdoption(t *testing.T) {
	started := make(chan struct{}, 1)
	var lateWrites atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"session.created\",\"data\":{\"sessionID\":\"stalled\",\"parentID\":\"root\"}}\n\n"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.URL.Path == "/api/session/stalled/environment":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			started <- struct{}{}
			<-r.Context().Done()
		case strings.HasSuffix(r.URL.Path, "/environment"):
			lateWrites.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
		}
	}))
	defer peer.Close()
	cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root", Env: []string{"BYSPACE_AGENT_ID=owner"}}
	session, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("child adoption never started")
	}
	closed := make(chan error, 1)
	go func() { closed <- session.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not cancel the in-flight adoption")
	}
	before := lateWrites.Load()
	session.handleOpenCodeEventContext(context.Background(), map[string]any{
		"type": "session.created", "data": map[string]any{"sessionID": "late", "parentID": "root"},
	})
	if lateWrites.Load() != before {
		t.Fatal("late event rebound a closed scope")
	}
}

func TestOpenCodeContextRetriesFailedInventoryAdoption(t *testing.T) {
	var attempts atomic.Int32
	bound := make(chan struct{}, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case r.URL.Path == "/api/session" && r.URL.Query().Get("parentID") == "root":
			_, _ = w.Write([]byte(`{"data":[{"id":"child","parentID":"root"}],"cursor":{"next":null}}`))
		case r.URL.Path == "/api/session/child/environment":
			if attempts.Add(1) == 1 {
				http.Error(w, "try again", http.StatusServiceUnavailable)
				return
			}
			select {
			case bound <- struct{}{}:
			default:
			}
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/environment"):
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
		}
	}))
	defer peer.Close()
	cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root", Env: []string{"BYSPACE_AGENT_ID=owner"}}
	session, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	select {
	case <-bound:
	case <-time.After(4 * time.Second):
		t.Fatalf("failed adoption was not retried without a new event; attempts=%d", attempts.Load())
	}
}

func TestOpenCodeContextInventoryRecoversResumeAndMissedChildren(t *testing.T) {
	var mu sync.Mutex
	missed := false
	writes := make(chan string, 64)
	streams := make(chan chan struct{}, 8)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			disconnect := make(chan struct{})
			streams <- disconnect
			select {
			case <-disconnect:
			case <-r.Context().Done():
			}
		case r.URL.Path == "/api/session":
			parent, cursor := r.URL.Query().Get("parentID"), r.URL.Query().Get("cursor")
			mu.Lock()
			hasMissed := missed
			mu.Unlock()
			switch {
			case parent == "root":
				if hasMissed {
					_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":"page-two"}}`))
				} else {
					_, _ = w.Write([]byte(`{"data":[{"id":"existing","parentID":"root"},{"id":"foreign","parentID":"other-root"}],"cursor":{"next":"page-two"}}`))
				}
			case cursor == "page-two" && parent == "":
				if hasMissed {
					_, _ = w.Write([]byte(`{"data":[{"id":"missed","parentID":"root"}],"cursor":{"next":null}}`))
				} else {
					_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
				}
			case parent == "existing":
				_, _ = w.Write([]byte(`{"data":[{"id":"grandchild","parentID":"existing"}],"cursor":{"next":null}}`))
			default:
				_, _ = w.Write([]byte(`{"data":[],"cursor":{"next":null}}`))
			}
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/environment"):
			mu.Lock()
			deleted := missed && (strings.Contains(r.URL.Path, "/existing/") || strings.Contains(r.URL.Path, "/grandchild/"))
			mu.Unlock()
			if deleted {
				http.NotFound(w, r)
				return
			}
			var body struct{ Variables map[string]string }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if body.Variables["BYSPACE_AGENT_ID"] == "owner" {
				writes <- strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/environment")
			}
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && (strings.HasSuffix(r.URL.Path, "/permission") || strings.HasSuffix(r.URL.Path, "/form")):
			_, _ = w.Write([]byte(`{"data":[]}`))
		default:
			t.Errorf("unexpected native request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root", Env: []string{"BYSPACE_AGENT_ID=owner"}}
	session, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	waitWrites := func(ids ...string) {
		t.Helper()
		pending := make(map[string]bool)
		for _, id := range ids {
			pending[id] = true
		}
		deadline := time.After(5 * time.Second)
		for len(pending) > 0 {
			select {
			case id := <-writes:
				if id == "foreign" {
					t.Fatal("foreign child adopted")
				}
				delete(pending, id)
			case <-deadline:
				t.Fatalf("native inventory children not bound: %v", pending)
			}
		}
	}
	waitWrites("existing", "grandchild")
	var disconnect chan struct{}
	select {
	case disconnect = <-streams:
	case <-time.After(5 * time.Second):
		t.Fatal("event stream not opened")
	}
	mu.Lock()
	missed = true
	mu.Unlock()
	close(disconnect)
	waitWrites("missed")
	select {
	case id := <-writes:
		if id == "foreign" {
			t.Fatal(fmt.Sprintf("foreign child adopted after reconnect: %s", id))
		}
	default:
	}
}
