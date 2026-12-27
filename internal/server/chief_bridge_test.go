package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestChiefBridgeEnsureMainAgentCreatesDedicatedSession(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := newChiefBridge(srv)
	ws, err := bridge.homeWorkspace()
	if err != nil {
		t.Fatalf("load Home workspace: %v", err)
	}
	if ws == nil {
		t.Fatal("expected a Home workspace")
	}

	title := "Previous Chief session"
	previous := store.AgentRecord{
		ID: "previous-chief-session", Provider: "pi", Cwd: ws.Cwd, WorkspaceID: ws.WorkspaceID,
		Title: &title, Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: "previous"}, LastStatus: "idle",
	}
	if err := srv.store.UpsertAgent(previous); err != nil {
		t.Fatal(err)
	}

	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if main == nil {
		t.Fatal("expected a Chief main session")
	}
	if main.ID == "" {
		t.Fatal("expected a Chief main session ID")
	}
	if main.ID == previous.ID {
		t.Fatalf("reused previous session %q as Chief main", previous.ID)
	}
	if !agentlabels.IsChiefMainSession(main.Labels) {
		t.Fatalf("expected Chief main session label, got %v", main.Labels)
	}
	got, err := srv.store.GetAgent(previous.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatalf("previous session %q disappeared", previous.ID)
	}
	if !reflect.DeepEqual(*got, previous) {
		t.Fatalf("previous session changed: got %+v, want %+v", got, previous)
	}

	reusedMain, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if reusedMain == nil {
		t.Fatal("expected a Chief main session on second call")
	}
	if reusedMain.ID != main.ID {
		t.Fatalf("got main session %q on second call, want %q", reusedMain.ID, main.ID)
	}
}

func TestChiefBridgeEnsureMainAgentConcurrent(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := srv.chief
	if existing := bridge.findExistingMainAgent(); existing != nil {
		t.Fatalf("expected no existing Chief main session, got %q", existing.ID)
	}

	const callers = 16
	type result struct {
		record *store.AgentRecord
		err    error
	}
	ready := make(chan struct{}, callers)
	start := make(chan struct{})
	results := make(chan result, callers)
	for range callers {
		go func() {
			ready <- struct{}{}
			<-start
			rec, err := bridge.EnsureMainAgent()
			results <- result{record: rec, err: err}
		}()
	}
	for range callers {
		<-ready
	}
	close(start)

	var mainID string
	for range callers {
		got := <-results
		if got.err != nil {
			t.Errorf("EnsureMainAgent: %v", got.err)
			continue
		}
		if got.record == nil {
			t.Error("expected a Chief main session")
			continue
		}
		if got.record.ID == "" {
			t.Error("expected a Chief main session ID")
			continue
		}
		if mainID == "" {
			mainID = got.record.ID
		}
		if got.record.ID != mainID {
			t.Errorf("concurrent caller got main session %q, want %q", got.record.ID, mainID)
		}
	}

	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	var mainIDs []string
	for _, rec := range agents {
		if agentlabels.IsChiefMainSession(rec.Labels) {
			mainIDs = append(mainIDs, rec.ID)
		}
	}
	if len(mainIDs) != 1 {
		t.Fatalf("expected one persisted Chief main session, got %v", mainIDs)
	}
	if mainIDs[0] != mainID {
		t.Fatalf("persisted main session is %q, callers got %q", mainIDs[0], mainID)
	}
}

