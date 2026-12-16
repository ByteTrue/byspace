package providers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

const openCodeForm = `{"id":"frm_1","sessionID":"session-1","title":"Setup","fields":[
 {"type":"string","key":"name","title":"Name","required":true},
 {"type":"multiselect","key":"tools","title":"Name","options":[{"label":"A","value":"a"},{"label":"A, B","value":"ab"},{"label":"C","value":"c"}]},
 {"type":"string","key":"location","options":[{"label":"West","value":"us-west"}]},
 {"type":"boolean","key":"publish"},{"type":"integer","key":"count"},{"type":"number","key":"ratio"}
]}`

func TestOpenCodeV2NativeForm(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/api/session/session-1/form/frm_1/reply" || string(b) != `{"answer":{"count":3,"location":"us-west","name":"X, Y","publish":false,"ratio":1.5,"tools":["ab","c"]}}` {
			t.Errorf("unexpected reply: %s %s %s", r.Method, r.URL.Path, b)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.version, s.baseURL, s.httpClient = 2, server.URL, server.Client()
	var form map[string]any
	if err := json.Unmarshal([]byte(openCodeForm), &form); err != nil {
		t.Fatal(err)
	}
	event := map[string]any{"type": "form.created", "data": map[string]any{"form": form}}
	requested := 0
	s.OnEvent(func(e map[string]any) {
		if e["type"] == "permission_requested" {
			requested++
		}
	})
	s.handleOpenCodeEvent(event)
	s.handleOpenCodeEvent(event)
	pending := s.PendingPermissions()
	if len(pending) != 1 || requested != 1 || pending[0]["kind"] != "question" || pending[0]["title"] != "Setup" {
		t.Fatalf("pending=%v events=%d", pending, requested)
	}
	questions := pending[0]["input"].(map[string]any)["questions"].([]any)
	if len(questions) != 6 || questions[0].(map[string]any)["id"] != "name" || questions[1].(map[string]any)["id"] != "tools" || questions[1].(map[string]any)["multiSelect"] != true {
		t.Fatalf("questions=%v", questions)
	}
	answers := map[string]any{"name": "X, Y", "location": "West", "tools": "A, B, C", "publish": "false", "count": "3.5", "ratio": "1.5"}
	response := map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": answers}}
	if err := s.RespondToPermission("frm_1", response); err == nil || len(s.PendingPermissions()) != 1 {
		t.Fatal("invalid integer must be retryable")
	}
	answers["count"] = "3"
	if err := s.RespondToPermission("frm_1", response); err != nil {
		t.Fatal(err)
	}
	if len(s.PendingPermissions()) != 0 {
		t.Fatal("answered form still pending")
	}
}

