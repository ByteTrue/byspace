package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOpenCodeV2ExecutionStartRequiresAcceptedPrompt(t *testing.T) {
	for _, eventBeforeAdmission := range []bool{true, false} {
		name := "event before admission"
		if !eventBeforeAdmission {
			name = "event after admission"
		}
		t.Run(name, func(t *testing.T) {
			postSeen := make(chan struct{})
			acceptPost := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/api/session/session-1/prompt" {
					http.Error(w, "unexpected request", http.StatusNotFound)
					return
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Errorf("read prompt body: %v", err)
				}
				if strings.Contains(string(body), "checkpoint-request-1") {
					t.Error("request token leaked into OpenCode prompt body")
				}
				var request map[string]any
				if err := json.Unmarshal(body, &request); err != nil {
					t.Errorf("decode prompt body: %v", err)
				}
				if id, ok := request["id"].(string); !ok || !strings.HasPrefix(id, "msg_byspace_") {
					t.Errorf("request message id = %v, want a generated msg_byspace_ id", request["id"])
				}
				close(postSeen)
				if eventBeforeAdmission {
					<-acceptPost
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer server.Close()

			s := newOpenCodeEventFixture()
			s.version, s.status, s.baseURL, s.httpClient = 2, "idle", server.URL, server.Client()
			events := make(chan map[string]any, 8)
			s.OnEvent(func(event map[string]any) { events <- event })
			requestContext := sdk.WithRequestToken(t.Context(), "checkpoint-request-1")
			if err := s.Prompt(requestContext, "checkpoint request", nil); err != nil {
				t.Fatal(err)
			}
			select {
			case <-postSeen:
			case <-time.After(time.Second):
				t.Fatal("prompt request did not reach OpenCode")
			}

			started := map[string]any{"type": "session.execution.started", "durable": map[string]any{"aggregateID": s.sessionID, "seq": float64(1)}, "data": map[string]any{"sessionID": s.sessionID}}
			if eventBeforeAdmission {
				s.handleOpenCodeEvent(started)
				assertNoProviderTurnStart(t, events)
				s.handleOpenCodeEvent(map[string]any{"type": "session.execution.succeeded", "durable": map[string]any{"aggregateID": s.sessionID, "seq": float64(2)}, "data": map[string]any{"sessionID": s.sessionID}})
				assertNoProviderTurnStart(t, events)
				close(acceptPost)
			} else {
				waitOpenCodeAdmission(t, s)
				s.handleOpenCodeEvent(started)
			}
			publishOpenCodePromptMessage(s)
			assertNoProviderTurnStart(t, events)
			startOpenCodeExecution(s, 11)

			for {
				select {
				case event := <-events:
					if event["type"] != "byspace_provider_turn_started" {
						continue
					}
					if event["requestToken"] != "checkpoint-request-1" {
						t.Fatalf("provider start token = %v, want checkpoint-request-1", event["requestToken"])
					}
					assertNoProviderTurnStart(t, events)
					return
				case <-time.After(time.Second):
					t.Fatal("accepted provider execution did not emit confirmed start")
				}
			}
		})
	}
}

func TestOpenCodeV2RejectedStartReplayCannotConfirmNextRequest(t *testing.T) {
	firstPostSeen := make(chan struct{})
	rejectFirstPost := make(chan struct{})
	secondPostSeen := make(chan struct{}, 1)
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/session/session-1/prompt" {
			http.Error(w, "unexpected request", http.StatusNotFound)
			return
		}
		if posts.Add(1) == 1 {
			close(firstPostSeen)
			<-rejectFirstPost
			http.Error(w, "rejected", http.StatusConflict)
			return
		}
		secondPostSeen <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	s := newOpenCodeEventFixture()
	s.version, s.status, s.baseURL, s.httpClient = 2, "idle", server.URL, server.Client()
	events := make(chan map[string]any, 16)
	s.OnEvent(func(event map[string]any) { events <- event })
	if err := s.Prompt(sdk.WithRequestToken(t.Context(), "rejected-request"), "first", nil); err != nil {
		t.Fatal(err)
	}
	firstFinish := make(chan error, 1)
	go func() { firstFinish <- s.WaitForFinish(context.Background()) }()
	select {
	case <-firstPostSeen:
	case <-time.After(time.Second):
		t.Fatal("first prompt request did not reach OpenCode")
	}
	start := func(seq int) {
		t.Helper()
		s.handleOpenCodeEvent(map[string]any{
			"type":    "session.execution.started",
			"durable": map[string]any{"aggregateID": s.sessionID, "seq": float64(seq)},
			"data":    map[string]any{"sessionID": s.sessionID},
		})
	}
	firstRequestMessageID := currentOpenCodePromptMessageID(s)
	start(1)
	assertNoProviderTurnStart(t, events)
	close(rejectFirstPost)
	select {
	case err := <-firstFinish:
		if err == nil || !strings.Contains(err.Error(), "rejected") {
			t.Fatalf("rejected prompt finish = %v, want rejection", err)
		}
	case <-time.After(time.Second):
		t.Fatal("rejected prompt did not finish")
	}
	assertNoProviderTurnStart(t, events)

	if err := s.Prompt(sdk.WithRequestToken(t.Context(), "next-request"), "second", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-secondPostSeen:
	case <-time.After(time.Second):
		t.Fatal("second prompt request did not reach OpenCode")
	}
	waitOpenCodeAdmission(t, s)
	start(1) // Replayed sequence from the rejected request.
	assertNoProviderTurnStart(t, events)
	publishOpenCodePromptMessageID(s, firstRequestMessageID) // Late message from the rejected request.
	start(2)
	assertNoProviderTurnStart(t, events)
	publishOpenCodePromptMessage(s)
	assertNoProviderTurnStart(t, events)
	start(11)
	for {
		select {
		case event := <-events:
			if event["type"] != "byspace_provider_turn_started" {
				continue
			}
			if event["requestToken"] != "next-request" {
				t.Fatalf("replayed start confirmed token %v, want next-request", event["requestToken"])
			}
			assertNoProviderTurnStart(t, events)
			return
		case <-time.After(time.Second):
			t.Fatal("current execution did not confirm the second request")
		}
	}
}

