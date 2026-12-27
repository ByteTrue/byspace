package server

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// fakeChiefHost is a typed in-memory adapter for the narrow Chief host seam. Tests override only
// the operations they exercise; the embedded interface makes an unexpected call fail loudly.
type fakeChiefHost struct {
	chiefHost

	home      string
	workspace *store.WorkspaceRecord
	agents    []store.AgentRecord
	config    map[string]any
	validate  *ProviderValidationFailure
	upsertErr error

	upserted    []store.AgentRecord
	updates     []store.AgentRecord
	broadcasts  []store.AgentRecord
	ensuredHome int
	loaded      map[string]*managedAgent
	loadErr     map[string]error
	loadCalls   []string

	holdResult        bool
	admitted          []*managedAgent
	released          []*managedAgent
	yieldErr          error
	yieldCalls        int
	stampRecord       *store.AgentRecord
	stampErr          error
	promptCalls       []string
	promptErr         error
	appendedPrompts   []string
	reviewActiveValue bool
	promptStarted     chan struct{}
	promptStartOnce   sync.Once

	ctx       context.Context
	listCalls int
	reloadErr map[string]error
	reloaded  []string
}

func (f *fakeChiefHost) ready() bool { return true }

func (f *fakeChiefHost) homeDir() string { return f.home }

func (f *fakeChiefHost) daemonConfig() map[string]any { return f.config }

func (f *fakeChiefHost) validateChiefConfig(map[string]any) *ProviderValidationFailure {
	return f.validate
}

func (f *fakeChiefHost) findHomeWorkspace() (*store.WorkspaceRecord, error) {
	if f.workspace == nil {
		return nil, nil
	}
	ws := *f.workspace
	return &ws, nil
}

func (f *fakeChiefHost) ensureHomeWorkspaceAt(desiredCwd string) (*store.WorkspaceRecord, error) {
	f.ensuredHome++
	if f.workspace == nil {
		f.workspace = &store.WorkspaceRecord{WorkspaceID: "home", Cwd: desiredCwd}
	}
	ws := *f.workspace
	return &ws, nil
}

func (f *fakeChiefHost) listAgents() ([]store.AgentRecord, error) {
	return append([]store.AgentRecord(nil), f.agents...), nil
}

