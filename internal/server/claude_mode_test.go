package server

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

// The daemon and Claude adapter are real; only the external CLI is deterministic.
// The fixture owns its command, and unrelated providers stay isolated on lazy reads too.
func claudeModeServer(t *testing.T, binary, provider string, extraEnv ...string) (*Server, *managedAgent, *providers.ClaudeSession) {
	t.Helper()
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	home := t.TempDir()
	config := map[string]any{"command": []any{binary}, "enabled": true}
	if provider != "claude" {
		config["extends"] = "claude"
	}
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{provider: config}}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rec := coldAgent(t, srv, "agt_claude_mode", provider)
	mode := "default"
	rec.Config = &store.AgentConfig{ModeID: &mode}
	rec.LastModeID = &mode
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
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
	mp, err := srv.startOrGetAgent(rec)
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

func assertClaudeMode(t *testing.T, srv *Server, mp *managedAgent, want string) {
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

// This fixture exercises the server's event subscription without launching a provider process.
func claudeModeOwnershipServer(t *testing.T) (*Server, *managedAgent, *idleStubSession) {
	t.Helper()
	srv := newStubFactoryTestServer(t, "claude", "")
	rec := coldAgent(t, srv, "agt_claude_stale_mode", "claude")
	mode := "plan"
	rec.Config = &store.AgentConfig{ModeID: &mode}
	rec.LastModeID = &mode
	if err := srv.store.UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	oldSession := &idleStubSession{}
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		return oldSession, nil
	}
	old, err := srv.startOrGetAgent(rec)
	if err != nil {
		t.Fatal(err)
	}
	return srv, old, oldSession
}

func TestClaudeObservedModeIgnoresReplacedSession(t *testing.T) {
	srv, old, oldSession := claudeModeOwnershipServer(t)
	srv.startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		return &idleStubSession{}, nil
	}
	current, err := srv.restartAgentSession(t.Context(), old)
	if err != nil {
		t.Fatal(err)
	}
	srv.agentPersistence.Wait()
	sink := attachTestBroadcastClient(t, srv)
	srv.mu.Lock()
	srv.timelineViews[sink] = map[string]bool{current.recordSnapshot().ID: true}
	srv.mu.Unlock()

	oldSession.emit(map[string]any{"type": "mode_changed", "currentModeId": "default"})

	assertClaudeMode(t, srv, current, "plan")
	if frames := sink.count(); frames != 0 {
		t.Fatalf("replaced session broadcast %d frames: %v", frames, decodeRecordedMessages(t, sink))
	}
}

func TestClaudeObservedModeIgnoresRemovedOrArchivedSession(t *testing.T) {
	for _, transition := range []string{"removed", "archived", "record removed", "record archived"} {
		t.Run(transition, func(t *testing.T) {
			srv, old, session := claudeModeOwnershipServer(t)
			srv.agentPersistence.Wait()
			id := old.recordSnapshot().ID
			switch transition {
			case "removed":
				srv.handleDeleteAgent(t.Context(), &recordingSink{}, request(t, map[string]any{"agentId": id}))
			case "archived":
				if err := srv.archiveAgentByID(t.Context(), id, "archive"); err != nil {
					t.Fatal(err)
				}
			case "record removed":
				if err := srv.store.DeleteAgent(id); err != nil {
					t.Fatal(err)
				}
			case "record archived":
				_, _, err := srv.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
					*rec = store.BuildArchivedAgentRecord(*rec, "2026-01-02T00:00:00Z")
					return true
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			before, err := store.New(srv.homeDir).GetAgent(id)
			if err != nil {
				t.Fatal(err)
			}
			beforeRuntime := old.recordSnapshot()
			sink := attachTestBroadcastClient(t, srv)
			srv.mu.Lock()
			srv.timelineViews[sink] = map[string]bool{id: true}
			srv.mu.Unlock()

			session.emit(map[string]any{"type": "mode_changed", "currentModeId": "default"})

			after, err := store.New(srv.homeDir).GetAgent(id)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("stale event changed persisted record: before=%+v after=%+v", before, after)
			}
			if !reflect.DeepEqual(beforeRuntime, old.recordSnapshot()) {
				t.Fatal("stale event changed the old runtime's record")
			}
			if frames := sink.count(); frames != 0 {
				t.Fatalf("stale session broadcast %d frames: %v", frames, decodeRecordedMessages(t, sink))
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

func TestClaudeModePersistencePreservesNewerTitleAndRefusesChangedOwner(t *testing.T) {
	binary := buildClaudeModeCLI(t)
	srv, mp, _ := claudeModeServer(t, binary, "claude")
	id := mp.recordSnapshot().ID
	title := "title renamed while open"
	_, updated, err := srv.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
		rec.Title = &title
		return true
	})
	if err != nil || !updated {
		t.Fatalf("rename durable record: updated=%t err=%v", updated, err)
	}
	sink := &recordingSink{}
	srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"requestId": "plan", "agentId": id, "modeId": "plan"}))
	if response := responsePayload(t, sink); response["accepted"] != true {
		t.Fatalf("plan response: %v", response)
	}
	saved, err := store.New(srv.homeDir).GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Title == nil || *saved.Title != title {
		t.Fatalf("control replaced newer durable title: %v", saved.Title)
	}
	if saved.Config == nil || saved.Config.ModeID == nil || *saved.Config.ModeID != "plan" || saved.LastModeID == nil || *saved.LastModeID != "plan" {
		t.Fatalf("acknowledged mode not durable: %+v", saved.Config)
	}

	_, updated, err = srv.store.UpdateAgent(id, func(rec *store.AgentRecord) bool {
		rec.Provider = "different-owner"
		return true
	})
	if err != nil || !updated {
		t.Fatalf("change durable owner: updated=%t err=%v", updated, err)
	}
	beforeOwner, err := store.New(srv.homeDir).GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	sink = &recordingSink{}
	srv.handleSetAgentMode(t.Context(), sink, request(t, map[string]any{"requestId": "stale", "agentId": id, "modeId": "default"}))
	if response := responsePayload(t, sink); response["accepted"] != false || !strings.Contains(response["error"].(string), "agent changed before saving") {
		t.Fatalf("changed owner accepted stale control: %v", response)
	}
	afterOwner, err := store.New(srv.homeDir).GetAgent(id)
	if err != nil {
		t.Fatal(err)
	}
	if afterOwner.Provider != "different-owner" || !reflect.DeepEqual(beforeOwner.Config, afterOwner.Config) {
		t.Fatalf("stale control overwrote changed owner: before=%+v after=%+v", beforeOwner.Config, afterOwner.Config)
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
