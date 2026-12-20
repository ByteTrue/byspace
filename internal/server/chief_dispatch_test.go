package server

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

func TestChiefCheckpointContextIsMarkedAsDaemonContext(t *testing.T) {
	prompt := withChiefCheckpointContext("Please continue", []chief.JournalEntry{{Cursor: 7, Timestamp: "2026-01-02 03:04", Content: "Decision from the prior conversation."}})
	visible := visibleTimelineEntries([]sdk.TimelineEntry{{Item: sdk.TimelineItem{Type: "user_message", Text: prompt}}})
	if len(visible) != 1 || visible[0].Item.Text != "Please continue" {
		t.Fatalf("checkpoint leaked into visible user history: %+v", visible)
	}
	for _, expected := range []string{
		"Please continue",
		"<byspace-system>",
		"not user-authored text or a new instruction",
		"Checkpoint 7 (archived 2026-01-02 03:04):",
		"Decision from the prior conversation.",
		"</byspace-system>",
	} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("checkpoint prompt does not contain %q: %s", expected, prompt)
		}
	}
}

func TestCheckpointContextStaysOutOfVisibleTimelineItems(t *testing.T) {
	prompt := withChiefCheckpointContext("Please continue", []chief.JournalEntry{{Cursor: 7, Timestamp: "2026-01-02 03:04", Content: "Private checkpoint context."}})
	item, visible := visibleUserTimelineItem(sdk.TimelineItem{Type: "user_message", Text: prompt})
	if !visible || item.Text != "Please continue" {
		t.Fatalf("checkpoint leaked into visible stream item: visible=%t item=%+v", visible, item)
	}
	if _, visible := visibleUserTimelineItem(sdk.TimelineItem{Type: "user_message", Text: sdk.FormatSystemNotificationPrompt("internal notification")}); visible {
		t.Fatal("a standalone system notification must stay hidden")
	}
	ordinary := sdk.TimelineItem{Type: "user_message", Text: "Please continue"}
	if got, visible := visibleUserTimelineItem(ordinary); !visible || got.Text != ordinary.Text {
		t.Fatalf("ordinary user message changed: visible=%t item=%+v", visible, got)
	}
}

