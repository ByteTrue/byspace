package providers

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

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