func TestChiefBridgeEnsureMainAgentReusesSessionDuringBroadcast(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	broadcastStarted := make(chan struct{}, 1)
	resumeBroadcast := make(chan struct{})
	sink := &recordingSink{onText: func(text string) {
		var frame struct {
			Message struct{ Type string } `json:"message"`
		}
		if json.Unmarshal([]byte(text), &frame) != nil || frame.Message.Type != "agent_update" {
			return
		}
		select {
		case broadcastStarted <- struct{}{}:
			<-resumeBroadcast
		default:
		}
	}}
	addConnectedSink(srv, sink)
	defer srv.cleanupConnection(sink)

	created := make(chan error, 1)
	go func() {
		_, err := srv.chief.EnsureMainAgent()
		created <- err
	}()
	defer func() {
		close(resumeBroadcast)
		if err := <-created; err != nil {
			t.Errorf("create main session: %v", err)
		}
	}()

	select {
	case <-broadcastStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("main session broadcast did not start")
	}

	reused := make(chan error, 1)
	go func() {
		_, err := srv.chief.EnsureMainAgent()
		reused <- err
	}()
	select {
	case err := <-reused:
		if err != nil {
			t.Fatalf("reuse main session: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("main session resolution waited for the broadcast")
	}
}

func TestChiefBridgeEnsureMainAgentAndProtection(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	st := srv.store

	srv.chief = newChiefBridge(srv)
	srv.chief.Start()
	defer srv.chief.Close()

	mainRec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatalf("EnsureMainAgent failed: %v", err)
	}
	if mainRec == nil || mainRec.ID == "" {
		t.Fatal("expected non-empty main agent record")
	}

	rec, err := st.GetAgent(mainRec.ID)
	if err != nil || rec == nil {
		t.Fatalf("GetAgent(%q) failed: %v", mainRec.ID, err)
	}
	if !agentlabels.IsChiefMainSession(rec.Labels) {
		t.Fatalf("expected IsChiefMainSession=true, labels=%v", rec.Labels)
	}
	if _, present := rec.Labels["byspace.agent-role"]; present {
		t.Fatalf("Home workspace owns Chief identity; role label must not be written: %v", rec.Labels)
	}
	// Legacy role labels are not part of Chief identity. Record journal prompts from the Home
	// workspace even when the caller's snapshot predates the old label being stamped.
	delete(rec.Labels, "byspace.agent-role")

	wsDir := filepath.Join(srv.homeDir, "chief")
	if _, err := os.Stat(filepath.Join(wsDir, "SOUL.md")); err != nil {
		t.Fatalf("expected SOUL.md in chief workspace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "AGENTS.md")); err != nil {
		t.Fatalf("expected AGENTS.md in chief workspace: %v", err)
	}

	// Verify handleArchiveAgent rejects archiving the permanent main session
	sink := &recordingSink{}
	rawReq, _ := json.Marshal(map[string]any{
		"requestId": "req_archive_main",
		"agentId":   mainRec.ID,
		"archived":  true,
	})
	srv.handleArchiveAgent(context.Background(), sink, rawReq)
	afterRec, _ := st.GetAgent(mainRec.ID)
	if afterRec.ArchivedAt != nil {
		t.Fatal("expected main session not to be archived")
	}
	msgs := decodeRecordedMessages(t, sink)
	if len(msgs) == 0 {
		t.Fatal("expected archive_agent_response")
	}

	// A prompt no longer appends a raw message to the journal: history is archiver checkpoints.
	srv.chief.OnWebPromptSubmitted(*rec, "Hello Chief from Web UI")
	if _, err := os.Stat(filepath.Join(wsDir, "memory", ".journal.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("OnWebPromptSubmitted wrote a raw journal entry: %v", err)
	}
}

func TestChiefCustomWorkspaceControlsHomeAndMemoryPaths(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "")
	homeDir := t.TempDir()
	customWorkspace := filepath.Join(homeDir, "custom-chief")
	store.New(homeDir).SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"workspace": customWorkspace},
	})
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: homeDir}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	ws, err := srv.chief.homeWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if ws == nil || ws.Cwd != customWorkspace {
		t.Fatalf("Home workspace = %#v, want cwd %q", ws, customWorkspace)
	}
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	// The custom workspace is where checkpoints land.
	session := providers.StartMockSession(providers.MockLaunchOptions{Cwd: customWorkspace})
	session.AppendTimelineItem(sdk.TimelineItem{Type: "user_message", Text: "remember the custom workspace"})
	srv.mu.Lock()
	srv.agents[main.ID] = &managedAgent{record: *main, session: session}
	srv.mu.Unlock()
	srv.chief.archiveRunner = func(string) (string, error) { return "[durable] the custom workspace decision", nil }
	if err := srv.chief.archiveSession(srv.agents[main.ID], main); err != nil {
		t.Fatalf("archive into the custom workspace: %v", err)
	}
	journal, err := os.ReadFile(filepath.Join(customWorkspace, "memory", "history.jsonl"))
	if err != nil {
		t.Fatalf("custom Chief journal: %v", err)
	}
	if !strings.Contains(string(journal), "the custom workspace decision") {
		t.Fatalf("custom journal = %s", journal)
	}
	if _, err := os.Stat(filepath.Join(homeDir, store.HomeWorkspaceDirName, "memory", "history.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("default Chief journal was used despite custom workspace: %v", err)
	}

	nextWorkspace := filepath.Join(homeDir, "next-chief")
	srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"workspace": nextWorkspace}})
	movedWorkspace, err := srv.chief.homeWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	if movedWorkspace.Cwd != nextWorkspace || movedWorkspace.WorkspaceID != ws.WorkspaceID {
		t.Fatalf("Home did not move in place: before=%#v after=%#v", ws, movedWorkspace)
	}
	movedMain, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if movedMain.ID != main.ID || movedMain.Cwd != nextWorkspace {
		t.Fatalf("main agent did not follow Home: before=%#v after=%#v", main, movedMain)
	}
}