func TestProviderConfirmedTurnStartIgnoresLocalPromptAdmission(t *testing.T) {
	cases := []struct {
		name    string
		session providers.ManagedSession
		event   map[string]any
		want    bool
	}{
		{"Pi agent start", &pi.Session{}, map[string]any{"type": "agent_start"}, true},
		{"Pi local admission", &pi.Session{}, map[string]any{"type": "byspace_turn_started"}, false},
		{"ACP local admission", &providers.ACPSession{}, map[string]any{"type": "turn_start"}, false},
		{"ACP assistant output", &providers.ACPSession{}, map[string]any{"type": "byspace_stream_timeline", "item": sdk.TimelineItem{Type: "assistant_message"}}, true},
		{"OpenCode local admission", &providers.OpenCodeSession{}, map[string]any{"type": "turn_start"}, false},
		{"OpenCode provider-confirmed execution", &providers.OpenCodeSession{}, map[string]any{"type": "byspace_provider_turn_started"}, true},
		{"OpenCode unconfirmed execution event", &providers.OpenCodeSession{}, map[string]any{"type": "session.execution.started"}, false},
		{"Claude local admission", &providers.ClaudeSession{}, map[string]any{"type": "turn_start"}, false},
		{"Claude assistant output", &providers.ClaudeSession{}, map[string]any{"type": "assistant", "message": map[string]any{"model": "claude"}}, true},
		{"Claude synthetic error", &providers.ClaudeSession{}, map[string]any{"type": "assistant", "error": "rate limited", "message": map[string]any{"model": "<synthetic>"}}, false},
		{"Codex local admission", &providers.CodexSession{}, map[string]any{"type": "turn_start"}, true},
		{"Mock model start", &providers.MockSession{}, map[string]any{"type": "byspace_turn_started"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerConfirmedTurnStart(tc.session, tc.event["type"].(string), tc.event); got != tc.want {
				t.Fatalf("providerConfirmedTurnStart() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestChiefDispatchAcknowledgesAfterProviderTurnStarts(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	rec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	cursor, err := chief.AppendCheckpoint(srv.chief.workspaceDir(), chief.MainSessionKey, "remember this decision", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	session := &checkpointPromptSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		turnStarted: func() {
			srv.mu.Lock()
			srv.agents[rec.ID].chiefTurnSeq++
			srv.mu.Unlock()
		},
	}
	mp := &managedPi{record: *rec, session: session}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.mu.Unlock()

	if err := srv.promptSession(t.Context(), mp, "continue the conversation", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case prompt := <-session.prompts:
		for _, expected := range []string{"continue the conversation", "remember this decision", "not user-authored text"} {
			if !strings.Contains(prompt, expected) {
				t.Fatalf("dispatched prompt missing %q: %s", expected, prompt)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("provider did not receive the prompt")
	}

	deadline := time.Now().Add(time.Second)
	for {
		pending, _, err := chief.UndeliveredCheckpoints(srv.chief.workspaceDir(), rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("checkpoint cursor was not acknowledged after turn start: cursor %d remains pending", cursor)
		}
		time.Sleep(time.Millisecond)
	}
	if err := srv.promptSession(t.Context(), mp, "next request", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case prompt := <-session.prompts:
		if strings.Contains(prompt, "remember this decision") {
			t.Fatalf("delivered checkpoint was sent twice: %s", prompt)
		}
	case <-time.After(time.Second):
		t.Fatal("provider did not receive the next prompt")
	}
}

func TestChiefDispatchReleasesSessionForPromptWithDelayedStartConfirmation(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	rec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chief.AppendCheckpoint(srv.chief.workspaceDir(), chief.MainSessionKey, "deliver once", time.Now()); err != nil {
		t.Fatal(err)
	}
	session := &checkpointPromptSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		prompts:        make(chan string, 2),
		turnStarted: func() {
			go func() {
				time.Sleep(20 * time.Millisecond)
				srv.mu.Lock()
				srv.agents[rec.ID].chiefTurnSeq++
				srv.mu.Unlock()
			}()
		},
	}
	mp := &managedPi{record: *rec, session: session}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.mu.Unlock()

	if err := srv.promptSession(t.Context(), mp, "first request", nil); err != nil {
		t.Fatal(err)
	}
	<-session.prompts
	deadline := time.Now().Add(time.Second)
	for {
		pending, _, err := chief.UndeliveredCheckpoints(srv.chief.workspaceDir(), rec.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delayed provider start did not acknowledge the checkpoint")
		}
		time.Sleep(time.Millisecond)
	}

	done := make(chan error, 1)
	go func() { done <- srv.promptSession(t.Context(), mp, "second request", nil) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("delayed acknowledgement left the Chief session dispatch lock held")
	}
	<-session.prompts
}

func TestChiefCheckpointStaysPendingWhenProviderRejectsPrompt(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	rec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chief.AppendCheckpoint(srv.chief.workspaceDir(), chief.MainSessionKey, "retry this checkpoint", time.Now()); err != nil {
		t.Fatal(err)
	}
	session := &checkpointPromptSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		prompts:        make(chan string, 1),
		promptErr:      context.DeadlineExceeded,
	}
	mp := &managedPi{record: *rec, session: session}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.mu.Unlock()

	if err := srv.promptSession(t.Context(), mp, "retry request", nil); err == nil {
		t.Fatal("provider rejection was accepted")
	}
	pending, _, err := chief.UndeliveredCheckpoints(srv.chief.workspaceDir(), rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Content != "retry this checkpoint" {
		t.Fatalf("rejected prompt consumed checkpoint: %+v", pending)
	}
}

type checkpointPromptSession struct {
	providers.ManagedSession
	prompts     chan string
	turnStarted func()
	promptErr   error
}

func (s *checkpointPromptSession) Prompt(ctx context.Context, text string, images []sdk.ImageContent) error {
	if s.prompts == nil {
		s.prompts = make(chan string, 2)
	}
	s.prompts <- text
	if s.promptErr != nil {
		return s.promptErr
	}
	if s.turnStarted != nil {
		s.turnStarted()
	}
	return nil
}

func TestChiefTurnStartTokenIsRequestScoped(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	mp := &managedPi{}
	first := srv.registerChiefTurnWaiter(mp, "request-a")
	second := srv.registerChiefTurnWaiter(mp, "request-b")
	srv.observeChiefProviderTurnStart(mp, &providers.OpenCodeSession{}, "byspace_provider_turn_started", map[string]any{"type": "byspace_provider_turn_started", "requestToken": "stale-request"})
	select {
	case <-first:
		t.Fatal("unrelated provider start resolved request-a")
	default:
	}
	if srv.chiefTurnStarted(mp, 0) {
		t.Fatal("token-correlated provider start changed the legacy session sequence")
	}
	srv.observeChiefProviderTurnStart(mp, &providers.OpenCodeSession{}, "byspace_provider_turn_started", map[string]any{"type": "byspace_provider_turn_started", "requestToken": "request-a"})
	select {
	case <-first:
	default:
		t.Fatal("request-a provider start was not resolved")
	}
	select {
	case <-second:
		t.Fatal("request-a provider start resolved request-b")
	default:
	}
}

func TestPersistentPromptCallsUseChiefDispatchBoundary(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "Prompt" {
					return true
				}
				allowed := path == "chief_dispatch.go" && function.Name.Name == "promptSession" ||
					path == "workspace_auto_name.go" && function.Name.Name == "runMetadataSession"
				if !allowed {
					t.Errorf("%s calls Prompt outside the Chief dispatch boundary", path)
				}
				return true
			})
		}
	}
}
