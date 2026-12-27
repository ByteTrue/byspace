package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

type fakeChiefCommandPlatform struct {
	replies []string
	buttons [][][]chief.ButtonOption
}

func (p *fakeChiefCommandPlatform) Reply(_ context.Context, _ chief.TelegramReplyContext, text string) error {
	p.replies = append(p.replies, text)
	return nil
}

func (p *fakeChiefCommandPlatform) SendWithButtons(_ context.Context, _ chief.TelegramReplyContext, text string, buttons [][]chief.ButtonOption) error {
	p.replies = append(p.replies, text)
	p.buttons = append(p.buttons, buttons)
	return nil
}

func (p *fakeChiefCommandPlatform) StartTyping(context.Context, chief.TelegramReplyContext) func() {
	return func() {}
}

func (p *fakeChiefCommandPlatform) lastReply() string {
	if len(p.replies) == 0 {
		return ""
	}
	return p.replies[len(p.replies)-1]
}

func (p *fakeChiefCommandPlatform) hasButtonData(data string) bool {
	for _, message := range p.buttons {
		for _, row := range message {
			for _, button := range row {
				if button.Data == data {
					return true
				}
			}
		}
	}
	return false
}

func (p *fakeChiefCommandPlatform) reset() {
	p.replies = nil
	p.buttons = nil
}

type fakeChiefCommandSession struct {
	providers.ManagedSession
	commands            []sdk.SlashCommand
	prompts             []string
	compactInstructions []string
	modelID             string
	thinking            string
}

func (s *fakeChiefCommandSession) GetCommands(context.Context) ([]sdk.SlashCommand, error) {
	return append([]sdk.SlashCommand(nil), s.commands...), nil
}

func (s *fakeChiefCommandSession) Prompt(_ context.Context, text string, _ []sdk.ImageContent) error {
	s.prompts = append(s.prompts, text)
	return nil
}

func (s *fakeChiefCommandSession) Compact(_ context.Context, instructions string) error {
	s.compactInstructions = append(s.compactInstructions, instructions)
	return nil
}

func (s *fakeChiefCommandSession) SetModel(_ context.Context, _, modelID string) (*sdk.Model, error) {
	s.modelID = modelID
	return &sdk.Model{ID: modelID}, nil
}

func (s *fakeChiefCommandSession) SetThinkingLevel(_ context.Context, level string) error {
	s.thinking = level
	return nil
}

func (s *fakeChiefCommandSession) GetState(context.Context) (*sdk.SessionState, error) {
	return &sdk.SessionState{Model: &sdk.Model{ID: s.modelID}, ThinkingLevel: s.thinking}, nil
}

func newChiefCommandFixture(t *testing.T) (*chiefBridge, *fakeChiefCommandSession, *chief.TelegramMessage, *fakeChiefCommandPlatform) {
	t.Helper()
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", SkipProviderCatalogWarmup: true}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rec, err := srv.chief.createSideAgent("telegram:1", "Telegram test")
	if err != nil {
		t.Fatal(err)
	}
	session := &fakeChiefCommandSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd})}
	srv.mu.Lock()
	srv.agents[rec.ID] = &managedAgent{record: *rec, session: session}
	srv.mu.Unlock()
	msg := &chief.TelegramMessage{SessionKey: "telegram:1", ReplyCtx: chief.TelegramReplyContext{ChatID: 1}}
	return srv.chief, session, msg, &fakeChiefCommandPlatform{}
}

