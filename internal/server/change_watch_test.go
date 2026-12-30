package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestChangeWatchRequiresRepository(t *testing.T) {
	s, _ := newInterruptSession(t)
	ctx, a, _ := queueClients(t, s)
	out := localRequest(t, ctx, a, "agent.change_watch.set.request", map[string]any{"agentId": "target", "number": 7, "enabled": true, "requestId": "watch"})
	if out["error"] != "Change request unavailable" {
		t.Fatal(out)
	}
}

func watchFixture(t *testing.T) (idleFixture, func(string, string)) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell Forge fixture")
	}
	f := newIdleFixture(t)
	runGitOut(t, f.cwd, "init")
	runGitOut(t, f.cwd, "remote", "add", "origin", "https://github.com/example/fixture.git")
	tools := t.TempDir()
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
case "$1 $2" in
"pr view") echo read >> reads; cat status.json ;;
"api graphql") cat comments.json ;;
*) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(tools, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"target", "peer"} {
		rec := idleTestAgentRecord(f.ws, id, "pi", f.clock.Now())
		idleTestRegister(t, f.srv, rec, &idleStubSession{status: "running", turnID: "busy"})
	}

	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.cwd, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("comments.json", `{"data":{"repository":{"pullRequest":{"comments":{"nodes":[{"id":"c1","body":"original"}]}}}}}`)
	write("status.json", `{"url":"https://github.com/example/fixture/pull/7","number":7,"title":"example","state":"OPEN","headRefOid":"abc123"}`)
	return f, write
}

func TestChangeWatchSharedRead(t *testing.T) {
	f, write := watchFixture(t)
	ctx, a, b := queueClients(t, f.srv)
	for i, id := range []string{"target", "peer"} {
		out := localRequest(t, ctx, []*websocket.Conn{a, b}[i], "agent.change_watch.set.request", map[string]any{"agentId": id, "number": 7, "enabled": true, "requestId": "watch"})
		if out["error"] != nil {
			t.Fatal(out)
		}
	}
	if reads, err := os.ReadFile(filepath.Join(f.cwd, "reads")); err != nil || string(reads) != "read\n" {
		t.Fatalf("want one shared read, got %q %v", reads, err)
	}
	now := f.clock.Now()
	poll := func(s *Server, elapsed time.Duration) {
		t.Helper()
		if err := s.PollChangeWatches(ctx, now.Add(elapsed)); err != nil {
			t.Fatal(err)
		}
	}
	items := func(id string) []any {
		t.Helper()
		out := localRequest(t, ctx, a, "agent.queue.list.request", map[string]any{"agentId": id, "requestId": "list"})
		if out["error"] != nil {
			t.Fatal(out)
		}
		return out["items"].([]any)
	}
	poll(f.srv, 0)
	write("status.json", `{"url":"https://github.com/example/fixture/pull/7","number":7,"title":"example","state":"OPEN","headRefOid":"def456","statusCheckRollup":[{"__typename":"CheckRun","name":"unit","status":"COMPLETED","conclusion":"FAILURE"}]}`)
	poll(f.srv, time.Second)
	write("comments.json", `{"data":{"repository":{"pullRequest":{"comments":{"nodes":[{"id":"c1","body":"edited"}]}}}}}`)
	poll(f.srv, 28*time.Second)
	poll(f.srv, 30*time.Second)
	if got := items("target"); len(got) != 0 {
		t.Fatal(got)
	}
	poll(f.srv, 31*time.Second)
	poll(f.srv, 65*time.Second)
	for _, id := range []string{"target", "peer"} {
		rows := items(id)
		if len(rows) != 1 {
			t.Fatalf("%s expected one digest, got %v", id, rows)
		}
		msg := rows[0].(map[string]any)["text"].(string)
		for _, want := range []string{"https://github.com/example/fixture/pull/7", "New commit def456", "Check failed: \"unit\"", "Updated comment c1"} {
			if strings.Count(msg, want) != 1 {
				t.Fatalf("missing or duplicate %q in %s", want, msg)
			}
		}
	}
}

