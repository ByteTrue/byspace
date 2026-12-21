package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// The daemon and Claude adapter are real; only the external CLI is deterministic.
// Warmup is disabled so no unrelated provider is discovered or launched.
func claudeModeServer(t *testing.T, binary, provider string, extraEnv ...string) (*Server, *managedPi, *providers.ClaudeSession) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	home := t.TempDir()
	srv, err := New(Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if provider != "claude" {
		srv.store.SaveDaemonConfig(map[string]any{"providers": map[string]any{provider: map[string]any{"extends": "claude", "command": []any{binary}}}})
	}
	rec := coldAgent(t, srv, "agt_claude_mode", provider)
	mode := "default"
	rec.Config = &store.AgentConfig{ModeID: &mode}
	rec.LastModeID = &mode
	var session *providers.ClaudeSession
	srv.startProviderSession = func(cfg providers.LaunchConfig) (providers.ManagedSession, error) {
		if session != nil {
			t.Error("mode change replaced the running Claude session")
		}
		cfg.Cwd = home
		cfg.ProviderConfig = map[string]any{"command": []any{binary}}
		cfg.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+home, "BYSPACE_CLAUDE_CAPTURE="+filepath.Join(home, "wire.jsonl"), "BYSPACE_CLAUDE_REJECT_MODE=auto", "BYSPACE_CLAUDE_BAD_ACK_MODE=acceptEdits")
		cfg.Env = append(cfg.Env, extraEnv...)
		var err error
		session, err = providers.StartClaudeSession(cfg, binary)
		return session, err
	}
	mp, err := srv.startOrGetPiAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := session.GetCommands(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := session.SetModel(ctx, "claude", "sonnet"); err != nil {
		t.Fatal(err)
	}
	return srv, mp, session
}

func buildClaudeModeCLI(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "claude-mode.exe")
	if out, err := exec.Command("go", "build", "-o", binary, "../agent/providers/testdata/claude-mode").CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	return binary
}

func assertClaudeMode(t *testing.T, srv *Server, mp *managedPi, want string) {
	t.Helper()
	rec, err := srv.store.GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Config == nil || rec.Config.ModeID == nil || *rec.Config.ModeID != want || rec.LastModeID == nil || *rec.LastModeID != want {
		t.Fatalf("persisted mode: %+v", rec)
	}
	payload := srv.buildAgentSnapshotPayload(mp.recordSnapshot())
	mode, ok := payload["currentModeId"].(*string)
	if !ok || mode == nil || *mode != want {
		t.Fatalf("displayed mode: %v", payload["currentModeId"])
	}
	cold, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if cold.Config == nil || cold.Config.ModeID == nil || *cold.Config.ModeID != want || cold.LastModeID == nil || *cold.LastModeID != want {
		t.Fatalf("mode after reopening persistence: %+v", cold)
	}
}

func TestClaudeRejectedModeLeavesDaemonStateUnchanged(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	for _, provider := range []string{"claude", "custom-claude"} {
		t.Run(provider, func(t *testing.T) {
			srv, mp, session := claudeModeServer(t, binary, provider)
			before, _ := session.GetState(t.Context())
			for _, bundle := range []bool{false, true} {
				for _, tc := range []struct{ mode, errorText string }{
					{"auto", "refused by policy"}, {"invalid-mode", "invalid mode"}, {"", "invalid mode"},
					{"acceptEdits", "invalid Claude control response"},
				} {
					mode := tc.mode
					sink := &recordingSink{}
					req := map[string]any{"requestId": "mode", "agentId": mp.recordSnapshot().ID, "modeId": mode}
					if bundle {
						req["config"] = map[string]any{"modeId": mode}
						srv.handleAgentConfigApply(t.Context(), sink, request(t, req))
					} else {
						srv.handleSetAgentMode(t.Context(), sink, request(t, req))
					}
					response := responsePayload(t, sink)
					errorText, _ := response["error"].(string)
					if response["accepted"] != false || !strings.Contains(errorText, tc.errorText) {
						t.Errorf("bundle=%t mode=%q response=%v", bundle, mode, response)
					}
					assertClaudeMode(t, srv, mp, "default")
				}
			}
			after, _ := session.GetState(t.Context())
			if before.SessionID != after.SessionID || before.SessionFile != after.SessionFile {
				t.Fatalf("session changed: %+v -> %+v", before, after)
			}
		})
	}
}