func TestChiefTelegramSessionListAndArchiveLifecycle(t *testing.T) {
	home := t.TempDir()
	configureStubFactoryProvider(t, home, "pi", "")
	srv := newTestServer(t, home)
	bridge := newChiefBridge(srv)
	srv.chief = bridge
	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	const sessionKey = "telegram:100"
	current, err := bridge.createSideAgent(sessionKey, "Current")
	if err != nil {
		t.Fatal(err)
	}
	recent, err := bridge.createSideAgent("", "Recent")
	if err != nil {
		t.Fatal(err)
	}
	old, err := bridge.createSideAgent("", "Old")
	if err != nil {
		t.Fatal(err)
	}
	old.UpdatedAt = time.Now().Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339Nano)
	if err := srv.store.UpsertAgent(*old); err != nil {
		t.Fatal(err)
	}
	archived, err := bridge.createSideAgent("", "Already archived")
	if err != nil {
		t.Fatal(err)
	}
	archivedCopy := store.BuildArchivedAgentRecord(*archived, time.Now().UTC().Format(time.RFC3339Nano))
	if err := srv.store.UpsertAgent(archivedCopy); err != nil {
		t.Fatal(err)
	}
	p := &fakeChiefCommandPlatform{}
	msg := &chief.TelegramMessage{SessionKey: sessionKey}

	if !bridge.handleTelegramCommand(p, msg, "/list") {
		t.Fatal("list command was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "已归档隐藏 1") {
		t.Fatalf("list did not report hidden archived sessions: %s", got)
	}
	if !p.hasButtonData("cmd:/list all") || !p.hasButtonData("cmd:/archive unarchive") {
		t.Fatal("list did not expose archived-session controls")
	}
	p.reset()
	if !bridge.handleTelegramCommand(p, msg, "/list all") || !strings.Contains(p.lastReply(), "Already archived") {
		t.Fatalf("list all did not include archived sessions: %s", p.lastReply())
	}

	if !bridge.handleTelegramCommand(p, msg, "/archive 7d") {
		t.Fatal("7d archive was not handled")
	}
	if rec, _ := srv.store.GetAgent(old.ID); rec == nil || rec.ArchivedAt == nil {
		t.Fatal("7d archive did not archive the old session")
	}
	if rec, _ := srv.store.GetAgent(recent.ID); rec == nil || rec.ArchivedAt != nil {
		t.Fatal("7d archive archived a recent session")
	}
	if rec, _ := srv.store.GetAgent(current.ID); rec == nil || rec.ArchivedAt != nil {
		t.Fatal("archive did not protect the current session")
	}
	if rec, _ := srv.store.GetAgent(main.ID); rec == nil || rec.ArchivedAt != nil {
		t.Fatal("archive did not protect the main session")
	}

	if !bridge.handleTelegramCommand(p, msg, "/archive others") {
		t.Fatal("others archive was not handled")
	}
	if rec, _ := srv.store.GetAgent(recent.ID); rec == nil || rec.ArchivedAt == nil {
		t.Fatal("archive others did not archive the other session")
	}
	if rec, _ := srv.store.GetAgent(current.ID); rec == nil || rec.ArchivedAt != nil {
		t.Fatal("archive others archived the current session")
	}

	if !bridge.handleTelegramCommand(p, msg, "/archive unarchive") {
		t.Fatal("unarchive was not handled")
	}
	for _, rec := range []*store.AgentRecord{archived, old, recent} {
		if got, _ := srv.store.GetAgent(rec.ID); got == nil || got.ArchivedAt != nil {
			t.Fatalf("unarchive left %s archived", rec.ID)
		}
	}
}

func TestChiefTelegramCompactUsesNativeCompactor(t *testing.T) {
	bridge, session, msg, platform := newChiefCommandFixture(t)
	if handled := bridge.handleTelegramCommand(platform, msg, "/compact keep the migration decisions"); !handled {
		t.Fatal("compact command was not handled")
	}
	if len(session.compactInstructions) != 1 || session.compactInstructions[0] != "keep the migration decisions" {
		t.Fatalf("compact instructions = %q", session.compactInstructions)
	}
}

func TestChiefTelegramNativeInventoryAndDynamicSlash(t *testing.T) {
	bridge, session, msg, platform := newChiefCommandFixture(t)
	session.commands = []sdk.SlashCommand{
		{Kind: "skill", Source: "skill", Name: "review", Description: "Review code", Scope: "project"},
		{Kind: "skill", Source: "skill", Name: "global-helper", Description: "Global helper", Scope: "user"},
		{Kind: "command", Source: "extension", Name: "deploy", Description: "Deploy the app"},
	}
	if !bridge.handleTelegramCommand(platform, msg, "/skills all") {
		t.Fatal("skills command was not handled")
	}
	skillsText := platform.replies[len(platform.replies)-1]
	for _, want := range []string{"review", "global_helper", "工作区", "全局"} {
		if !strings.Contains(skillsText, want) {
			t.Fatalf("skills response %q does not contain %q", skillsText, want)
		}
	}
	if !bridge.handleTelegramCommand(platform, msg, "/commands") {
		t.Fatal("commands command was not handled")
	}
	commandsText := platform.replies[len(platform.replies)-1]
	if !strings.Contains(commandsText, "deploy") || strings.Contains(commandsText, "global_helper") {
		t.Fatalf("commands response mixed skills into native commands: %q", commandsText)
	}
	for _, test := range []struct {
		input string
		want  string
	}{
		{input: "/skill review carefully", want: "/skill:review carefully"},
		{input: "/run_cmd deploy production", want: "/deploy production"},
		{input: "/deploy production", want: "/deploy production"},
		{input: "/global_helper", want: "/skill:global-helper"},
	} {
		if !bridge.handleTelegramCommand(platform, msg, test.input) {
			t.Fatalf("%s was not handled", test.input)
		}
		if got := session.prompts[len(session.prompts)-1]; got != test.want {
			t.Fatalf("%s prompt = %q, want %q", test.input, got, test.want)
		}
	}
	before := len(session.prompts)
	if bridge.handleTelegramCommand(platform, msg, "/not_registered") {
		t.Fatal("unknown slash command was consumed")
	}
	if len(session.prompts) != before {
		t.Fatal("unknown slash command should fall through to the provider unchanged")
	}
}