func (f *fakeChiefHost) upsertAgent(rec store.AgentRecord) error {
	if f.upsertErr != nil {
		return f.upsertErr
	}
	f.upserted = append(f.upserted, rec)
	replaced := false
	for i := range f.agents {
		if f.agents[i].ID == rec.ID {
			f.agents[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		f.agents = append(f.agents, rec)
	}
	return nil
}

func (f *fakeChiefHost) updateAgent(agentID string, mutate func(*store.AgentRecord) bool) (*store.AgentRecord, bool, error) {
	for i := range f.agents {
		if f.agents[i].ID != agentID {
			continue
		}
		updated := f.agents[i].Clone()
		if !mutate(&updated) {
			return nil, false, nil
		}
		f.agents[i] = updated
		f.updates = append(f.updates, updated)
		return &updated, true, nil
	}
	return nil, false, nil
}

func (f *fakeChiefHost) broadcastAgentUpdate(rec store.AgentRecord) {
	f.broadcasts = append(f.broadcasts, rec)
}

func (f *fakeChiefHost) resolveProvider(provider string) (providers.ProviderSpec, error) {
	return providers.ProviderSpec{ID: provider, Protocol: "pi-rpc"}, nil
}

func (f *fakeChiefHost) ensureAgentLoaded(agentID string) (*managedAgent, error) {
	f.loadCalls = append(f.loadCalls, agentID)
	if err := f.loadErr[agentID]; err != nil {
		return nil, err
	}
	return f.loaded[agentID], nil
}

func (f *fakeChiefHost) holdPromptAdmission(mp *managedAgent) bool {
	if !f.holdResult {
		return false
	}
	f.admitted = append(f.admitted, mp)
	return true
}

func (f *fakeChiefHost) releasePromptAdmission(mp *managedAgent) {
	f.released = append(f.released, mp)
}

func (f *fakeChiefHost) yieldChiefReview(context.Context, *managedAgent) error {
	f.yieldCalls++
	return f.yieldErr
}

func (f *fakeChiefHost) stampAgentPrompt(mp *managedAgent) (store.AgentRecord, error) {
	if f.stampErr != nil {
		return store.AgentRecord{}, f.stampErr
	}
	if f.stampRecord != nil {
		return *f.stampRecord, nil
	}
	return mp.recordSnapshot(), nil
}

func (f *fakeChiefHost) promptSession(_ context.Context, _ *managedAgent, prompt string, _ []sdk.ImageContent, _ string) error {
	if f.promptStarted != nil {
		f.promptStartOnce.Do(func() { close(f.promptStarted) })
	}
	if f.promptErr != nil {
		return f.promptErr
	}
	f.promptCalls = append(f.promptCalls, prompt)
	return nil
}

func (f *fakeChiefHost) appendSubmittedPromptRow(_ store.AgentRecord, _ providers.ManagedSession, _ string, text string) {
	f.appendedPrompts = append(f.appendedPrompts, text)
}

func (f *fakeChiefHost) reviewActive(*managedAgent) bool { return f.reviewActiveValue }

func (f *fakeChiefHost) backgroundContext() context.Context {
	if f.ctx != nil {
		return f.ctx
	}
	return context.Background()
}

func (f *fakeChiefHost) launchBackground(fn func()) bool {
	go fn()
	return true
}

func (f *fakeChiefHost) listChiefInbox(chiefInactiveInboxEvents) ([]inboxEvent, error) {
	f.listCalls++
	return nil, nil
}

func (f *fakeChiefHost) reloadChiefSession(_ context.Context, rec store.AgentRecord) error {
	f.reloaded = append(f.reloaded, rec.ID)
	return f.reloadErr[rec.ID]
}

// hostServer returns the production Server behind a bridge built with newChiefBridge. Tests use it
// to drive server runtime state while the bridge itself stays behind the narrow host interface.
func (b *chiefBridge) hostServer(t *testing.T) *Server {
	t.Helper()
	host, ok := b.host.(*serverChiefHost)
	if !ok || host.srv == nil {
		t.Fatal("chief bridge is not backed by a server host")
	}
	return host.srv
}

func TestChiefBridgeEnsureMainAgentViaHost(t *testing.T) {
	home := t.TempDir()
	chiefDir := filepath.Join(home, "chief")
	host := &fakeChiefHost{
		home:      home,
		workspace: &store.WorkspaceRecord{WorkspaceID: "home-ws", Cwd: chiefDir},
	}
	bridge := newChiefBridgeWithHost(host)

	rec, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatalf("EnsureMainAgent: %v", err)
	}
	if rec == nil || rec.ID == "" {
		t.Fatalf("EnsureMainAgent = %#v, want a persisted main session", rec)
	}
	if rec.WorkspaceID != "home-ws" || rec.Cwd != chiefDir {
		t.Fatalf("main session placement = %q/%q, want home workspace", rec.WorkspaceID, rec.Cwd)
	}
	if !agentlabels.IsChiefMainSession(rec.Labels) || rec.Labels[agentlabels.ChiefSessionKeyLabel] != chief.MainSessionKey {
		t.Fatalf("main session labels = %v, want main session + main key", rec.Labels)
	}
	if len(host.upserted) != 1 || host.upserted[0].ID != rec.ID {
		t.Fatalf("persisted = %#v, want one main session %q", host.upserted, rec.ID)
	}
	if len(host.broadcasts) != 1 || host.broadcasts[0].ID != rec.ID {
		t.Fatalf("broadcasts = %#v, want created main session", host.broadcasts)
	}

	reused, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatalf("second EnsureMainAgent: %v", err)
	}
	if reused == nil || reused.ID != rec.ID {
		t.Fatalf("second EnsureMainAgent = %#v, want reuse %q", reused, rec.ID)
	}
	if len(host.upserted) != 1 || len(host.broadcasts) != 1 {
		t.Fatalf("reuse persisted=%d broadcasts=%d, want no duplicate writes", len(host.upserted), len(host.broadcasts))
	}
}

