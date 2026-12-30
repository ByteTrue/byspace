package server

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestRestartRecovery(t *testing.T) {
	t.Setenv("BYSPACE_E2E", "1")
	home := t.TempDir()
	first := newAgentCreateTestServerAt(t, home)
	db := first.Store()
	_, ws, err := db.EnsureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.SaveDaemonConfigChecked(map[string]any{"resumeOnStartup": true, "resumePrompt": "Check the last edit."}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"running", "idle", "closed", "private", "archived"} {
		status := "running"
		if id == "idle" || id == "closed" {
			status = id
		}
		rec := store.AgentRecord{ID: id, Provider: "mock", WorkspaceID: ws.WorkspaceID, Cwd: ws.Cwd, LastStatus: status, Internal: id == "private"}
		model := "e2e-fast-stream"
		rec.Config = &store.AgentConfig{Model: &model}
		rec.Persistence = &store.AgentPersistenceHandle{Provider: "mock", SessionID: id, NativeHandle: id}
		rec.ManualTitleSet = true
		if id == "archived" {
			at := time.Now().Format(time.RFC3339Nano)
			rec.ArchivedAt = &at
		}
		if err = db.UpsertAgent(rec); err != nil {
			t.Fatal(err)
		}
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		srv := newAgentCreateTestServerAt(t, home)
		stop := srv.StartLocalHostJobs()
		t.Cleanup(stop)
		deadline := time.After(6 * time.Second)
		for {
			rows, err := srv.Store().RecentAgentInputs("running")
			if err != nil {
				t.Fatal(err)
			}
			r, _ := srv.Store().GetAgent("running")
			if len(rows) > 0 && r.LastStatus == "idle" {
				if rows[0].MessageDigest != fmt.Sprintf("%x", sha256.Sum256([]byte("Check the last edit."))) {
					t.Fatal(rows)
				}
				if got, err := srv.Store().MessageDelivery("running", rows[0].MessageID); err != nil || got != "accepted" {
					t.Fatalf("delivery %s %v", got, err)
				}
				break
			}
			select {
			case <-deadline:
				t.Fatalf("interrupted Agent not settled: %s, %s, %v", r.LastStatus, derefOr(r.LastError, ""), rows)
			case <-time.After(10 * time.Millisecond):
			}
		}
		stop()
		if err = srv.Close(); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{"running", "idle", "closed", "private", "archived"} {
			rows, err := srv.Store().RecentAgentInputs(id)
			if err != nil || len(rows) != 0 && id != "running" || id == "running" && len(rows) != 1 {
				t.Fatalf("%s: %v %v", id, rows, err)
			}
		}
	}
}

func seedInterrupted(t *testing.T, s *Server, n int) {
	t.Helper()
	ws := idleTestWorkspace(t, s, t.TempDir())
	for i := range n {
		id := fmt.Sprintf("agent%d", i)
		rec := idleTestAgentRecord(ws, id, "mock", time.Now())
		rec.LastStatus = "running"
		rec.ManualTitleSet = true
		rec.Persistence = &store.AgentPersistenceHandle{Provider: "mock", SessionID: id, NativeHandle: id}
		if err := s.Store().UpsertAgent(rec); err != nil {
			t.Fatal(err)
		}
	}
}

func startRecoveryHost(t *testing.T, s *Server, enabled bool) {
	t.Helper()
	t.Setenv("BYSPACE_E2E", "1")
	if err := s.Store().SaveDaemonConfig(map[string]any{"resumeOnStartup": enabled}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.StartLocalHostJobs())
}

func TestRestartRecoveryOptOut(t *testing.T) {
	home := t.TempDir()
	s := newAgentCreateTestServerAt(t, home)
	seedInterrupted(t, s, 2)
	if _, _, err := s.Store().UpdateAgent("agent1", func(r *store.AgentRecord) bool { r.RestartAttempt = "waiting"; r.LastStatus = "closed"; return true }); err != nil {
		t.Fatal(err)
	}
	startRecoveryHost(t, s, false)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next := newAgentCreateTestServerAt(t, home)
	startRecoveryHost(t, next, true)
	for _, id := range []string{"agent0", "agent1"} {
		r, err := next.Store().GetAgent(id)
		if err != nil || r.LastStatus != "closed" || r.RestartAttempt != "" || r.LastUserMessageAt != nil {
			t.Fatalf("opt-out not consumed %+v %v", r, err)
		}
	}
}

func TestRestartRecoveryBoundedAndStopped(t *testing.T) {
	s := newAgentCreateTestServer(t)
	seedInterrupted(t, s, 9)
	started := make(chan string, 9)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	s.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		return &idleStubSession{promptHook: func() { started <- cfg.SessionHandle; <-release }}, nil
	}
	startRecoveryHost(t, s, true)
	seen := map[string]bool{}
	receive := func() {
		select {
		case id := <-started:
			if seen[id] {
				t.Fatalf("duplicate %s", id)
			}
			seen[id] = true
		case <-time.After(4 * time.Second):
			t.Fatalf("only dispatched %v", seen)
		}
	}
	for range 4 {
		receive()
	}
	var stopped string
	for i := range 9 {
		id := fmt.Sprintf("agent%d", i)
		if !seen[id] {
			stopped = id
			break
		}
	}
	if _, err := s.commands().cancelAgent(t.Context(), stopped); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-started:
		t.Fatalf("fifth concurrent prompt %s", id)
	default:
	}
	unblock()
	for range 4 {
		receive()
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if seen[stopped] || len(started) > 0 {
		t.Fatal("stopped prompt dispatched")
	}
}

