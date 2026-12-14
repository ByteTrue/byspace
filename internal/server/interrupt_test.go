package server

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type interruptSession struct {
	idleStubSession
	beforePrompt func()
	abort        func(context.Context) error
	wait         func(context.Context) error
}

func (s *interruptSession) Abort(ctx context.Context) error         { return s.abort(ctx) }
func (s *interruptSession) WaitForFinish(ctx context.Context) error { return s.wait(ctx) }

func (s *interruptSession) SetNextOptimisticMessageID(string) {
	if s.beforePrompt != nil {
		s.beforePrompt()
	}
}

func (s *interruptSession) end() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.turnID = ""
	s.status = "idle"
}

func newInterruptSession(t *testing.T) (*Server, *interruptSession) {
	f := newIdleFixture(t)
	rec := idleTestAgentRecord(f.ws, "target", "pi", f.clock.Now())
	rec.ManualTitleSet = true
	rec.LastStatus = "running"
	sess := &interruptSession{idleStubSession: idleStubSession{turnID: "A", status: "running"}, wait: func(context.Context) error { return nil }}
	idleTestRegister(t, f.srv, rec, sess)
	return f.srv, sess
}

const stopRequest = `{"type":"cancel_agent_request","requestId":"stop","agentId":"target"}`
const replaceRequest = `{"type":"send_agent_message_request","requestId":"send","agentId":"target","text":"B","activeTurnBehavior":"interrupt"}`

func checkInterruptReply(t *testing.T, sink *recordingSink, request string, wantError string) {
	t.Helper()
	typ := "send_agent_message_response"
	success := wantError == ""
	if request == stopRequest {
		typ = "cancel_agent_response"
		if got := hasBroadcastFrameMatching(sink, "status", "agent_cancelled"); got != success {
			t.Errorf("agent_cancelled = %v, want %v", got, success)
		}
	}
	payload := decodeLastSessionPayload(t, sink, typ)
	if request != stopRequest && payload["accepted"] != success {
		t.Errorf("accepted = %v, want %v", payload["accepted"], success)
	}
	msg, _ := payload["error"].(string)
	if success && payload["error"] != nil || !success && (msg == "" || !strings.Contains(msg, wantError)) {
		t.Errorf("error = %v, want %q", payload["error"], wantError)
	}
}

func TestInterruptConcurrentRequests(t *testing.T) {
	for name, first := range map[string]string{"stop": stopRequest, "replace": replaceRequest} {
		t.Run(name, func(t *testing.T) {
			srv, sess := newInterruptSession(t)
			entered, release := make(chan struct{}), make(chan struct{})
			sess.abort = func(ctx context.Context) error {
				sess.end()
				close(entered)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			initial := &recordingSink{}
			done := make(chan struct{})
			go func() { defer close(done); srv.handleSessionMessage(t.Context(), initial, []byte(first)) }()
			select {
			case <-entered:
			case <-time.After(3 * time.Second):
				t.Fatal("abort not reached")
			}
			for _, request := range []string{stopRequest, replaceRequest} {
				sink := &recordingSink{}
				srv.handleSessionMessage(t.Context(), sink, []byte(request))
				checkInterruptReply(t, sink, request, "progress")
			}
			if got := sess.promptedTexts(); len(got) != 0 {
				t.Errorf("prompted during abort: %v", got)
			}
			close(release)
			<-done
			checkInterruptReply(t, initial, first, "")
		})
	}
}

func TestInterruptReplacedRuntime(t *testing.T) {
	for name, request := range map[string]string{"stop": stopRequest, "replace": replaceRequest} {
		t.Run(name, func(t *testing.T) {
			srv, sess := newInterruptSession(t)
			sess.abort = func(context.Context) error {
				sess.end()
				srv.mu.Lock()
				rec := srv.agents["target"].recordSnapshot()
				srv.mu.Unlock()
				idleTestRegister(t, srv, rec, &idleStubSession{turnID: "C", status: "running"})
				return nil
			}
			sink := &recordingSink{}
			srv.handleSessionMessage(t.Context(), sink, []byte(request))
			checkInterruptReply(t, sink, request, "runtime")
			if got := sess.promptedTexts(); len(got) != 0 {
				t.Errorf("prompted stale runtime: %v", got)
			}
		})
	}
}

func TestInterruptNewTurnBeforePrompt(t *testing.T) {
	srv, sess := newInterruptSession(t)
	sess.abort = func(context.Context) error { sess.end(); return nil }
	sess.beforePrompt = func() { sess.setTurn("C") }
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, []byte(replaceRequest))
	checkInterruptReply(t, sink, replaceRequest, "active")
	if got := sess.promptedTexts(); len(got) != 0 {
		t.Errorf("prompted over new turn: %v", got)
	}
}

