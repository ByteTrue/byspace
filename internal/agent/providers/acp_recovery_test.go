package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The peer uses only synthetic ACP wire data and the test executable.
func TestACPRecoveryPeer(t *testing.T) {
	scenario := os.Getenv("BYSPACE_ACP_RECOVERY_PEER")
	if scenario == "" {
		return
	}
	code := runACPRecoveryPeer(scenario)
	os.Exit(code)
}

func recoveryLaunch(t *testing.T, scenario string) (LaunchConfig, ProviderSpec) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return LaunchConfig{Provider: "recovery", Cwd: t.TempDir(), Env: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "BYSPACE_ACP_RECOVERY_PEER=" + scenario}}, ProviderSpec{ID: "recovery", Label: "Recovery", Binary: exe, DefaultArgs: []string{"-test.run=^TestACPRecoveryPeer$"}}
}

func runACPRecoveryPeer(scenario string) int {
	defer func() {
		if path := os.Getenv("BYSPACE_ACP_EXIT_FILE"); path != "" {
			_ = os.WriteFile(path, []byte("exited"), 0o600)
		}
	}()
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	update := func(id, kind, text string) {
		_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": id, "update": map[string]any{"sessionUpdate": kind, "content": map[string]any{"type": "text", "text": text}}}})
	}
	page := 0
	var promptID any
	loadedSession := ""
	for {
		var req map[string]any
		if err := decoder.Decode(&req); err != nil {
			if err == io.EOF {
				return 0
			}
			return 2
		}
		params, _ := req["params"].(map[string]any)
		result := map[string]any{}
		switch req["method"] {
		case "initialize":
			if scenario == "noisy-init" {
				fmt.Fprintln(os.Stderr, strings.Repeat("noise", 20000))
				for i := 0; i < 200; i++ {
					fmt.Fprintln(os.Stderr, strings.Repeat("n", 100))
				}
				fmt.Fprintln(os.Stderr, "opaque-fixture-value")
				fmt.Fprintln(os.Stderr, "connect https://user:pass@example.test/?code=fixture-code")
				fmt.Fprintln(os.Stderr, "cannot load fixture adapter")
				return 7
			}
			if scenario == "crash-init" {
				fmt.Fprintln(os.Stderr, "API_KEY=fixture-secret-123")
				fmt.Fprintln(os.Stderr, "Authorization: Bearer fixture-bearer-123")
				fmt.Fprintln(os.Stderr, "cannot load fixture adapter")
				return 7
			}
			result["agentCapabilities"] = map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"list": map[string]any{}}}
			if scenario == "close-history" {
				result["agentCapabilities"] = map[string]any{"loadSession": true, "sessionCapabilities": map[string]any{"list": map[string]any{}, "close": map[string]any{}}}
			}
			if scenario == "bounded" || scenario == "duplicate-pages" {
				result["agentCapabilities"] = map[string]any{"sessionCapabilities": map[string]any{"list": map[string]any{}}}
			}
		case "session/list":
			if scenario == "close-history" {
				result["sessions"] = []any{map[string]any{"sessionId": "conversation", "cwd": "/fixture"}, map[string]any{"sessionId": "another-conversation", "cwd": "/fixture"}}
				break
			}
			if scenario == "bounded" || scenario == "duplicate-pages" {
				rows := []any{}
				for i := 0; i < 600; i++ {
					id := fmt.Sprintf("session-%d", i)
					if scenario == "duplicate-pages" {
						id = "repeated"
					}
					rows = append(rows, map[string]any{"sessionId": id, "cwd": "/fixture"})
				}
				result["sessions"] = rows
				page++
				result["nextCursor"] = fmt.Sprint(page)
				break
			}
			if scenario == "cancel-load" {
				result["sessions"] = []any{map[string]any{"sessionId": "blocked", "cwd": "/fixture"}}
				break
			}
			result["sessions"] = []any{
				map[string]any{"sessionId": "empty", "cwd": "/fixture"},
				map[string]any{"sessionId": "unreadable", "cwd": "/fixture", "title": "Keep unreadable"},
				map[string]any{"sessionId": "malformed", "cwd": "/fixture"},
				map[string]any{"sessionId": "conversation", "cwd": "/fixture", "title": "Native title", "updatedAt": "2025-02-03T04:05:06Z"},
				map[string]any{"sessionId": "assistant-only", "cwd": "/fixture"},
			}
		case "session/new":
			result["sessionId"] = "restored"
		case "session/set_config_option":
			id, _ := params["configId"].(string)
			value, _ := params["value"].(string)
			result["configOptions"] = recoveryOptions(id, value)
		case "session/prompt":
			if scenario == "crash-prompt" {
				fmt.Fprintln(os.Stderr, "fixture runtime crashed")
				return 9
			}
			if scenario == "disconnect" {
				_ = os.Stdout.Close()
				var ignored any
				_ = decoder.Decode(&ignored)
				return 0
			}
			if scenario == "cancel-prompt" {
				promptID = req["id"]
				continue
			}
			result["stopReason"] = "end_turn"
		case "session/cancel":
			if scenario == "cancel-prompt" {
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": promptID, "result": map[string]any{"stopReason": "cancelled"}})
				continue
			}
		case "session/close":
			loadedSession = ""
		case "session/load":
			if scenario == "close-history" {
				if loadedSession != "" {
					_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "error": map[string]any{"code": -32000, "message": "previous history is still open"}})
					continue
				}
				loadedSession, _ = params["sessionId"].(string)
			}
			if scenario == "cancel-load" {
				_ = os.WriteFile(os.Getenv("BYSPACE_ACP_READY_FILE"), []byte("ready"), 0600)
				var ignored any
				_ = decoder.Decode(&ignored)
				return 0
			}
			if scenario == "restore" || scenario == "metadata" {
				result["configOptions"] = recoveryOptions("", "")
				if scenario == "metadata" {
					for _, patch := range []map[string]any{{"title": "Native restored title", "updatedAt": "2025-02-03T04:05:06Z"}, {"updatedAt": "2025-02-04T04:05:06Z"}, {"title": "Native latest title"}} {
						patch["sessionUpdate"] = "session_info_update"
						_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": params["sessionId"], "update": patch}})
					}
				}
				break
			}
			id, _ := params["sessionId"].(string)
			switch id {
			case "unreadable":
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "error": map[string]any{"code": -32000, "message": "fixture history unavailable"}})
				continue
			case "malformed":
				result = nil
			case "conversation", "another-conversation":
				update("other-session", "user_message_chunk", "not our preview")
				update(id, "user_message_chunk", "first ")
				update(id, "user_message_chunk", "question")
				update(id, "agent_message_chunk", "answer")
				update(id, "user_message_chunk", "last question")
			case "assistant-only":
				update(id, "agent_message_chunk", "answer without prompt")
			}
		default:
			return 3
		}
		if err := encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 4
		}
	}
}