func TestRestartRecoveryFailures(t *testing.T) {
	for _, failure := range []string{"unavailable", "veto", "unknown", "crash"} {
		t.Run(failure, func(t *testing.T) {
			home := t.TempDir()
			s := newAgentCreateTestServerAt(t, home)
			seedInterrupted(t, s, 1)
			session := &timedOutQueueSession{}
			s.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
				if failure == "veto" {
					return &idleStubSession{perms: []map[string]any{{"id": "waiting"}}}, nil
				}
				return session, nil
			}
			if failure == "crash" || failure == "unavailable" {
				if _, _, err := s.Store().UpdateAgent("agent0", func(r *store.AgentRecord) bool {
					if failure == "crash" {
						r.RestartAttempt = "pending"
					} else {
						r.Provider = "missing"
						r.Persistence.Provider = "missing"
					}
					return true
				}); err != nil {
					t.Fatal(err)
				}
				if failure == "crash" {
					if _, err := s.Store().ReserveDelivery("agent0", "pending", "digest"); err != nil {
						t.Fatal(err)
					}
				}
			}
			startRecoveryHost(t, s, true)
			deadline := time.After(6 * time.Second)
			for {
				r, err := s.Store().GetAgent("agent0")
				if err != nil {
					t.Fatal(err)
				}
				if r.LastStatus == "error" {
					break
				}
				select {
				case <-deadline:
					t.Fatalf("missing recovery result %+v", r)
				case <-time.After(time.Millisecond * 10):
				}
			}
			if failure == "unknown" {
				// A late provider start after the timeout is still not a receipt.
				if _, _, err := s.Store().UpdateAgent("agent0", func(r *store.AgentRecord) bool { r.LastStatus = "running"; return true }); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			other := newAgentCreateTestServerAt(t, home)
			startRecoveryHost(t, other, true)
			ctx, a, _ := queueClients(t, other)
			info := localRequest(t, ctx, a, "agent.get.request", map[string]any{"agentId": "agent0", "requestId": "inspect"})
			agent := info["agent"].(map[string]any)
			reason, _ := agent["lastError"].(string)
			if reason == "" || ((failure == "unknown" || failure == "crash") && !strings.Contains(reason, "unknown")) {
				t.Fatalf("missing visible result %v", agent)
			}
			if got := session.promptedTexts(); len(got) != 0 && failure != "unknown" || failure == "unknown" && len(got) != 1 {
				t.Fatal(got)
			}
			if failure != "unavailable" {
				out := localRequest(t, ctx, a, "agent.message.send.request", map[string]any{"agentId": "agent0", "requestId": "manual", "text": "Manual decision", "messageId": "new"})
				if out["accepted"] != true {
					t.Fatal(out)
				}
				rows, err := other.Store().RecentAgentInputs("agent0")
				if err != nil || len(rows) != 1 || rows[0].MessageID != "new" {
					t.Fatalf("unexpected replay %+v %v", rows, err)
				}
			}
		})
	}
}

// Exercise graceful shutdown with a real live turn, not just a crash image.
func TestRestartRecoveryLiveTurn(t *testing.T) {
	home := t.TempDir()
	first := newAgentCreateTestServerAt(t, home)
	startRecoveryHost(t, first, true)
	ws := idleTestWorkspace(t, first, t.TempDir())
	r := idleTestAgentRecord(ws, "target", "mock", time.Now())
	r.ManualTitleSet = true
	r.Persistence = &store.AgentPersistenceHandle{Provider: "mock", SessionID: "native", NativeHandle: "native"}
	if err := first.Store().UpsertAgent(r); err != nil {
		t.Fatal(err)
	}
	ctx, a, _ := queueClients(t, first)
	if out := localRequest(t, ctx, a, "agent.message.send.request", queueRequest("original", "Start a long task")); out["accepted"] != true {
		t.Fatal(out)
	}
	running, err := first.Store().GetAgent("target")
	if err != nil || running.LastStatus != "running" {
		t.Fatalf("no live run %+v %v", running, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second := newAgentCreateTestServerAt(t, home)
	startRecoveryHost(t, second, true)
	deadline := time.After(5 * time.Second)
	for {
		rows, err := second.Store().RecentAgentInputs("target")
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 2 {
			if rows[1].MessageID == "original" || rows[1].MessageDigest != fmt.Sprintf("%x", sha256.Sum256([]byte("Resume working."))) {
				t.Fatal(rows)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("expected original and one continuation, got %v", rows)
		case <-time.After(10 * time.Millisecond):
		}
	}
}