func TestChangeWatchTerminalRestart(t *testing.T) {
	for _, state := range []string{"merged", "closed"} {
		t.Run(state, func(t *testing.T) {
			f, write := watchFixture(t)
			ctx, a, b := queueClients(t, f.srv)
			set := func(id string, enabled bool) {
				t.Helper()
				out := localRequest(t, ctx, a, "agent.change_watch.set.request", map[string]any{"agentId": id, "number": 7, "enabled": enabled, "requestId": "watch"})
				if out["error"] != nil {
					t.Fatal(out)
				}
			}
			set("target", true)
			set("peer", true)
			write("status.json", `{"url":"https://github.com/example/fixture/pull/7","number":7,"title":"example","state":"`+state+`","headRefOid":"abc123"}`)
			now := time.Now()
			if err := f.srv.PollChangeWatches(ctx, now); err != nil {
				t.Fatal(err)
			}
			set("peer", false)
			restart := func(previous *Server) *Server {
				t.Helper()
				_ = a.CloseNow()
				_ = b.CloseNow()
				if err := previous.Close(); err != nil {
					t.Fatal(err)
				}
				s := newFactoryTestServer(t, previous.HomeDir())
				ctx, a, b = queueClients(t, s)
				return s
			}
			// Preserve just the pending watch journal as it would be after
			// a crash between durable queue acceptance and clearing the digest.
			journal := filepath.Join(f.srv.HomeDir(), "change-watches.json")
			pending, err := os.ReadFile(journal)
			if err != nil {
				t.Fatal(err)
			}
			s := restart(f.srv)
			session := &idleStubSession{status: "idle"}
			rec, err := s.Store().GetAgent("target")
			if err != nil || rec == nil {
				t.Fatal(err)
			}
			idleTestRegister(t, s, *rec, session)
			if err := s.PollChangeWatches(ctx, now.Add(31*time.Second)); err != nil {
				t.Fatal(err)
			}
			waitForEmptyQueue(t, ctx, a)
			got := session.promptedTexts()
			if len(got) != 1 || strings.Count(got[0], "Change request "+state+".") != 1 {
				t.Fatalf("terminal prompts = %v", got)
			}
			if err := os.WriteFile(journal, pending, 0600); err != nil {
				t.Fatal(err)
			}
			resumed := restart(s)
			idleTestRegister(t, resumed, *rec, &idleStubSession{status: "running", turnID: "busy"})
			if err := resumed.PollChangeWatches(ctx, now.Add(time.Minute*2)); err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"target", "peer"} {
				out := localRequest(t, ctx, a, "agent.queue.list.request", map[string]any{"agentId": id, "requestId": "list"})
				if len(out["items"].([]any)) != 0 || out["error"] != nil {
					t.Fatal(out)
				}
			}
			if reads, err := os.ReadFile(filepath.Join(f.cwd, "reads")); err != nil || string(reads) != "read\nread\n" {
				t.Fatalf("terminal request still being polled: %q %v", reads, err)
			}
		})
	}
}

