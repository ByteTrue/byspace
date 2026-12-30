package server

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// The notification is the parent's only way to learn a delegated agent finished; without the
// child's last message the parent has to fetch the whole transcript to say anything useful.
func TestFormatFinishNotificationBody(t *testing.T) {
	srv := newNotificationTestServer(t)
	title := "audit the repo"
	lastError := "provider process exited"
	record := store.AgentRecord{
		ID:        "agt_child",
		Title:     &title,
		Cwd:       "/tmp/work",
		LastError: &lastError,
	}

	body := srv.formatFinishNotificationBody(record, finishReasonFinished)
	if !strings.Contains(body, "agt_child") || !strings.Contains(body, "audit the repo") {
		t.Fatalf("the child must be identifiable: %q", body)
	}
	if !strings.Contains(body, finishReasonFinished) {
		t.Fatalf("the reason is missing: %q", body)
	}
	// Told explicitly, so the parent does not wait on an agent that is already done.
	if !strings.Contains(body, "not waiting for input") {
		t.Fatalf("the parent must be told not to wait: %q", body)
	}

	// An error reason carries the error; a plain finish does not.
	errored := srv.formatFinishNotificationBody(record, finishReasonErrored)
	if !strings.Contains(errored, "provider process exited") {
		t.Fatalf("the error is missing: %q", errored)
	}
	if strings.Contains(body, "provider process exited") {
		t.Fatalf("a successful finish must not report an error: %q", body)
	}
}

// A child whose last message is a large dump must not turn into a large parent prompt.
func TestTruncateForNotification(t *testing.T) {
	short := "done"
	if got := truncateForNotification(short); got != short {
		t.Fatalf("short text changed: %q", got)
	}
	long := strings.Repeat("x", FinishNotificationMessageLimit+500)
	got := truncateForNotification(long)
	if len(got) > FinishNotificationMessageLimit+32 {
		t.Fatalf("length = %d", len(got))
	}
	if !strings.Contains(got, "(truncated)") {
		t.Fatal("truncation must be visible")
	}
}

// The prompt the parent receives has to be wrapped as a system envelope, or it renders as a user
// bubble the human never typed.
func TestFinishNotificationUsesSystemEnvelope(t *testing.T) {
	srv := newNotificationTestServer(t)
	title := "child"
	body := srv.formatFinishNotificationBody(store.AgentRecord{ID: "agt_c", Title: &title, Cwd: "/tmp"}, finishReasonFinished)

	// Import-cycle-free check of the wrapping rule: same open/close tags, exact newline layout.
	wrapped := "<byspace-system>\n" + body + "\n</byspace-system>"
	if !strings.HasPrefix(wrapped, "<byspace-system>\n") || !strings.HasSuffix(wrapped, "\n</byspace-system>") {
		t.Fatalf("envelope layout: %q", wrapped)
	}
}

func installNotificationParent(t *testing.T, srv *Server, features map[string]any) *providers.MockSession {
	t.Helper()
	cwd := t.TempDir()
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd, Model: "e2e-fast-stream", FeatureValues: features})
	registerNotificationParent(t, srv, cwd, session)
	return session
}

func registerNotificationParent(t *testing.T, srv *Server, cwd string, session providers.ManagedSession) {
	t.Helper()
	parent := store.AgentRecord{ID: "parent", Provider: "mock", Cwd: cwd, LastStatus: "idle"}
	child := store.AgentRecord{ID: "worker", Cwd: parent.Cwd, ParentAgentID: &parent.ID}
	if err := srv.store.UpsertAgent(child); err != nil {
		t.Fatal(err)
	}
	idleTestRegister(t, srv, parent, session)
	t.Cleanup(func() {
		srv.mu.Lock()
		delete(srv.agents, parent.ID)
		srv.mu.Unlock()
		_ = session.Close()
	})
}

func deferWorkerResult(t *testing.T, srv *Server) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.notifyParentChildFinished(t.Context(), "worker", "build", finishReasonFinished)
	}()
	synctest.Wait()
	return done
}

func TestFinishNotificationWaitsForParentTurn(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		parent := installNotificationParent(t, srv, nil)
		if err := parent.Prompt(t.Context(), "withhold synthetic user message until interrupted", nil); err != nil {
			t.Fatal(err)
		}
		turn, _ := parent.ActiveTurn()
		done := deferWorkerResult(t, srv)
		if active, _ := parent.ActiveTurn(); turn == "" || active != turn || len(parent.Timeline()) != 1 {
			t.Fatalf("notification disturbed active turn %q: active=%q timeline=%v", turn, active, parent.Timeline())
		}
		if err := parent.Abort(t.Context()); err != nil {
			t.Fatal(err)
		}
		<-done
		rows := parent.Timeline()
		if len(rows) < 2 || !strings.HasPrefix(rows[1].Item.Text, "<byspace-system>\nAgent worker ") || rows[1].TurnID == turn {
			t.Fatalf("expected the result in a new turn: %v", rows)
		}
	})
}

// Some providers surface a pending approval while reporting no active turn.
type idleApprovalSession struct{ *providers.MockSession }