func TestChiefBridgeEnsureMainAgentHostFailures(t *testing.T) {
	workspace := &store.WorkspaceRecord{WorkspaceID: "home-ws", Cwd: "/chief"}

	t.Run("validation", func(t *testing.T) {
		host := &fakeChiefHost{
			workspace: workspace,
			validate:  &ProviderValidationFailure{Code: chiefProviderUnsupported, Provider: "other", Reason: "unsupported"},
		}
		bridge := newChiefBridgeWithHost(host)
		if _, err := bridge.EnsureMainAgent(); err == nil {
			t.Fatal("EnsureMainAgent succeeded with a rejected Chief config")
		}
		if len(host.upserted) != 0 || len(host.broadcasts) != 0 {
			t.Fatalf("rejected config wrote upserts=%d broadcasts=%d", len(host.upserted), len(host.broadcasts))
		}
	})

	t.Run("persistence", func(t *testing.T) {
		host := &fakeChiefHost{workspace: workspace, upsertErr: errors.New("disk full")}
		bridge := newChiefBridgeWithHost(host)
		if _, err := bridge.EnsureMainAgent(); !errors.Is(err, host.upsertErr) {
			t.Fatalf("EnsureMainAgent error = %v, want persistence failure", err)
		}
		if len(host.broadcasts) != 0 {
			t.Fatalf("failed persistence broadcasted %d sessions", len(host.broadcasts))
		}
	})
}

func TestChiefBridgeValidateConfigReportsRetainedMainAgent(t *testing.T) {
	workspace := &store.WorkspaceRecord{WorkspaceID: "home-ws", Cwd: "/chief"}
	main := store.AgentRecord{
		ID: "main", WorkspaceID: workspace.WorkspaceID,
		Labels: map[string]string{agentlabels.ChiefMainSessionLabel: "true"},
	}
	host := &fakeChiefHost{
		workspace: workspace,
		agents:    []store.AgentRecord{main},
		validate:  &ProviderValidationFailure{Code: chiefProviderUnavailable, Provider: "pi", Reason: "missing"},
	}
	bridge := newChiefBridgeWithHost(host)
	failure := bridge.validateConfig(nil)
	if failure == nil || failure.MainAgentRetained == nil || !*failure.MainAgentRetained {
		t.Fatalf("validateConfig failure = %#v, want MainAgentRetained=true", failure)
	}
	if !strings.Contains(failure.Error(), "missing") {
		t.Fatalf("validation error = %q, want provider reason", failure.Error())
	}
}

func TestChiefBridgeLoadsSessionsThroughHost(t *testing.T) {
	home := t.TempDir()
	workspace := &store.WorkspaceRecord{WorkspaceID: "home-ws", Cwd: filepath.Join(home, "chief")}
	host := &fakeChiefHost{home: home, workspace: workspace}
	bridge := newChiefBridgeWithHost(host)
	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	mainSession := &fakeChiefCommandSession{}
	host.loaded = map[string]*managedAgent{main.ID: {record: *main, session: mainSession}}

	loaded, err := bridge.loadMainSession()
	if err != nil || loaded == nil || loaded.session != mainSession {
		t.Fatalf("loadMainSession = (%#v, %v), want host-loaded main session", loaded, err)
	}

	side := store.AgentRecord{
		ID: "side-1", Provider: "pi", Cwd: workspace.Cwd, WorkspaceID: workspace.WorkspaceID,
		Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: "telegram:1"},
	}
	host.agents = append(host.agents, side)
	sideSession := &fakeChiefCommandSession{}
	host.loaded[side.ID] = &managedAgent{record: side, session: sideSession}
	loaded, err = bridge.loadSessionForKey("telegram:1")
	if err != nil || loaded == nil || loaded.session != sideSession {
		t.Fatalf("loadSessionForKey = (%#v, %v), want side session", loaded, err)
	}
	if len(host.loadCalls) != 2 || host.loadCalls[0] != main.ID || host.loadCalls[1] != side.ID {
		t.Fatalf("host load calls = %v, want [%s %s]", host.loadCalls, main.ID, side.ID)
	}

	host.loadErr = map[string]error{main.ID: errors.New("provider offline")}
	if _, err := bridge.loadMainSession(); err == nil || !strings.Contains(err.Error(), "provider offline") {
		t.Fatalf("loadMainSession error = %v, want host load failure", err)
	}
	if _, err := bridge.loadSessionForKey("missing"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing session key error = %v, want not found", err)
	}
}