func TestACPRecoveryDiscoveryKeepsUnreadableAndPreviewsConversation(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "discovery")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entries, err := ListACPSessions(ctx, cfg, spec, "", cfg.Cwd, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("sessions = %+v; want unreadable, malformed, conversation, assistant-only", entries)
	}
	if entries[0].ProviderHandleID != "unreadable" || entries[1].ProviderHandleID != "malformed" || entries[2].ProviderHandleID != "conversation" || entries[3].ProviderHandleID != "assistant-only" {
		t.Fatalf("sessions = %+v", entries)
	}
	chat := entries[2]
	if chat.FirstPromptPreview == nil || *chat.FirstPromptPreview != "first question" || chat.LastPromptPreview == nil || *chat.LastPromptPreview != "last question" || chat.Title != "Native title" || chat.LastActivityAt != "2025-02-03T04:05:06Z" {
		t.Fatalf("conversation = %+v", chat)
	}
	if entries[0].FirstPromptPreview != nil || entries[1].FirstPromptPreview != nil || entries[3].FirstPromptPreview != nil {
		t.Fatal("invented a prompt for unreadable or assistant-only history")
	}
	if strings.Contains(*chat.FirstPromptPreview, "other") {
		t.Fatal("mixed native sessions")
	}
}

func recoveryOptions(changed, value string) []any {
	options := []any{}
	for _, row := range []struct{ id, category, current, other string }{
		{"model", "model", "native-model", "requested-model"},
		{"mode", "mode", "native-mode", "requested-mode"},
		{"thinking", "thought_level", "low", "high"},
	} {
		current := row.current
		if changed == row.id {
			current = value
		}
		options = append(options, map[string]any{"id": row.id, "category": row.category, "currentValue": current, "options": []any{map[string]any{"value": row.current, "name": row.current}, map[string]any{"value": row.other, "name": row.other}}})
	}
	return options
}

func TestACPRecoveryAppliesExplicitResumeOverride(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "restore")
	cfg.SessionHandle = "restored"
	cfg.ApplyResumeOverrides = true
	cfg.Model = "requested-model"
	s, err := startACPSession(t.Context(), cfg, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, err := s.GetState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.Model == nil || state.Model.ID != "requested-model" || state.ThinkingLevel != "low" {
		t.Fatalf("state=%+v", state)
	}
}

func TestACPRecoveryStartupExitDiagnostics(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "crash-init")
	_, err := startACPSession(t.Context(), cfg, spec, "")
	if err == nil {
		t.Fatal("startup succeeded")
	}
	message := err.Error()
	if !strings.Contains(message, "exit status 7") || !strings.Contains(message, "cannot load fixture adapter") {
		t.Fatalf("diagnostic=%q", message)
	}
	if strings.Contains(message, "fixture-sensitive") || strings.Contains(message, "fixture-bearer") {
		t.Fatalf("unsafe diagnostic=%q", message)
	}
}

