package providers

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// The transport exposes the submitted inbox ID and lets the test order the POST
// response relative to native execution events without a network or a clock.
type openCodePromptTransport struct {
	requests  chan string
	responses chan int
}

func (p openCodePromptTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if r.Method != http.MethodPost || r.URL.Path != "/api/session/session-1/prompt" {
		return nil, fmt.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	var request struct{ ID string }
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(request.ID, "msg_byspace_") || strings.Contains(string(body), "checkpoint-request-") {
		return nil, fmt.Errorf("invalid native prompt: %s", body)
	}
	p.requests <- request.ID
	select {
	case status := <-p.responses:
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(http.StatusText(status)))}, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func TestOpenCodeV2ExecutionStartRequiresAcceptedPrompt(t *testing.T) {
	for _, order := range []string{"before admission", "after admission", "start before inbox", "rejected then replayed", "wrong session", "missing assistant ID"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newOpenCodeEventFixture()
				s.version, s.status, s.activeTurnID, s.baseURL = 2, "idle", "", "http://opencode.test"
				defer s.Close()
				transport := openCodePromptTransport{make(chan string, 1), make(chan int, 1)}
				s.httpClient = &http.Client{Transport: transport}
				var starts []string
				s.OnEvent(func(event map[string]any) {
					if event["type"] == "byspace_provider_turn_started" {
						starts = append(starts, openCodeString(event["requestToken"]))
					}
				})
				prompt := func(token string) string {
					t.Helper()
					if err := s.Prompt(sdk.WithRequestToken(t.Context(), token), "continue", nil); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
					select {
					case id := <-transport.requests:
						return id
					default:
						t.Fatalf("missing prompt: %s", s.LastError())
						return ""
					}
				}
				respond := func(status int) { transport.responses <- status; synctest.Wait() }
				event := func(kind, aggregate, id string, seq int) {
					s.handleOpenCodeEvent(map[string]any{
						"type":    "session." + kind,
						"durable": map[string]any{"aggregateID": aggregate, "seq": float64(seq)},
						"data":    map[string]any{"sessionID": s.sessionID, "inboxID": id},
					})
				}
				start := func(seq int) { event("execution.started", s.sessionID, "", seq) }
				modelStep := func(aggregate string, seq int) {
					s.handleOpenCodeEvent(map[string]any{
						"type":    "session.step.started",
						"durable": map[string]any{"aggregateID": aggregate, "seq": float64(seq)},
						"data":    map[string]any{"sessionID": aggregate, "assistantMessageID": fmt.Sprintf("assistant-%d", seq)},
					})
				}
				deliver := func(id string, seq int) { event("inbox.delivered", s.sessionID, id, seq) }
				assertPending := func() {
					t.Helper()
					if len(starts) != 0 {
						t.Fatalf("unconfirmed execution emitted %v", starts)
					}
				}
				var rejected string
				if order == "rejected then replayed" {
					rejected = prompt("checkpoint-request-rejected")
					deliver(rejected, 1)
					start(2)
					assertPending()
					respond(http.StatusConflict)
					if err := s.WaitForFinish(t.Context()); err == nil || !strings.Contains(err.Error(), "Conflict") {
						t.Fatalf("rejection: %v", err)
					}
					assertPending()
				}
				id := prompt("checkpoint-request-current")
				if order != "before admission" {
					respond(http.StatusOK)
				}
				if rejected != "" {
					start(2)
					modelStep(s.sessionID, 3)
					deliver(rejected, 4)
				}
				start(5)
				assertPending()
				if order == "wrong session" {
					modelStep("other", 6)
					assertPending()
				}
				if order == "missing assistant ID" {
					s.handleOpenCodeEvent(map[string]any{
						"type":    "session.step.started",
						"durable": map[string]any{"aggregateID": s.sessionID, "seq": float64(6)},
						"data":    map[string]any{"sessionID": s.sessionID},
					})
					assertPending()
				}
				if order == "start before inbox" {
					modelStep(s.sessionID, 9)
					modelStep(s.sessionID, 8) // A replay cannot overwrite newer durable order.
					assertPending()
					deliver(id, 10)
				} else {
					deliver(id, 10)
					start(11)
					assertPending()
					modelStep(s.sessionID, 12)
				}
				if order == "before admission" {
					event("execution.succeeded", s.sessionID, "", 13)
					assertPending()
					respond(http.StatusOK)
				}
				deliver(id, 10)
				modelStep(s.sessionID, 14)
				if len(starts) != 1 || starts[0] != "checkpoint-request-current" {
					t.Fatalf("confirmed starts: %v", starts)
				}
			})
		})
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
