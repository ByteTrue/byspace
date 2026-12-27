package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

func TestChiefCheckpointContextIsMarkedAsDaemonContext(t *testing.T) {
	prompt := withChiefCheckpointContext("Please continue", chiefCheckpointContext{entries: []chief.JournalEntry{{Cursor: 7, Timestamp: "2026-01-02 03:04", Content: "Decision from the prior conversation."}}})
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
	prompt := withChiefCheckpointContext("Please continue", chiefCheckpointContext{entries: []chief.JournalEntry{{Cursor: 7, Timestamp: "2026-01-02 03:04", Content: "Private checkpoint context."}}})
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
		{"Pi agent preparation", &pi.Session{}, map[string]any{"type": "agent_start"}, false},
		{"Pi local admission", &pi.Session{}, map[string]any{"type": "byspace_turn_started"}, false},
		{"ACP local admission", &providers.ACPSession{}, map[string]any{"type": "turn_start"}, false},
		{"ACP assistant output", &providers.ACPSession{}, map[string]any{"type": "byspace_stream_timeline", "item": sdk.TimelineItem{Type: "assistant_message"}}, true},
		{"OpenCode local admission", &providers.OpenCodeSession{}, map[string]any{"type": "turn_start"}, false},
		{"OpenCode provider-confirmed execution", &providers.OpenCodeSession{}, map[string]any{"type": "byspace_provider_turn_started"}, true},
		{"OpenCode unconfirmed execution event", &providers.OpenCodeSession{}, map[string]any{"type": "session.execution.started"}, false},
		{"Claude local admission", &providers.ClaudeSession{}, map[string]any{"type": "turn_start"}, false},
		{"Claude assistant output", &providers.ClaudeSession{}, map[string]any{"type": "assistant", "message": map[string]any{"model": "claude"}}, true},
		{"Claude synthetic error", &providers.ClaudeSession{}, map[string]any{"type": "assistant", "error": "rate limited", "message": map[string]any{"model": "<synthetic>"}}, false},
		{"Codex native start", &providers.CodexSession{}, map[string]any{"type": "turn_start"}, true},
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

type checkpointPromptSession struct {
	providers.ManagedSession
	prompt func(context.Context, string) error
}

func (s *checkpointPromptSession) Prompt(ctx context.Context, text string, _ []sdk.ImageContent) error {
	return s.prompt(ctx, text)
}

func TestChiefDispatchAcknowledgesAfterProviderTurnStarts(t *testing.T) {
	for _, result := range []string{"started", "delayed", "rejected", "failed", "canceled", "completed"} {
		t.Run(result, func(t *testing.T) {
			srv := newTestServer(t, t.TempDir())
			rec, err := srv.chief.EnsureMainAgent()
			if err != nil {
				t.Fatal(err)
			}
			ws := srv.chief.workspaceDir()
			if _, err := chief.AppendCheckpoint(ws, chief.MainSessionKey, "remember this decision", time.Unix(123, 0)); err != nil {
				t.Fatal(err)
			}
			session := &checkpointPromptSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd})}
			mp := &managedAgent{record: *rec, session: session}
			srv.mu.Lock()
			srv.agents[rec.ID] = mp
			srv.mu.Unlock()
			provider := &pi.Session{}
			event := func(kind, turn, token string) {
				srv.observeChiefProviderTurnStart(mp, provider, kind, map[string]any{"turnId": turn, "requestToken": token})
			}
			var prompts []string
			var token string
			session.prompt = func(ctx context.Context, text string) error {
				prompts = append(prompts, text)
				token = sdk.RequestToken(ctx)
				turn := fmt.Sprint(len(prompts))
				event("byspace_turn_started", turn, "")
				if len(prompts) == 1 && result == "rejected" {
					return context.Canceled
				}
				if len(prompts) > 1 || result == "started" {
					event("byspace_provider_turn_started", turn, token)
				}
				return nil
			}
			err = srv.promptSession(t.Context(), mp, "continue", nil, "")
			if (result == "rejected" && err != context.Canceled) || (result != "rejected" && err != nil) {
				t.Fatalf("prompt: %v", err)
			}
			if token == "" || len(prompts) != 1 || !strings.HasPrefix(prompts[0], "continue\n\n<byspace-system>") || !strings.Contains(prompts[0], "remember this decision") {
				t.Fatalf("first prompt: %q", prompts)
			}
			event("byspace_provider_turn_started", "1", "stale")
			event("byspace_turn_failed", "previous", "")
			assertPending := func(want int) {
				t.Helper()
				pending, _, err := chief.UndeliveredCheckpoints(ws, rec.ID)
				if err != nil || len(pending) != want {
					t.Fatalf("want %d pending, got %v: %v", want, pending, err)
				}
			}
			if result != "started" {
				assertPending(1)
			}
			switch result {
			case "delayed":
				event("byspace_provider_turn_started", "1", token)
			case "failed", "canceled", "completed":
				event("byspace_turn_"+result, "1", "")
				event("byspace_provider_turn_started", "1", token) // cannot undo a terminal outcome
			}
			// The next dispatch serializes behind any asynchronous confirmation.
			if err := srv.promptSession(t.Context(), mp, "next", nil, ""); err != nil {
				t.Fatal(err)
			}
			wantRetry := result != "started" && result != "delayed"
			if len(prompts) != 2 || strings.Contains(prompts[1], "remember this decision") != wantRetry {
				t.Fatalf("retry = %t, prompts: %q", wantRetry, prompts)
			}
			assertPending(0)
		})
	}
}