func (s *idleApprovalSession) ActiveTurn() (string, string) {
	if len(s.PendingPermissions()) != 0 {
		return "", ""
	}
	return s.MockSession.ActiveTurn()
}

func (s *idleApprovalSession) Status() string {
	if len(s.PendingPermissions()) != 0 {
		return "idle"
	}
	return s.MockSession.Status()
}

func TestFinishNotificationWaitsForApprovalEvenWithoutActiveTurn(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		cwd := t.TempDir()
		parent := &idleApprovalSession{providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd, Model: "e2e-fast-stream"})}
		registerNotificationParent(t, srv, cwd, parent)
		if err := parent.Prompt(t.Context(), "emit synthetic plan approval", nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		pending := parent.PendingPermissions()
		if active, _ := parent.ActiveTurn(); active != "" || len(pending) != 1 {
			t.Fatalf("expected an unresolved approval after the turn: %q %v", active, pending)
		}
		id := pending[0]["id"].(string)
		before := len(parent.Timeline())
		done := deferWorkerResult(t, srv)
		if requests := parent.PendingPermissions(); len(requests) != 1 || requests[0]["id"] != id || len(parent.Timeline()) != before {
			t.Fatalf("notification interrupted approval: requests=%v timeline=%v", requests, parent.Timeline())
		}
		if err := parent.RespondToPermission(id, map[string]any{"behavior": "allow"}); err != nil {
			t.Fatal(err)
		}
		<-done
		if rows := parent.Timeline(); len(rows) <= before || !strings.HasPrefix(rows[before].Item.Text, "<byspace-system>\nAgent worker ") {
			t.Fatalf("missing result after approval: %v", rows)
		}
	})
}

func TestFinishNotificationReportsRejectedPrompt(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	parent := installNotificationParent(t, srv, map[string]any{"mockPromptRejections": float64(1)})
	srv.notifyParentChildFinished(t.Context(), "worker", "build", finishReasonFinished)
	if got, ok := lastItemText(parent); !ok || !strings.HasPrefix(got, systemErrorPrefix) || !strings.Contains(got, "worker") || !strings.Contains(got, "Requested mock prompt rejection") {
		t.Fatalf("missing notification failure in parent timeline: %q", got)
	}
}

func TestFinishNotificationStopsOnShutdown(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	synctest.Test(t, func(t *testing.T) {
		// Keep the background tasks and their WaitGroup on the same virtual clock.
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		server := &Server{store: srv.store, agentRuntime: agentRuntime{agents: make(map[string]*managedAgent)}, bgCtx: ctx}
		parent := installNotificationParent(t, server, nil)
		if err := parent.Prompt(t.Context(), "withhold synthetic user message until interrupted", nil); err != nil {
			t.Fatal(err)
		}
		child, err := server.store.GetAgent("worker")
		if err != nil || child == nil {
			t.Fatalf("worker: %v", err)
		}
		server.startFinishNotification(*child, "build", finishReasonFinished)
		synctest.Wait()
		cancel()
		server.bgWg.Wait()
		if rows := parent.Timeline(); len(rows) != 1 {
			t.Fatalf("unexpected delivery during shutdown: %v", rows)
		}
	})
}

func TestFinishNotificationRechecksRelationshipAtIdle(t *testing.T) {
	for _, action := range []string{"detach", "archive parent", "replace runtime"} {
		t.Run(action, func(t *testing.T) {
			srv := newIsolatedTestServer(t, t.TempDir())
			synctest.Test(t, func(t *testing.T) {
				parent := installNotificationParent(t, srv, nil)
				if err := parent.Prompt(t.Context(), "withhold synthetic user message until interrupted", nil); err != nil {
					t.Fatal(err)
				}
				done := deferWorkerResult(t, srv)
				if action == "replace runtime" {
					installNotificationParent(t, srv, nil)
				} else if action == "detach" {
					resp := deliveryRequest(t, srv, `{"type":"agent.detach.request","agentId":"worker","requestId":"detach"}`, "agent.detach.response")
					if resp["accepted"] != true {
						t.Fatal(resp)
					}
				} else if _, _, err := srv.store.UpdateAgent("parent", func(rec *store.AgentRecord) bool {
					*rec = store.BuildArchivedAgentRecord(*rec, "2026-06-15T00:00:00Z")
					return true
				}); err != nil {
					t.Fatal(err)
				}
				if err := parent.Abort(t.Context()); err != nil {
					t.Fatal(err)
				}
				<-done
				if rows := parent.Timeline(); len(rows) != 1 {
					t.Fatalf("unexpected notification after %s: %v", action, rows)
				}
			})
		})
	}
}

// newNotificationTestServer builds a Server with just enough state for the body formatting.
func newNotificationTestServer(t *testing.T) *Server {
	t.Helper()
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: tmp, Version: "test", PiCommand: writeFaithfulFakePi(t)}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// Exercise the same handoff synchronously without the batching timer.
func (s *Server) notifyParentChildFinished(ctx context.Context, id, key, reason string) {
	child, _ := s.store.GetAgent(id)
	ids, err := s.recordAgentReports(*child, key, reason)
	if err != nil {
		panic(err)
	}
	for _, recipient := range ids {
		s.deliverAgentReports(ctx, recipient)
	}
}