func TestChangeWatchScope(t *testing.T) {
	f, write := watchFixture(t)
	ctx, owner, scoped := queueClients(t, f.srv)
	sessions := &sessionScopeFixture{ctx: ctx, ownerWS: owner, scopedWS: scoped}
	sid := sessions.sessionIDForOtherConnection(t)
	req := map[string]any{"agentId": "target", "number": 7, "enabled": true, "requestId": "watch"}
	write("status.json", `{"url":"https://github.com/foreign/fixture/pull/7","number":7,"title":"example","state":"OPEN","headRefOid":"abc123"}`)
	if out := localRequest(t, ctx, scoped, "agent.change_watch.set.request", req); out["error"] != "Change request unavailable" {
		t.Fatal(out)
	}
	write("status.json", `{"url":"https://github.com/example/fixture/pull/7","number":7,"title":"example","state":"OPEN","headRefOid":"abc123"}`)
	if out := localRequest(t, ctx, scoped, "agent.change_watch.set.request", req); out["error"] != nil {
		t.Fatal(out)
	}
	// Each session owns both a watch and a peer subscription. Narrowing
	// one session must retire its pending work in both journals only.
	if out := localRequest(t, ctx, owner, "agent.change_watch.set.request", map[string]any{"agentId": "peer", "number": 7, "enabled": true, "requestId": "watch-peer"}); out["error"] != nil {
		t.Fatal(out)
	}
	for id, conn := range map[string]*websocket.Conn{"target": scoped, "peer": owner} {
		other := map[string]string{"target": "peer", "peer": "target"}[id]
		out := localRequest(t, ctx, conn, "agent.subscription.update.request", map[string]any{"agentId": id, "targetAgentId": other, "action": "add", "requestId": "subscribe"})
		if out["error"] != nil || out["subscribed"] != true {
			t.Fatal(out)
		}
	}
	for _, id := range []string{"target", "peer"} {
		rec, err := f.srv.Store().GetAgent(id)
		if err != nil || rec == nil {
			t.Fatal(err)
		}
		if ids, err := f.srv.recordAgentReports(*rec, "turn", finishReasonFinished); err != nil || len(ids) != 1 {
			t.Fatalf("record %s: %v %v", id, ids, err)
		}
	}
	now := time.Now()
	write("status.json", `{"url":"https://github.com/example/fixture/pull/7","number":7,"title":"example","state":"CLOSED","headRefOid":"abc123"}`)
	if err := f.srv.PollChangeWatches(ctx, now); err != nil {
		t.Fatal(err)
	}
	if out := localRequest(t, ctx, owner, "access.session.set_scope.request", map[string]any{"sessionId": sid, "requestId": "narrow", "scope": map[string]any{"workspaceIds": []string{"different"}}}); out["updated"] != true {
		t.Fatal(out)
	}
	expectScopedAccessDenied(t, sessions, map[string]any{"type": "agent.change_watch.set.request", "agentId": "target", "requestId": "denied", "enabled": false, "number": 7})
	_ = scoped.CloseNow()
	_ = owner.CloseNow()
	if err := f.srv.Close(); err != nil {
		t.Fatal(err)
	}
	s := newFactoryTestServer(t, f.srv.HomeDir())
	rows, err := s.Store().AgentSubscriptions()
	if err != nil || len(rows) != 1 || rows[0].Caller != "peer" || rows[0].Target != "target" || len(rows[0].Pending) != 1 {
		t.Fatalf("pending subscriptions after restart: %v %v", rows, err)
	}
	for _, id := range []string{"target", "peer"} {
		rec, err := s.Store().GetAgent(id)
		if err != nil || rec == nil {
			t.Fatal(err)
		}
		idleTestRegister(t, s, *rec, &idleStubSession{status: "running", turnID: "busy"})
	}
	ctx, a, _ := queueClients(t, s)
	if err := s.PollChangeWatches(ctx, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]int{"target": 0, "peer": 1} {
		out := localRequest(t, ctx, a, "agent.queue.list.request", map[string]any{"agentId": id, "requestId": "list"})
		if out["error"] != nil || len(out["items"].([]any)) != want {
			t.Fatal(id, out)
		}
	}
}

func TestChangeWatchMergeRequestRetry(t *testing.T) {
	f, write := watchFixture(t)
	runGitOut(t, f.cwd, "remote", "set-url", "origin", "https://gitlab.com/group/project.git")
	cli := filepath.Join(filepath.SplitList(os.Getenv("PATH"))[0], "glab")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
case "$1" in
mr) cat mr.json ;;
api) echo '[]' ;;
*) exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, a, _ := queueClients(t, f.srv)
	write("mr.json", `{"iid":7,"web_url":"https://gitlab.com/group/project/-/merge_requests/7","references":{"full":"group/project!7"},"state":"opened","sha":"aa"}`)
	out := localRequest(t, ctx, a, "agent.change_watch.set.request", map[string]any{"agentId": "target", "number": 7, "enabled": true, "requestId": "watch"})
	if out["error"] != nil {
		t.Fatal(out)
	}
	write("mr.json", `{"iid":7,"web_url":"https://gitlab.com/group/project/-/merge_requests/7","references":{"full":"group/project!7"},"state":"merged","sha":"bb"}`)
	now := time.Now()
	if err := f.srv.PollChangeWatches(ctx, now); err != nil {
		t.Fatal(err)
	}
	f.srv.Store().SetAtomicWriter(func(string, []byte, os.FileMode) error { return os.ErrPermission })
	if err := f.srv.PollChangeWatches(ctx, now.Add(time.Minute)); err == nil {
		t.Fatal("queue write failure lost")
	}
	f.srv.Store().SetAtomicWriter(nil)
	if err := f.srv.PollChangeWatches(ctx, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	out = localRequest(t, ctx, a, "agent.queue.list.request", map[string]any{"agentId": "target", "requestId": "list"})
	rows := out["items"].([]any)
	if len(rows) != 1 {
		t.Fatal(out)
	}
	row := rows[0].(map[string]any)
	if !strings.Contains(row["text"].(string), "New commit bb\nChange request merged.") {
		t.Fatal(row)
	}
	receipt := localRequest(t, ctx, a, "agent.message.get_delivery.request", map[string]any{"agentId": "target", "requestId": "check", "messageId": row["messageId"]})
	if receipt["status"] != "accepted" || receipt["seq"] != float64(1) {
		t.Fatal(receipt)
	}
}