func TestOpenCodeV2ConditionalExternalForm(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "POST" || r.URL.Path != "/api/session/session-1/form/frm_link/reply" || string(b) != `{"answer":{"check":true,"count":2,"plan":"team","publish":false,"tools":["git"]}}` {
			t.Errorf("unexpected reply: %s %s %s", r.Method, r.URL.Path, b)
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.version, s.baseURL, s.httpClient = 2, server.URL, server.Client()
	var form map[string]any
	if err := json.Unmarshal([]byte(`{"id":"frm_link","sessionID":"session-1","title":"Setup","fields":[
 {"key":"plan","type":"string","options":[{"label":"Group","value":"team"}]},
 {"key":"publish","type":"boolean","when":[{"key":"plan","op":"eq","value":"team"}]},
 {"key":"count","type":"integer"},
 {"key":"tools","type":"multiselect","options":[{"label":"Git","value":"git"}]},
 {"key":"note","type":"string","required":true,"when":[{"key":"tools","op":"eq","value":"git"},{"key":"publish","op":"eq","value":false},{"key":"count","op":"neq","value":2}]},
 {"key":"reason","type":"string","required":true,"when":[{"key":"note","op":"neq","value":"none"}]},
 {"key":"check","type":"external","title":"Check","url":"https://example.test/step"}] }`), &form); err != nil {
		t.Fatal(err)
	}
	s.handleOpenCodeEvent(map[string]any{"type": "form.created", "data": map[string]any{"form": form}})
	card := s.PendingPermissions()[0]
	questions := card["input"].(map[string]any)["questions"].([]any)
	if len(questions) != 7 || questions[6].(map[string]any)["externalUrl"] != "https://example.test/step" || questions[1].(map[string]any)["when"] == nil {
		t.Fatal(questions)
	}
	answers := map[string]any{"plan": "Group", "publish": "false", "count": "3", "tools": "Git", "check": "true"}
	reply := func() error {
		return s.RespondToPermission("frm_link", map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": answers}})
	}
	if reply() == nil {
		t.Fatal("accepted missing active field")
	}
	answers["count"] = "2"
	answers["note"] = "stale"
	answers["check"] = "false"
	if reply() == nil {
		t.Fatal("accepted negative acknowledgment")
	}
	answers["check"] = "true"
	if err := reply(); err != nil {
		t.Fatal(err)
	}
}

func TestOpenCodeV2ReconnectApprovals(t *testing.T) {
	var streams atomic.Int32
	first := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/event":
			n := streams.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"server.connected\"}\n\n")
			w.(http.Flusher).Flush()
			if n == 1 {
				select {
				case <-first:
				case <-r.Context().Done():
				}
				return
			}
			<-r.Context().Done()
		case "/api/session":
			io.WriteString(w, `{"data":[{"id":"child","parentID":"session-1"},{"id":"other","parentID":"unrelated"}]}`)
		case "/api/session/session-1/form":
			if streams.Load() == 1 {
				fmt.Fprintf(w, `{"data":[%s]}`, openCodeForm)
				return
			}
			io.WriteString(w, `{"data":[]}`)
		case "/api/session/child/permission":
			if streams.Load() > 1 {
				io.WriteString(w, `{"data":[{"sessionID":"child","id":"per_child","action":"edit","resources":["notes.txt"]}]}`)
				return
			}
			io.WriteString(w, `{"data":[]}`)
		case "/api/session/session-1/permission":
			io.WriteString(w, `{"data":[{"sessionID":"other","id":"per_other","action":"read","resources":[]}]}`)
		case "/api/session/child/form":
			io.WriteString(w, `{"data":[]}`)
		case "/api/session/child/permission/per_child/reply":
			b, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || string(b) != `{"decision":"always"}` {
				t.Errorf("reply=%s %s", r.Method, b)
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.version, s.baseURL, s.httpClient = 2, server.URL, server.Client()
	s.status, s.activeTurnID = "idle", ""
	defer s.Close()
	events := make(chan string, 10)
	s.OnEvent(func(e map[string]any) {
		switch e["type"] {
		case "permission_requested":
			events <- "asked:" + openCodeString(e["request"].(map[string]any)["id"])
		case "permission_resolved":
			events <- "resolved:" + openCodeString(e["requestId"])
		}
	})
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("got %s, want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("missing %s", want)
		}
	}
	s.startEventStream()
	expect("asked:frm_1")
	close(first)
	expect("resolved:frm_1")
	expect("asked:per_child")
	if p := s.PendingPermissions(); len(p) != 1 || p[0]["name"] != "edit" {
		t.Fatalf("pending=%v", p)
	}
	if err := s.RespondToPermission("per_child", map[string]any{"behavior": "allow", "selectedActionId": "allow_always"}); err != nil {
		t.Fatal(err)
	}
	if len(s.PendingPermissions()) != 0 {
		t.Fatal("stale approvals")
	}
}

func TestOpenCodeV2SingleReplyAndRetry(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" || r.URL.Path != "/api/session/session-1/form/frm_1" {
			t.Errorf("unexpected reply: %s %s", r.Method, r.URL.Path)
		}
		if attempts.Add(1) == 1 {
			close(started)
			<-release
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.version, s.baseURL, s.httpClient = 2, server.URL, server.Client()
	var form map[string]any
	if err := json.Unmarshal([]byte(openCodeForm), &form); err != nil {
		t.Fatal(err)
	}
	s.handleOpenCodeEvent(map[string]any{"type": "form.created", "data": map[string]any{"form": form}})
	deny := func() error { return s.RespondToPermission("frm_1", map[string]any{"behavior": "deny"}) }
	done := make(chan error, 1)
	go func() { done <- deny() }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("reply never started")
	}
	duplicate := deny()
	close(release)
	if err := <-done; err == nil || duplicate == nil || attempts.Load() != 1 || len(s.PendingPermissions()) != 1 {
		t.Fatalf("first=%v duplicate=%v attempts=%d pending=%d", err, duplicate, attempts.Load(), len(s.PendingPermissions()))
	}
	if err := deny(); err != nil {
		t.Fatal(err)
	}
	if err := deny(); err == nil || attempts.Load() != 2 {
		t.Fatal("duplicate after success")
	}
}