func TestACPRecoveryRestoredTitleSurvivesPartialUpdates(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "metadata")
	cfg.SessionHandle = "restored"
	s, err := startACPSession(t.Context(), cfg, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, err := s.GetState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if state.SessionName != "Native latest title" || state.LastActivityAt != "2025-02-04T04:05:06Z" {
		t.Fatalf("session metadata=%+v", state)
	}
}

func TestACPRecoveryNoisyStderrIsBoundedAndSanitized(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "noisy-init")
	cfg.Env = append(cfg.Env, "SYNTHETIC_TOKEN=opaque-fixture-value")
	_, err := startACPSession(t.Context(), cfg, spec, "")
	if err == nil {
		t.Fatal("startup succeeded")
	}
	message := err.Error()
	if len(message) > 4200 {
		t.Fatalf("unbounded diagnostic: %d bytes", len(message))
	}
	if !strings.Contains(message, "exit status 7") || !strings.Contains(message, "cannot load fixture adapter") {
		t.Fatalf("missing actionable diagnostic: %q", message)
	}
	for _, secret := range []string{"opaque-fixture-value", "fixture-code", "example.test"} {
		if strings.Contains(message, secret) {
			t.Fatalf("leaked %q in diagnostic", secret)
		}
	}
}

func TestACPRecoveryDiscoveryScanBound(t *testing.T) {
	for _, scenario := range []string{"bounded", "duplicate-pages"} {
		t.Run(scenario, func(t *testing.T) {
			cfg, spec := recoveryLaunch(t, scenario)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			entries, err := ListACPSessions(ctx, cfg, spec, "", cfg.Cwd, 10000)
			if err != nil {
				t.Fatal(err)
			}
			want := 500
			if scenario == "duplicate-pages" {
				want = 1
			}
			if len(entries) != want {
				t.Fatalf("scanned %d visible sessions, want %d", len(entries), want)
			}
		})
	}
}

func TestACPRecoveryDiscoveryCancellation(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "cancel-load")
	ready := filepath.Join(t.TempDir(), "ready")
	cfg.Env = append(cfg.Env, "BYSPACE_ACP_READY_FILE="+ready)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := ListACPSessions(ctx, cfg, spec, "", cfg.Cwd, 10); done <- err }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatal("fixture did not receive load request")
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation=%v", err)
		}
	case <-deadline.C:
		t.Fatal("discovery did not release canceled process")
	}
}

func TestACPRecoveryRuntimeExitAndDisconnect(t *testing.T) {
	for _, scenario := range []string{"crash-prompt", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			cfg, spec := recoveryLaunch(t, scenario)
			exitFile := filepath.Join(t.TempDir(), "exited")
			cfg.Env = append(cfg.Env, "BYSPACE_ACP_EXIT_FILE="+exitFile)
			s, err := startACPSession(t.Context(), cfg, spec, "")
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := s.Prompt(ctx, "fixture prompt", nil); err != nil {
				t.Fatal(err)
			}
			err = s.WaitForFinish(ctx)
			if err == nil {
				t.Fatal("disconnected turn succeeded")
			}
			if scenario == "crash-prompt" && (!strings.Contains(err.Error(), "exit status 9") || !strings.Contains(s.LastError(), "fixture runtime crashed")) {
				t.Fatalf("crash diagnostic=%v / %s", err, s.LastError())
			}
			if scenario == "disconnect" && !strings.Contains(s.LastError(), "connection closed") {
				t.Fatalf("disconnect diagnostic=%s", s.LastError())
			}
			if s.Status() != "closed" {
				t.Fatalf("status=%s", s.Status())
			}
			for {
				if _, err := os.Stat(exitFile); err == nil {
					break
				}
				select {
				case <-ctx.Done():
					t.Fatal("disconnected subprocess was not released")
				case <-time.After(time.Millisecond):
				}
			}
		})
	}
}

func TestACPRecoveryCancellationIsNotCrash(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "cancel-prompt")
	s, err := startACPSession(t.Context(), cfg, spec, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "fixture prompt", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Abort(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.WaitForFinish(ctx); !errors.Is(err, ErrACPTurnCanceled) {
		t.Fatalf("cancel=%v", err)
	}
	if s.Status() != "idle" || s.LastError() != "" {
		t.Fatalf("cancelled session status=%s error=%s", s.Status(), s.LastError())
	}
}

func TestACPRecoveryDiscoveryReleasesLoadedHistory(t *testing.T) {
	cfg, spec := recoveryLaunch(t, "close-history")
	entries, err := ListACPSessions(t.Context(), cfg, spec, "", cfg.Cwd, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[1].FirstPromptPreview == nil || *entries[1].FirstPromptPreview != "first question" {
		t.Fatalf("second history was unavailable: %+v", entries)
	}
}