func TestChiefBridgeTelegramPromptUsesHostLifecycle(t *testing.T) {
	home := t.TempDir()
	workspace := &store.WorkspaceRecord{WorkspaceID: "home-ws", Cwd: filepath.Join(home, "chief")}
	side := store.AgentRecord{
		ID: "side-1", Provider: "pi", Cwd: workspace.Cwd, WorkspaceID: workspace.WorkspaceID,
		Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: "telegram:1"},
	}
	session := &fakeChiefCommandSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: home})}
	host := &fakeChiefHost{
		home: home, workspace: workspace, agents: []store.AgentRecord{side},
		loaded: map[string]*managedAgent{side.ID: {record: side, session: session}},
	}
	bridge := newChiefBridgeWithHost(host)
	platform := &fakeChiefCommandPlatform{}
	msg := &chief.TelegramMessage{SessionKey: "telegram:1", Content: "Hello", ReplyCtx: chief.TelegramReplyContext{ChatID: 1}}

	host.holdResult = true
	bridge.handleTelegramText(platform, msg, false)
	if len(host.admitted) != 1 || len(host.released) != 1 || host.admitted[0] != host.released[0] {
		t.Fatalf("prompt admission = %d/%d, want one balanced host admission", len(host.admitted), len(host.released))
	}
	if host.yieldCalls != 1 || len(host.promptCalls) != 1 || host.promptCalls[0] != "Hello" {
		t.Fatalf("prompt path yield=%d prompts=%v, want one host-dispatched prompt", host.yieldCalls, host.promptCalls)
	}
	if len(host.appendedPrompts) != 1 || host.appendedPrompts[0] != "Hello" {
		t.Fatalf("appended prompts = %v, want Hello", host.appendedPrompts)
	}
	if got := platform.lastReply(); got != "" {
		t.Fatalf("unexpected error reply: %q", got)
	}

	host.holdResult = false
	host.promptCalls = nil
	platform.reset()
	msg.Content = "Rejected"
	bridge.handleTelegramText(platform, msg, false)
	if len(host.promptCalls) != 0 || !strings.Contains(platform.lastReply(), errIdleRestartCommitted.Error()) {
		t.Fatalf("rejected admission prompts=%v reply=%q", host.promptCalls, platform.lastReply())
	}

	host.holdResult = true
	host.admitted, host.released = nil, nil
	host.yieldErr = errors.New("review blocked")
	platform.reset()
	msg.Content = "Blocked"
	bridge.handleTelegramText(platform, msg, false)
	if len(host.released) != 1 || len(host.promptCalls) != 0 || !strings.Contains(platform.lastReply(), "review blocked") {
		t.Fatalf("yield failure release=%d prompts=%v reply=%q", len(host.released), host.promptCalls, platform.lastReply())
	}
}

func TestChiefBridgeAutomaticTurnCancellationReleasesHost(t *testing.T) {
	home := t.TempDir()
	host := &fakeChiefHost{home: home, holdResult: true, promptStarted: make(chan struct{})}
	bridge := newChiefBridgeWithHost(host)
	rec := store.AgentRecord{
		ID: "main", Provider: "pi", Cwd: home, WorkspaceID: "home-ws",
		Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: chief.MainSessionKey},
	}
	mp := &managedAgent{
		record:  rec,
		session: providers.StartMockSession(providers.MockLaunchOptions{Cwd: home}),
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := bridge.runAutomaticTurn(ctx, mp, "background task", true, "")
		result <- err
	}()
	select {
	case <-host.promptStarted:
	case <-t.Context().Done():
		t.Fatal("automatic turn did not dispatch to host")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("automatic turn error = %v, want context.Canceled", err)
		}
	case <-t.Context().Done():
		t.Fatal("automatic turn did not stop after cancellation")
	}
	if len(host.admitted) != 1 || len(host.released) != 1 || host.admitted[0] != host.released[0] {
		t.Fatalf("admission = %d/%d, want one balanced host admission", len(host.admitted), len(host.released))
	}
	if bridge.hasActiveStream(rec.ID) {
		t.Fatal("canceled automatic turn left its stream registered")
	}
}