func TestChiefMapsProviderOptions(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{"chief-opencode": map[string]any{"extends": "opencode", "command": []any{"opencode"}}},
		"chief": map[string]any{
			"provider": "chief-opencode", "modeId": "yolo",
			"providerOptions": map[string]any{"agent": "reviewer"},
		},
	})
	ws, err := srv.chief.homeWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	rec := srv.chief.buildChiefAgentRecord(ws, "profile test", nil)
	if rec.Config == nil || rec.Config.ProviderOptions["agent"] != "reviewer" {
		t.Fatalf("provider options = %#v, want reviewer", rec.Config)
	}
}

func TestChiefReloadUsesMovedWorkspaceForLoadedSessions(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: writeFakePiScript(t, tmp)}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.chief = newChiefBridge(srv)
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := srv.chief.loadMainSession()
	if err != nil {
		t.Fatal(err)
	}
	oldCwd := loaded.recordSnapshot().Cwd
	custom := filepath.Join(tmp, "next-chief")
	if err := srv.chief.applyChiefPreference("workspace", custom, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.chief.homeWorkspace(); err != nil {
		t.Fatal(err)
	}
	if pending, err := srv.reloadChiefSessions(context.Background()); err != nil || len(pending) > 0 {
		t.Fatalf("reload after workspace move: pending=%v err=%v", pending, err)
	}
	srv.mu.Lock()
	restarted := srv.agents[main.ID]
	gotCwd := ""
	if restarted != nil {
		gotCwd = restarted.recordSnapshot().Cwd
	}
	srv.mu.Unlock()
	if gotCwd == oldCwd || gotCwd != custom {
		t.Fatalf("reloaded main Cwd = %q, want moved workspace %q (old %q)", gotCwd, custom, oldCwd)
	}
}

func TestChiefSyncClearsRemovedProviderConfiguration(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	model := "old/model"
	thinking := "high"
	main.Config = &store.AgentConfig{
		Model: &model, ThinkingOptionID: &thinking,
		ProviderOptions: map[string]any{"agent": "old-agent"},
	}
	if err := srv.store.UpsertAgent(*main); err != nil {
		t.Fatal(err)
	}
	srv.chief.syncMainAgentConfig(*main, chief.Config{Provider: "pi"})
	stored, err := srv.store.GetAgent(main.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Config.Model != nil || stored.Config.ThinkingOptionID != nil || stored.Config.ProviderOptions != nil {
		t.Fatalf("removed Chief configuration was retained: %#v", stored.Config)
	}
}

func TestChiefBuildsSessionsFromDerivedProviderProfiles(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{
		"providers": map[string]any{
			"chief-opencode": map[string]any{"extends": "opencode", "command": []any{"opencode"}},
			"chief-pi":       map[string]any{"extends": "pi", "command": []any{"pi"}},
			"chief-acp":      map[string]any{"extends": "acp", "command": []any{"other-agent", "--acp"}},
		},
	})
	ws, err := srv.chief.homeWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		provider string
		mode     string
		wantMode string
	}{
		{provider: "chief-opencode", mode: "yolo", wantMode: "build"},
		{provider: "chief-opencode", mode: "plan", wantMode: "plan"},
		{provider: "chief-pi", mode: "yolo", wantMode: "yolo"},
		{provider: "chief-acp", mode: "yolo", wantMode: "yolo"},
	}
	for _, tt := range tests {
		t.Run(tt.provider+"/"+tt.mode, func(t *testing.T) {
			srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": tt.provider, "modeId": tt.mode}})
			rec := srv.chief.buildChiefAgentRecord(ws, "profile test", nil)
			if rec.Provider != tt.provider {
				t.Fatalf("provider = %q, want %q", rec.Provider, tt.provider)
			}
			if rec.Config == nil || rec.Config.ModeID == nil || *rec.Config.ModeID != tt.wantMode {
				t.Fatalf("mode = %#v, want %q", rec.Config, tt.wantMode)
			}
		})
	}
	srv.store.SaveDaemonConfig(map[string]any{"chief": map[string]any{"provider": "chief-acp"}})
	if _, err := srv.chief.createSideAgent("telegram:1", "unsupported"); err == nil {
		t.Fatal("unsupported ACP Chief provider was accepted")
	}
}
