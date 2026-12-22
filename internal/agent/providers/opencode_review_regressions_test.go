package providers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type openCodeRoundTripFunc func(*http.Request) (*http.Response, error)

func (fn openCodeRoundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return fn(request)
}

func TestOpenCodeRedirectDoesNotForwardBasicAuth(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("Basic authorization crossed the redirect origin")
		}
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()
	resp, err := newOpenCodeHTTPClient("secret").Get(source.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || targetHits.Load() != 0 {
		t.Fatalf("status=%d targetHits=%d", resp.StatusCode, targetHits.Load())
	}
}

func TestOpenCodeStreamClientHasNoTotalTimeout(t *testing.T) {
	if timeout := newOpenCodeStreamHTTPClient("").Timeout; timeout != 0 {
		t.Fatalf("stream timeout = %s", timeout)
	}
}

func TestOpenCodeV2CommandsAndMCPUseCurrentAPI(t *testing.T) {
	var commandQuery, mcpMethod, mcpQuery, instructionPath, instructionQuery, instructionContentType string
	var mcpBody, instructionBody map[string]any
	const location = "location%5Bdirectory%5D=%2Frepo"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/command":
			commandQuery = r.URL.RawQuery
			if commandQuery != location {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"name":"review","description":"Review","hints":["[path]"],"source":"skill"}]}`))
		case "PUT /api/experimental/mcp/demo":
			mcpMethod, mcpQuery = r.Method, r.URL.RawQuery
			if mcpQuery != location {
				http.NotFound(w, r)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&mcpBody)
			w.WriteHeader(http.StatusNoContent)
		case "PUT /api/experimental/session/session-1/instructions/entries/" + openCodeInstructionsEntryKey:
			instructionPath, instructionQuery = r.URL.Path, r.URL.RawQuery
			instructionContentType = r.Header.Get("Content-Type")
			if instructionQuery != "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewDecoder(r.Body).Decode(&instructionBody)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.baseURL, s.httpClient, s.version, s.cwd = server.URL, server.Client(), 2, "/repo"
	commands := s.listCommandsFromServer(context.Background())
	if len(commands) != 1 || commands[0].Name != "review" || commands[0].ArgumentHint != "[path]" || commands[0].Source != "skill" || commands[0].Kind != "skill" {
		t.Fatalf("commands = %#v", commands)
	}
	if commandQuery != location {
		t.Fatalf("command query = %q, want %q", commandQuery, location)
	}
	s.ownsMCP = true
	s.mcpServers = map[string]sdk.MCPServerConfig{"demo": {Type: "stdio", Command: "demo"}}
	s.systemPrompt = "keep it terse"
	if err := s.configureV2(context.Background()); err != nil {
		t.Fatal(err)
	}
	if mcpMethod != http.MethodPut || mcpQuery != location || mcpBody["location"] != nil || mcpBody["config"] == nil {
		t.Fatalf("method=%q query=%q body=%v", mcpMethod, mcpQuery, mcpBody)
	}
	if instructionPath != "/api/experimental/session/session-1/instructions/entries/"+openCodeInstructionsEntryKey || instructionQuery != "" || len(instructionBody) != 1 || instructionBody["value"] != "keep it terse" {
		t.Fatalf("instructions path=%q query=%q body=%v", instructionPath, instructionQuery, instructionBody)
	}
	if !strings.HasPrefix(instructionContentType, "application/json") {
		t.Fatalf("instructions content type = %q", instructionContentType)
	}
}

func TestOpenCodeV1CommandAndSkillQueriesStayPlainDirectory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "directory=%2Frepo" {
			t.Errorf("%s raw query = %q, want v1 plain directory", r.URL.Path, r.URL.RawQuery)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.baseURL, s.httpClient, s.version, s.cwd = server.URL, server.Client(), 1, "/repo"
	if commands := s.listCommandsFromServer(context.Background()); len(commands) != 0 {
		t.Fatalf("commands = %#v", commands)
	}
}

func TestOpenCodeV2CommandsIncludeNativeSkills(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "location%5Bdirectory%5D=%2Frepo" {
			t.Errorf("%s raw query = %q, want nested v2 location", r.URL.Path, r.URL.RawQuery)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/command":
			_, _ = w.Write([]byte(`{"data":[{"name":"review","description":"Review","source":"prompt"}]}`))
		case "/api/skill":
			_, _ = w.Write([]byte(`[{"name":"project-skill","description":"Project","location":"/repo/.agents/skills/project/SKILL.md"},{"name":"global-skill","description":"Global","location":"/Users/test/.agents/skills/global/SKILL.md"}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.baseURL, s.httpClient, s.version, s.cwd = server.URL, server.Client(), 2, "/repo"
	commands, err := s.GetCommands(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]sdk.SlashCommand, len(commands))
	for _, command := range commands {
		byName[command.Name] = command
	}
	if got := byName["project-skill"]; got.Kind != "skill" || got.Scope != "project" || got.Path != "/repo/.agents/skills/project/SKILL.md" {
		t.Fatalf("project skill = %#v", got)
	}
	if got := byName["global-skill"]; got.Kind != "skill" || got.Scope != "user" {
		t.Fatalf("global skill = %#v", got)
	}
}