func TestChiefTelegramDynamicSkillUsesNaturalPromptForOpenCode(t *testing.T) {
	bridge, session, msg, platform := newChiefCommandFixture(t)
	for _, rec := range bridge.listChiefAgents() {
		if rec.Labels["byspace.chief-session-key"] == msg.SessionKey {
			rec.Provider = "opencode"
			if err := bridge.hostServer(t).store.UpsertAgent(rec); err != nil {
				t.Fatal(err)
			}
			bridge.hostServer(t).agents[rec.ID].replaceRecord(rec)
		}
	}
	session.commands = []sdk.SlashCommand{{Kind: "skill", Source: "skill", Name: "review", Scope: "project"}}
	if !bridge.handleTelegramCommand(platform, msg, "/review") {
		t.Fatal("dynamic skill was not handled")
	}
	if got := session.prompts[len(session.prompts)-1]; got != "Use the \"review\" skill." {
		t.Fatalf("OpenCode skill prompt = %q", got)
	}
}

func TestChiefTelegramHelpListsCompleteCommands(t *testing.T) {
	b, _, msg, p := newChiefCommandFixture(t)
	if !b.handleTelegramCommand(p, msg, "/help") {
		t.Fatal("help command was not handled")
	}
	got := p.lastReply()
	for _, want := range []string{"/commands", "/compact", "/skill", "/run_cmd", "others|7d|<id>|unarchive", "MCP/Skills", "/dream-log", "/dream-restore", "/dream-prompt"} {
		if !strings.Contains(got, want) {
			t.Errorf("help omitted %q:\n%s", want, got)
		}
	}
}