func TestClaudeObservedPlanExitUpdatesDaemonMode(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	srv, mp, session := claudeModeServer(t, binary, "claude")
	sink := &recordingSink{}
	srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"requestId": "plan", "agentId": mp.recordSnapshot().ID, "modeId": "plan"}))
	if response := responsePayload(t, sink); response["accepted"] != true {
		t.Fatalf("plan response: %v", response)
	}
	assertClaudeMode(t, srv, mp, "plan")
	if _, err := session.SetModel(t.Context(), "claude", "observe-default"); err != nil {
		t.Fatal(err)
	}
	assertClaudeMode(t, srv, mp, "default")
	cold, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
	if err != nil {
		t.Fatal(err)
	}
	if cold.Config == nil || cold.Config.ModeID == nil || *cold.Config.ModeID != "default" {
		t.Fatalf("observed mode not persisted: %+v", cold)
	}
}

func TestClaudePlanModeAcknowledgementAndPersistence(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	for _, bundle := range []bool{false, true} {
		t.Run(map[bool]string{false: "mode request", true: "config bundle"}[bundle], func(t *testing.T) {
			srv, mp, session := claudeModeServer(t, binary, "claude", "BYSPACE_CLAUDE_HOLD_MODE=plan")
			before, _ := session.GetState(t.Context())
			pending := make(chan struct{}, 1)
			unsubscribe := session.OnEvent(func(event map[string]any) {
				if event["subtype"] == "fixture_mode_pending" {
					pending <- struct{}{}
				}
			})
			defer unsubscribe()
			sink := &recordingSink{}
			req := map[string]any{"requestId": "enter-plan", "agentId": mp.recordSnapshot().ID, "modeId": "plan"}
			req["config"] = map[string]any{"modeId": "plan"}
			raw := request(t, req)
			done := make(chan struct{})
			go func() {
				defer close(done)
				if bundle {
					srv.handleAgentConfigApply(t.Context(), sink, raw)
				} else {
					srv.handleSetAgentMode(t.Context(), sink, raw)
				}
			}()
			select {
			case <-pending:
			case <-time.After(5 * time.Second):
				t.Fatal("mode control did not reach CLI")
			}
			assertClaudeMode(t, srv, mp, "default")
			if sink.count() != 0 {
				t.Fatal("daemon answered before native acknowledgement")
			}
			if _, err := session.SetModel(t.Context(), "claude", "release-mode"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("mode request did not finish")
			}
			if response := responsePayload(t, sink); response["accepted"] != true {
				t.Fatalf("plan response: %v", response)
			}
			assertClaudeMode(t, srv, mp, "plan")

			if err := session.Prompt(t.Context(), "work during the mode switch", nil); err != nil {
				t.Fatal(err)
			}
			sink = &recordingSink{}
			srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"requestId": "exit-plan", "agentId": mp.recordSnapshot().ID, "modeId": "bypassPermissions"}))
			if response := responsePayload(t, sink); response["accepted"] != true || response["notice"] != nil {
				t.Fatalf("live response: %v", response)
			}
			assertClaudeMode(t, srv, mp, "bypassPermissions")
			after, _ := session.GetState(t.Context())
			if after.SessionID != before.SessionID || after.SessionFile != before.SessionFile || !after.IsStreaming {
				t.Fatalf("mode interrupted session: %+v -> %+v", before, after)
			}
			srv.agentPersistence.Wait()
			cold, err := store.New(srv.homeDir).GetAgent(mp.recordSnapshot().ID)
			if err != nil {
				t.Fatal(err)
			}
			if cold.Config == nil || cold.Config.ModeID == nil || *cold.Config.ModeID != "bypassPermissions" || cold.Persistence == nil || cold.Persistence.SessionID != before.SessionID {
				t.Fatalf("cold persistence: %+v", cold)
			}
		})
	}
}