func TestChiefBridgeAutomaticTurnAdmissionFailureDoesNotPrompt(t *testing.T) {
	home := t.TempDir()
	host := &fakeChiefHost{home: home}
	bridge := newChiefBridgeWithHost(host)
	rec := store.AgentRecord{ID: "main", Provider: "pi", Cwd: home}
	mp := &managedAgent{record: rec, session: providers.StartMockSession(providers.MockLaunchOptions{Cwd: home})}
	if _, err := bridge.runAutomaticTurn(context.Background(), mp, "background task", true, ""); !errors.Is(err, errIdleRestartCommitted) {
		t.Fatalf("automatic turn error = %v, want idle restart refusal", err)
	}
	if len(host.promptCalls) != 0 || bridge.hasActiveStream(rec.ID) {
		t.Fatalf("rejected automatic turn prompted=%d active=%v", len(host.promptCalls), bridge.hasActiveStream(rec.ID))
	}
}

func TestChiefBridgeReloadContinuesPastHostFailure(t *testing.T) {
	home := t.TempDir()
	wsDir := filepath.Join(home, "chief")
	if _, err := chief.EnsureWorkspace(wsDir); err != nil {
		t.Fatalf("prepare Chief workspace: %v", err)
	}
	workspace := &store.WorkspaceRecord{WorkspaceID: "home-ws", Cwd: wsDir}
	main := store.AgentRecord{
		ID: "main", Provider: "pi", Cwd: wsDir, WorkspaceID: workspace.WorkspaceID,
		Labels: map[string]string{agentlabels.ChiefMainSessionLabel: "true", agentlabels.ChiefSessionKeyLabel: chief.MainSessionKey},
	}
	side := store.AgentRecord{
		ID: "side", Provider: "pi", Cwd: wsDir, WorkspaceID: workspace.WorkspaceID,
		Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: "telegram:2"},
	}
	host := &fakeChiefHost{
		home: home, workspace: workspace, agents: []store.AgentRecord{main, side},
		config:    map[string]any{"chief": map[string]any{"workspace": wsDir}},
		reloadErr: map[string]error{side.ID: errors.New("turn streaming")},
	}
	bridge := newChiefBridgeWithHost(host)
	pending, err := bridge.reloadChiefSessions(context.Background())
	if err != nil {
		t.Fatalf("reloadChiefSessions: %v", err)
	}
	if len(host.reloaded) != 2 || host.reloaded[0] != main.ID || host.reloaded[1] != side.ID {
		t.Fatalf("host reloaded = %v, want both Chief sessions", host.reloaded)
	}
	if len(pending) != 1 || pending[0] != "telegram:2" {
		t.Fatalf("pending = %v, want failed side session only", pending)
	}
}

func TestChiefBridgeProcessInboxStopsOnClosedHost(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	host := &fakeChiefHost{ctx: ctx}
	bridge := newChiefBridgeWithHost(host)
	bridge.processInbox("main")
	if host.listCalls != 0 {
		t.Fatalf("closed host inbox listed %d times, want 0", host.listCalls)
	}
}

func TestChiefBridgeHomeWorkspaceUsesHostWorkspace(t *testing.T) {
	home := t.TempDir()
	host := &fakeChiefHost{home: home}
	bridge := newChiefBridgeWithHost(host)
	if got, want := bridge.workspaceDir(), filepath.Join(home, store.HomeWorkspaceDirName); got != want {
		t.Fatalf("workspaceDir = %q, want %q", got, want)
	}
	ws, err := bridge.homeWorkspace()
	if err != nil {
		t.Fatalf("homeWorkspace: %v", err)
	}
	if ws == nil || host.ensuredHome != 1 {
		t.Fatalf("homeWorkspace = %#v, ensured=%d, want host-prepared Home workspace", ws, host.ensuredHome)
	}
}