func startOpenCodeExecution(s *OpenCodeSession, seq int) {
	s.handleOpenCodeEvent(map[string]any{
		"type":    "session.execution.started",
		"durable": map[string]any{"aggregateID": s.sessionID, "seq": float64(seq)},
		"data":    map[string]any{"sessionID": s.sessionID},
	})
}

func currentOpenCodePromptMessageID(s *OpenCodeSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activePromptMessageID
}

func publishOpenCodePromptMessage(s *OpenCodeSession) {
	publishOpenCodePromptMessageID(s, currentOpenCodePromptMessageID(s))
}

func publishOpenCodePromptMessageID(s *OpenCodeSession, messageID string) {
	s.mu.Lock()
	sessionID := s.sessionID
	s.mu.Unlock()
	s.handleOpenCodeEvent(map[string]any{
		"type":       "session.inbox.delivered",
		"durable":    map[string]any{"aggregateID": sessionID, "seq": float64(10)},
		"properties": map[string]any{"sessionID": sessionID, "inboxID": messageID},
	})
}

func waitOpenCodeAdmission(t *testing.T, s *OpenCodeSession) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		submitting := s.v2Execution.submitting
		s.mu.Unlock()
		if !submitting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("OpenCode prompt admission did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}

func assertNoProviderTurnStart(t *testing.T, events <-chan map[string]any) {
	t.Helper()
	for {
		select {
		case event := <-events:
			if event["type"] == "byspace_provider_turn_started" {
				t.Fatal("provider start was emitted before confirmed execution")
			}
		default:
			return
		}
	}
}

func TestOpenCodeV2StopAndReplace(t *testing.T) {
	for _, kind := range []string{"failed", "interrupted", "succeeded", "missing", "wrapped", "inflight", "timeout", "rejected"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newOpenCodeEventFixture()
				s.status, s.activeTurnID, s.version, s.baseURL = "idle", "", 2, "http://opencode.test"
				defer s.Close()
				accept, release := make(chan struct{}), make(chan struct{})
				prompts, interrupts := 0, 0
				active := false
				s.httpClient = &http.Client{Transport: openCodeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}
					switch r.URL.Path {
					case "/api/session/session-1/prompt":
						prompts++
						active = true
						if prompts == 1 {
							if kind == "timeout" {
								<-r.Context().Done()
								return nil, r.Context().Err()
							}
							<-accept
							if kind == "rejected" {
								resp.StatusCode = 400
							}
						}
					case "/api/session/session-1/interrupt":
						interrupts++
						<-release
						active = false
					case "/api/session/active":
						if active {
							resp.Body = io.NopCloser(strings.NewReader(`{"session-1":{}}`))
						}
					case "/api/session/session-1":
						body := `{"time":{"idle":10},"outcome":"interrupted"}`
						if prompts == 2 && !active {
							body = `{"time":{"idle":20},"outcome":"succeeded"}`
						}
						if kind == "wrapped" {
							body = `{"data":` + body + "}"
						}
						resp.Body = io.NopCloser(strings.NewReader(body))
					default:
						t.Errorf("unexpected request %s", r.URL.Path)
					}
					return resp, nil
				})}
				event := func(k string, n int) {
					s.handleOpenCodeEvent(map[string]any{"type": "session.execution." + k, "durable": map[string]any{"aggregateID": s.sessionID, "seq": n}, "data": map[string]any{"sessionID": s.sessionID}})
				}
				prompt := func(m string) {
					if err := s.Prompt(t.Context(), m, nil); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
				}
				prompt("A")
				if kind == "timeout" || kind == "rejected" {
					event("started", 1)
					event("succeeded", 2)
					close(accept)
					time.Sleep(31 * time.Second)
					synctest.Wait()
					if s.Status() != "idle" || s.lastError == "" || s.v2Execution.submitting || s.v2Execution.pending != nil {
						t.Fatalf("failed admission: %s %q %+v", s.Status(), s.lastError, s.v2Execution)
					}
					return
				}
				if kind == "inflight" {
					done := make(chan error, 1)
					go func() { done <- s.Abort(t.Context()) }()
					synctest.Wait()
					if interrupts != 0 {
						t.Error("interrupt before admission")
					}
					close(accept)
					synctest.Wait()
					if interrupts != 1 {
						t.Fatal("missing interrupt")
					}
					event("started", 1)
					event("interrupted", 2)
					prompt("B")
					if prompts != 1 {
						t.Error("replacement raced interrupt")
					}
					close(release)
					if err := <-done; err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
				} else {
					close(accept)
					synctest.Wait()
					close(release)
					if err := s.Abort(t.Context()); err != nil {
						t.Fatal(err)
					}
					prompt("B")
					if kind != "missing" {
						event("started", 1)
						event(kind, 2)
						synctest.Wait()
					}
				}
				if prompts != 2 || s.Status() != "running" {
					t.Fatalf("late A settled B: prompts=%d status=%s", prompts, s.Status())
				}
				active = false
				event("started", 3)
				event("succeeded", 4)
				synctest.Wait()
				if s.Status() != "idle" || s.lastError != "" {
					t.Fatalf("B: %s %s", s.Status(), s.lastError)
				}
			})
		})
	}
}