func TestChiefTelegramStatusIncludesOriginalQuickControls(t *testing.T) {
	b, _, msg, p := newChiefCommandFixture(t)
	cronStore, err := chief.NewCronStore(b.workspaceDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, prompt := range []string{"first", "second"} {
		if err := cronStore.Add(&chief.CronJob{Prompt: prompt, CronExpr: "0 * * * *", Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	b.mu.Lock()
	b.cronStore = cronStore
	b.mu.Unlock()

	if !b.handleTelegramCommand(p, msg, "/status") {
		t.Fatal("status command was not handled")
	}
	if got := p.lastReply(); !strings.Contains(got, "⏰ Cron Jobs: 2") {
		t.Fatalf("status omitted the cron count: %s", got)
	}
	for _, data := range []string{
		"cmd:/model", "cmd:/reasoning", "cmd:/agent",
		"cmd:/list", "cmd:/main", "cmd:/skills",
		"cmd:/reload", "cmd:/compact",
	} {
		if !p.hasButtonData(data) {
			t.Errorf("status omitted quick control %s", data)
		}
	}
}

func TestChiefHarnessSwitchWriteFailure(t *testing.T) {
	bridge, _, msg, _ := newChiefCommandFixture(t)
	rec, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil {
		t.Fatal(err)
	}
	before := rec.Provider
	rec.Usage = make(chan int)
	if err := bridge.hostServer(t).switchAgentHarness(rec, "other"); err == nil || rec.Provider != before {
		t.Fatalf("failed switch: provider=%s error=%v", rec.Provider, err)
	}
}

func TestChiefTelegramFailedAgentWriteRestoresDefaults(t *testing.T) {
	bridge, session, msg, _ := newChiefCommandFixture(t)
	rec, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil {
		t.Fatal(err)
	}
	side, err := bridge.createSideAgent("telegram:2", "Other Chief session")
	if err != nil {
		t.Fatal(err)
	}
	other := &fakeChiefCommandSession{ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: side.Cwd}), thinking: "low"}
	bridge.hostServer(t).mu.Lock()
	bridge.hostServer(t).agents[side.ID] = &managedAgent{record: *side, session: other}
	bridge.hostServer(t).mu.Unlock()
	before := rec.UpdatedAt
	rec.RuntimeInfo = &store.AgentRuntimeInfo{Extra: map[string]any{"unencodable": make(chan int)}}
	if err := bridge.setChiefTelegramThinking(rec, "high"); err == nil {
		t.Fatal("expected invalid agent record to fail")
	}
	state, err := session.GetState(t.Context())
	if err != nil || state.ThinkingLevel != "" {
		t.Errorf("live setting not restored: %+v, %v", state, err)
	}
	if other.thinking != "low" || rec.UpdatedAt != before {
		t.Errorf("partial update: other=%q record=%s", other.thinking, rec.UpdatedAt)
	}
	cfg, _ := bridge.hostServer(t).store.LoadDaemonConfig()["chief"].(map[string]any)
	if _, exists := cfg["thinking"]; exists {
		t.Errorf("failed update added a default: %+v", cfg)
	}
}

func TestChiefTelegramConfigFailure(t *testing.T) {
	bridge, session, msg, platform := newChiefCommandFixture(t)
	blockConfigWrites(t, bridge.hostServer(t))
	for _, command := range []string{"/agent pi", "/reasoning high"} {
		if !bridge.handleTelegramCommand(platform, msg, command) || !strings.Contains(platform.lastReply(), "failed") {
			t.Errorf("%s: %s", command, platform.lastReply())
		}
	}
	state, err := session.GetState(t.Context())
	if err != nil || state.ThinkingLevel != "" {
		t.Fatalf("unsaved reasoning applied: %+v, %v", state, err)
	}
}

func TestChiefTelegramModelPaginationAndReasoning(t *testing.T) {
	bridge, session, msg, platform := newChiefCommandFixture(t)
	rec, err := bridge.activeAgentForSessionKey(msg.SessionKey)
	if err != nil {
		t.Fatal(err)
	}
	models := make([]sdk.CatalogModel, 10)
	for i := range models {
		id := fmt.Sprintf("model-%02d", i+1)
		models[i] = sdk.CatalogModel{
			ID: id, Label: id, Provider: "pi", IsSelectable: true,
			ThinkingOptions: []sdk.ThinkingOption{{ID: "off", Label: "Off"}, {ID: "low", Label: "Low"}, {ID: "custom", Label: "Custom"}, {ID: "xhigh", Label: "Extra High"}},
		}
	}
	bridge.hostServer(t).storeProviderCatalog(rec.Cwd, &providerCatalog{entries: []map[string]any{{"provider": "pi", "models": models}}})
	if !bridge.handleTelegramCommand(platform, msg, "/model page 2") {
		t.Fatal("model pagination was not handled")
	}
	modelText := platform.replies[len(platform.replies)-1]
	if !strings.Contains(modelText, "2/2") || !strings.Contains(modelText, "model-09") || strings.Contains(modelText, "model-01") {
		t.Fatalf("unexpected model page: %s", modelText)
	}
	if !bridge.handleTelegramCommand(platform, msg, "/reasoning") {
		t.Fatal("reasoning command was not handled")
	}
	rows := platform.buttons[len(platform.buttons)-1]
	reasoningText := platform.replies[len(platform.replies)-1]
	if !strings.Contains(reasoningText, "medium") || len(rows) != 2 || len(rows[0]) != 3 || len(rows[1]) != 1 {
		t.Fatalf("reasoning must use model options in rows of three: %q %+v", reasoningText, rows)
	}
	if !bridge.handleTelegramCommand(platform, msg, "/model model-02") || !bridge.handleTelegramCommand(platform, msg, "/reasoning xhigh") {
		t.Fatal("model or reasoning selection was not handled")
	}
	cfg := bridge.loadConfig()
	state, err := session.GetState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "model-02" || cfg.Thinking != "xhigh" || state.Model == nil || state.Model.ID != "model-02" || state.ThinkingLevel != "xhigh" {
		t.Fatalf("model/reasoning not applied to config and live session: cfg=%+v state=%+v", cfg, state)
	}
}

func TestChiefTelegramCronListShowsTargetAndError(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.store.SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"telegram": map[string]any{"defaultChatId": 42}},
	})
	cs := srv.chief.cronStore
	legacy := &chief.CronJob{ID: "legacy", CronExpr: "0 9 * * *", Prompt: "Morning"}
	if err := cs.Add(legacy); err != nil {
		t.Fatal(err)
	}
	failed := &chief.CronJob{ID: "failed", SessionKey: "telegram:7", RunAt: time.Now().Add(time.Hour).Format(time.RFC3339), Prompt: "Check"}
	if err := cs.Add(failed); err != nil {
		t.Fatal(err)
	}
	cs.MarkRun(failed.ID, errors.New("target unreachable"), true)

	p := &fakeChiefCommandPlatform{}
	if !srv.chief.handleTelegramCommand(p, &chief.TelegramMessage{SessionKey: "telegram:42"}, "/cron") {
		t.Fatal("/cron was not handled")
	}
	reply := p.lastReply()
	for _, want := range []string{"session=`telegram:42`", "session=`telegram:7`", "error: target unreachable"} {
		if !strings.Contains(reply, want) {
			t.Errorf("/cron reply missing %q: %s", want, reply)
		}
	}
}