func TestOpenCodeV2LiveApprovalOwnership(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/child":
			io.WriteString(w, `{"data":{"id":"child","parentID":"session-1"}}`)
		case "/api/session/other":
			io.WriteString(w, `{"id":"other","parentID":"foreign"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.version, s.baseURL, s.httpClient = 2, server.URL, server.Client()
	asked, resolved := 0, 0
	s.OnEvent(func(e map[string]any) {
		switch e["type"] {
		case "permission_requested":
			asked++
		case "permission_resolved":
			resolved++
		}
	})
	event := func(kind string, data map[string]any) {
		s.handleOpenCodeEvent(map[string]any{"type": kind, "data": data})
	}
	for _, owner := range []string{"other", "child", "child"} {
		event("permission.asked", map[string]any{"sessionID": owner, "id": "per_1", "action": "write"})
		var form map[string]any
		if err := json.Unmarshal([]byte(openCodeForm), &form); err != nil {
			t.Fatal(err)
		}
		form["sessionID"] = owner
		event("form.created", map[string]any{"form": form})
	}
	event("form.replied", map[string]any{"sessionID": "session-1", "id": "frm_1"})
	event("permission.replied", map[string]any{"sessionID": "session-1", "requestID": "per_1"})
	if asked != 2 || resolved != 0 || len(s.PendingPermissions()) != 2 {
		t.Fatalf("asked=%d resolved=%d", asked, resolved)
	}
	event("form.cancelled", map[string]any{"sessionID": "child", "id": "frm_1"})
	event("permission.replied", map[string]any{"sessionID": "child", "requestID": "per_1"})
	if resolved != 2 || len(s.PendingPermissions()) != 0 {
		t.Fatalf("resolved=%d pending=%v", resolved, s.PendingPermissions())
	}
}

func TestOpenCodeV2ApprovalsSurviveOldHistoryAndClearOnShutdown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session/session-1/message":
			io.WriteString(w, `{"data":[{"type":"assistant","id":"old","time":{"completed":2}}]}`)
		case "/api/session/active":
			io.WriteString(w, `{"data":{"session-1":{"type":"busy"}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, mode := range []string{"disconnect", "close", "exit"} {
		t.Run(mode, func(t *testing.T) {
			s := newOpenCodeEventFixture()
			s.version, s.baseURL, s.httpClient = 2, server.URL, server.Client()
			if mode != "disconnect" {
				s.status, s.activeTurnID = "idle", ""
			}
			e := map[string]any{"type": "permission.asked", "data": map[string]any{"id": "per_1", "action": "read", "sessionID": "session-1"}}
			s.handleOpenCodeEvent(e)
			switch mode {
			case "disconnect":
				s.repairOpenCodeTurn(t.Context())
				if s.Status() != "running" || len(s.PendingPermissions()) != 1 {
					t.Fatal("previous assistant completion settled busy session")
				}
				return
			case "close":
				s.Close()
			case "exit":
				s.handleServerExit(nil)
			}
			s.handleOpenCodeEvent(e)
			if len(s.PendingPermissions()) != 0 {
				t.Fatal("closed session retained requests")
			}
		})
	}
}