func TestOpenCodeProviderAgentIsIndependentFromPermissionMode(t *testing.T) {
	agentBodies := make(chan map[string]any, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agent":
			_, _ = w.Write([]byte(`{"data":[{"id":"reviewer","name":"Reviewer","mode":"primary"}]}`))
		case "/api/session/session-1/agent":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			agentBodies <- body
			_, _ = w.Write([]byte("{}"))
		case "/api/session/session-1/prompt":
			_, _ = w.Write([]byte("{}"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s, err := newOpenCodeV2Session(LaunchConfig{
		Cwd: "/repo", SessionHandle: "session-1", ModeID: "plan",
		ProviderOptions: map[string]any{"agent": "reviewer"},
	}, server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.dispatchOpenCodePrompt(context.Background(), "hello", nil, openCodePromptOptions{}); err != nil {
		t.Fatal(err)
	}
	select {
	case body := <-agentBodies:
		if body["agent"] != "reviewer" {
			t.Fatalf("agent = %v, want reviewer instead of permission mode plan", body["agent"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("provider agent was not applied")
	}
}

func TestOpenCodeFinalTextReplacesDivergentDelta(t *testing.T) {
	s := newOpenCodeEventFixture()
	s.handleOpenCodeEvent(openCodeTestEvent("message.part.delta", map[string]any{"sessionID": "session-1", "messageID": "msg-1", "partID": "text-1", "field": "text", "delta": "world"}))
	s.handleOpenCodeEvent(openCodeTestEvent("message.part.updated", map[string]any{"part": map[string]any{"id": "text-1", "sessionID": "session-1", "messageID": "msg-1", "type": "text", "text": "hello world", "time": map[string]any{"end": 2}}}))
	timeline := s.Timeline()
	if len(timeline) != 1 || timeline[0].Item.Text != "hello world" {
		t.Fatalf("timeline = %#v", timeline)
	}
}

func TestOpenCodeV1AccumulatesStepCost(t *testing.T) {
	s := newOpenCodeEventFixture()
	s.version = 1
	for _, cost := range []float64{0.1, 0.2} {
		s.applyOpenCodeStepUsageLocked(map[string]any{"cost": cost, "tokens": map[string]any{"input": 1, "output": 1}})
	}
	if math.Abs(s.lastUsage.TotalCostUSD-0.3) > 1e-9 {
		t.Fatalf("cost = %v", s.lastUsage.TotalCostUSD)
	}
}

func TestOpenCodeV1CostDoesNotAccumulateAcrossTurns(t *testing.T) {
	s := newOpenCodeEventFixture()
	s.version = 1
	s.resetOpenCodeTurnUsageLocked()
	s.applyOpenCodeStepUsageLocked(map[string]any{"cost": 0.3, "tokens": map[string]any{"input": 1, "output": 1}})
	s.resetOpenCodeTurnUsageLocked()
	s.applyOpenCodeStepUsageLocked(map[string]any{"cost": 0.2, "tokens": map[string]any{"input": 1, "output": 1}})
	if math.Abs(s.lastUsage.TotalCostUSD-0.2) > 1e-9 {
		t.Fatalf("second-turn cost = %v", s.lastUsage.TotalCostUSD)
	}
}

func TestOpenCodeNumericArchiveAndV2Schema(t *testing.T) {
	if !openCodeSessionArchived(map[string]any{"archived": float64(123)}) || openCodeSessionArchived(map[string]any{"archived": float64(0)}) {
		t.Fatal("numeric archive timestamp was not interpreted correctly")
	}
	s := newOpenCodeEventFixture()
	s.version = 2
	if err := s.SetNextOutputSchema(map[string]any{"type": "object"}); err == nil {
		t.Fatal("v2 silently accepted an output schema it cannot enforce")
	}
}

func TestOpenCodeV2LateExecutionCannotSettleReplacement(t *testing.T) {
	for _, tc := range []struct{ late, current, want string }{
		{"succeeded", "failed", "byspace_turn_failed"},
		{"failed", "interrupted", "byspace_turn_canceled"},
		{"interrupted", "succeeded", "byspace_turn_completed"},
	} {
		t.Run(tc.late, func(t *testing.T) {
			s := newOpenCodeEventFixture()
			s.version, s.baseURL = 2, "http://opencode.test"
			started, accept := make(chan struct{}), make(chan struct{})
			s.httpClient = &http.Client{Transport: openCodeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
				close(started)
				select {
				case <-accept:
					return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			})}
			defer s.Close()
			execution := func(kind string, seq float64) {
				s.handleOpenCodeEvent(map[string]any{
					"type":    "session.execution." + kind,
					"durable": map[string]any{"aggregateID": s.sessionID, "seq": seq},
					"data":    map[string]any{"sessionID": s.sessionID, "error": map[string]any{"message": "native failure"}},
				})
			}
			execution("started", 1)
			// A local stop released the first turn before its native terminal arrived.
			s.finishOpenCodeTurnForID("turn-1", nil, true)
			terminals := make(chan map[string]any, 4)
			s.OnEvent(func(event map[string]any) {
				if strings.HasPrefix(openCodeString(event["type"]), "byspace_turn_") {
					terminals <- event
				}
			})
			if err := s.Prompt(t.Context(), "replacement", nil); err != nil {
				t.Fatal(err)
			}
			turnID, _ := s.ActiveTurn()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("prompt was not dispatched")
			}
			execution(tc.late, 2)
			if s.Status() != "running" || len(terminals) != 0 {
				t.Fatal("old execution settled the replacement before admission")
			}
			execution("started", 3)
			execution(tc.late, 2)
			execution(tc.current, 4)
			if len(terminals) != 0 {
				t.Fatal("settled before the prompt was accepted")
			}
			close(accept)
			select {
			case event := <-terminals:
				if event["turnId"] != turnID || event["type"] != tc.want || (tc.current == "failed" && event["error"] != "native failure") {
					t.Fatalf("terminal = %v", event)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("lost current execution terminal")
			}
			execution(tc.current, 4)
			if len(terminals) != 0 {
				t.Fatal("duplicate terminal")
			}
		})
	}
}

func TestOpenCodeV2ReplayAfterAdmission(t *testing.T) {
	s := newOpenCodeEventFixture()
	s.version = 2
	execution := func(kind string, seq int) {
		s.handleOpenCodeEvent(map[string]any{
			"type":    "session.execution." + kind,
			"durable": map[string]any{"aggregateID": s.sessionID, "seq": seq},
			"data":    map[string]any{"sessionID": s.sessionID},
		})
	}
	execution("started", 1)
	execution("succeeded", 2)
	s.status, s.activeTurnID = "running", "turn-2"
	execution("started", 1)
	execution("succeeded", 2)
	if s.Status() != "running" {
		t.Fatal("replayed terminal settled an accepted turn")
	}
	execution("started", 3)
	execution("failed", 4)
	if s.Status() != "idle" || s.lastError != "OpenCode execution failed" {
		t.Fatalf("status=%s error=%q", s.Status(), s.lastError)
	}
}

func TestOpenCodeLateTurnCompletionCannotSettleNewTurn(t *testing.T) {
	s := newOpenCodeEventFixture()
	s.activeTurnID = "turn-2"
	s.finishOpenCodeTurnForID("turn-1", errors.New("late failure"), false)
	if s.Status() != "running" || s.activeTurnID != "turn-2" || s.lastError != "" {
		t.Fatalf("status=%q turn=%q error=%q", s.Status(), s.activeTurnID, s.lastError)
	}
}

func TestOpenCodeCloseCancelsDispatchAndReleasesWaiter(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	client := &http.Client{Transport: openCodeRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		close(started)
		<-request.Context().Done()
		close(canceled)
		return nil, request.Context().Err()
	})}
	s := newOpenCodeEventFixture()
	s.baseURL, s.httpClient = "http://opencode.test", client
	s.status, s.activeTurnID = "idle", ""
	if err := s.Prompt(context.Background(), "hello", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("prompt was not dispatched")
	}
	waited := make(chan error, 1)
	go func() { waited <- s.WaitForFinish(context.Background()) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		registered := len(s.finishWaiters) == 1
		s.mu.Unlock()
		if registered {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter was not registered")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waited:
		if err == nil || !strings.Contains(err.Error(), "closed") {
			t.Fatalf("wait error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close left a prompt waiter blocked")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not cancel the in-flight dispatch")
	}
}

func TestOpenCodeCanceledDispatchSettlesItsOwnTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newOpenCodeEventFixture()
		s.status, s.activeTurnID = "idle", ""
		s.baseURL = "http://opencode.test"
		s.httpClient = &http.Client{Transport: openCodeRoundTripFunc(func(request *http.Request) (*http.Response, error) {
			<-request.Context().Done()
			return nil, request.Context().Err()
		})}
		ctx := context.Background()
		if err := s.Prompt(ctx, "hello", nil); err != nil {
			t.Fatal(err)
		}
		waiting := make(chan error, 1)
		go func() { waiting <- s.WaitForFinish(ctx) }()
		synctest.Wait() // Both dispatch and the first waiter are blocked.
		s.mu.Lock()
		s.dispatchCancel()
		s.mu.Unlock()
		synctest.Wait() // The second waiter arrives after the turn settled.
		if s.Status() != "idle" {
			t.Fatalf("canceled dispatch left the turn %s", s.Status())
		}
		if err := <-waiting; !errors.Is(err, context.Canceled) {
			t.Fatalf("registered waiter got %v, want context.Canceled", err)
		}
		if err := s.WaitForFinish(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("late waiter got %v, want context.Canceled", err)
		}

		if err := s.Prompt(ctx, "retry", nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		s.finishOpenCodeTurn(nil, false)
		synctest.Wait()
		if err := s.WaitForFinish(ctx); err != nil {
			t.Fatalf("successful retry inherited dispatch error: %v", err)
		}
	})
}

func TestOpenCodeAbortCannotCancelANewerTurn(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	client := &http.Client{Transport: openCodeRoundTripFunc(func(request *http.Request) (*http.Response, error) {
		close(started)
		<-release
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
	})}
	s := newOpenCodeEventFixture()
	s.baseURL, s.httpClient = "http://opencode.test", client
	s.status, s.activeTurnID = "running", "turn-1"
	aborted := make(chan error, 1)
	go func() { aborted <- s.Abort(context.Background()) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("abort was not dispatched")
	}
	s.finishOpenCodeTurnForID("turn-1", nil, false)
	s.mu.Lock()
	s.status, s.activeTurnID = "running", "turn-2"
	s.mu.Unlock()
	s.handleOpenCodeEvent(openCodeTestEvent("permission.asked", map[string]any{"sessionID": "session-1", "id": "next", "permission": "edit"}))
	close(release)
	if err := <-aborted; err != nil {
		t.Fatal(err)
	}
	if pending := s.PendingPermissions(); len(pending) != 1 || pending[0]["id"] != "next" {
		t.Fatalf("late abort changed next turn's permissions: %v", pending)
	}
	if s.Status() != "running" || s.activeTurnID != "turn-2" {
		t.Fatalf("late abort settled %q (%s)", s.activeTurnID, s.Status())
	}
}

func TestOpenCodeACPFallbackCannotPanicNativeArchive(t *testing.T) {
	if err := archiveOpenCodeNativeSession(context.Background(), &ACPSession{}, true); err == nil {
		t.Fatal("ACP fallback was reported as native OpenCode archive support")
	}
}