func TestInterruptDuringPrompt(t *testing.T) {
	srv, sess := newInterruptSession(t)
	sess.end()
	sess.abort = func(context.Context) error { sess.end(); return nil }
	sess.promptHook = func() {
		sess.setTurn("B")
		sink := &recordingSink{}
		srv.handleSessionMessage(t.Context(), sink, []byte(stopRequest))
		checkInterruptReply(t, sink, stopRequest, "")
		if id, _ := sess.ActiveTurn(); id != "" {
			t.Error("Stop could not interrupt Prompt")
		}
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, []byte(replaceRequest))
	checkInterruptReply(t, sink, replaceRequest, "")
}

func TestInterruptIdleAndSteer(t *testing.T) {
	srv, sess := newInterruptSession(t)
	steer := strings.Replace(replaceRequest, "interrupt", "steer", 1)
	sess.promptHook = func() { t.Error("started a new turn instead of steering") }
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, []byte(steer))
	checkInterruptReply(t, sink, steer, "")
	sess.end()
	for _, s := range []*Server{srv, newIdleFixture(t).srv} {
		sink := &recordingSink{}
		s.handleSessionMessage(t.Context(), sink, []byte(stopRequest))
		checkInterruptReply(t, sink, stopRequest, "")
	}
}

func TestInterruptOutcome(t *testing.T) {
	for name, request := range map[string]string{"stop": stopRequest, "replace": replaceRequest} {
		for _, tc := range []struct {
			name      string
			abort     func(*interruptSession) error
			wait      func(*interruptSession) error
			wantError string
		}{
			{"refused", func(*interruptSession) error { return errors.New("provider refused") }, nil, "provider refused"},
			{"abort timeout", func(*interruptSession) error { return context.DeadlineExceeded }, nil, "deadline exceeded"},
			{"timeout", nil, func(*interruptSession) error { return context.DeadlineExceeded }, "deadline exceeded"},
			{"still running", nil, nil, "active"},
			{"ended naturally", func(s *interruptSession) error { s.end(); return errors.New("already finished") }, nil, ""},
			{"ended while waiting", nil, func(s *interruptSession) error { s.end(); return nil }, ""},
			{"new turn", func(s *interruptSession) error { s.setTurn("C"); return nil }, nil, "turn"},
		} {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				srv, sess := newInterruptSession(t)
				sess.abort = func(ctx context.Context) error {
					if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
						t.Error("unbounded abort")
					}
					if tc.abort != nil {
						return tc.abort(sess)
					}
					return nil
				}
				sess.wait = func(ctx context.Context) error {
					if _, ok := ctx.Deadline(); !ok {
						t.Error("unbounded wait")
					}
					if tc.wait != nil {
						return tc.wait(sess)
					}
					if tc.abort != nil {
						t.Error("waited after refusal or on another turn")
					}
					return nil
				}
				sink := &recordingSink{}
				srv.handleSessionMessage(t.Context(), sink, []byte(request))
				checkInterruptReply(t, sink, request, tc.wantError)
				wantPrompt := request == replaceRequest && tc.wantError == ""
				if got := sess.promptedTexts(); (wantPrompt && (len(got) != 1 || got[0] != "B")) || (!wantPrompt && len(got) > 0) {
					t.Errorf("prompts=%v, want B = %v", got, wantPrompt)
				}
			})
		}
	}
}
