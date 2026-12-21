package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
)

type chiefPromptSignalSession struct {
	providers.ManagedSession
	prompted   chan struct{}
	promptText chan string
}

func (s *chiefPromptSignalSession) Prompt(_ context.Context, text string, _ []sdk.ImageContent) error {
	if s.promptText != nil {
		s.promptText <- text
	}
	close(s.prompted)
	return nil
}

func TestChiefCronExpiredTargetStaysFailedAfterRestart(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	dir := t.TempDir()
	jobs, err := chief.NewCronStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		if err := jobs.Add(&chief.CronJob{ID: "expired", SessionKey: "telegram:missing", RunAt: time.Now().Add(-time.Minute).Format(time.RFC3339), Enabled: true, Prompt: "Check deployment"}); err != nil {
			t.Fatal(err)
		}
		var failedAt time.Time
		for i := 0; i < 2; i++ {
			recovered, err := chief.NewCronStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			scheduler := chief.NewCronScheduler(recovered, srv.chief.runCronJob, time.UTC)
			scheduler.Start()
			time.Sleep(time.Second)
			synctest.Wait()
			scheduler.Stop()
			stored := recovered.List()
			if len(stored) != 1 || stored[0].Enabled || stored[0].LastRun.IsZero() || !strings.Contains(stored[0].LastError, "telegram:missing") {
				t.Fatalf("invalid target should leave one disabled failure: %+v", stored)
			}
			if i == 1 && !failedAt.Equal(stored[0].LastRun) {
				t.Fatal("already failed reminder ran again")
			}
			failedAt = stored[0].LastRun
		}
	})
}

func TestChiefCronUsesExactSessionKeyWithoutMutatingMain(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if err := os.MkdirAll(srv.chief.workspaceDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	mainRec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	sideRec, err := srv.chief.createSideAgent("telegram:42:topic:7", "Side")
	if err != nil {
		t.Fatal(err)
	}
	sideSession := &chiefPromptSignalSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: sideRec.Cwd}),
		prompted:       make(chan struct{}),
	}
	srv.mu.Lock()
	srv.agents[sideRec.ID] = &managedPi{record: *sideRec, session: sideSession}
	srv.mu.Unlock()

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.chief.runCronJob(&chief.CronJob{ID: "job-1", SessionKey: "telegram:42:topic:7", Prompt: "side prompt"})
	}()
	select {
	case <-sideSession.prompted:
	case <-time.After(2 * time.Second):
		t.Fatal("cron did not prompt the session selected by SessionKey")
	}
	srv.chief.OnAgentTurnCompleted(*sideRec, "side done")
	if err := <-errCh; err != nil {
		t.Fatalf("runCronJob: %v", err)
	}
	currentMain := srv.chief.findExistingMainAgent()
	if got := currentMain.Labels[agentlabels.ChiefSessionKeyLabel]; got != "main" {
		t.Fatalf("main session key = %q, want main", got)
	}

	defaultSession := &chiefPromptSignalSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: sideRec.Cwd}),
		prompted:       make(chan struct{}),
	}
	srv.mu.Lock()
	srv.agents[sideRec.ID] = &managedPi{record: *sideRec, session: defaultSession}
	srv.mu.Unlock()
	srv.store.SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"telegram": map[string]any{"defaultSessionKey": "telegram:42:topic:7"}},
	})
	if got := srv.chief.loadConfig().Telegram.DefaultSessionKey; got != "telegram:42:topic:7" {
		t.Fatalf("saved default session key = %q", got)
	}
	defaultDone := make(chan error, 1)
	go func() {
		defaultDone <- srv.chief.runCronJob(&chief.CronJob{ID: "job-default", Prompt: "default prompt"})
	}()
	select {
	case <-defaultSession.prompted:
	case <-time.After(2 * time.Second):
		t.Fatal("cron did not resolve an empty SessionKey from the current default")
	}
	srv.chief.OnAgentTurnCompleted(*sideRec, "default done")
	if err := <-defaultDone; err != nil {
		t.Fatalf("runCronJob with default session: %v", err)
	}

	if err := srv.chief.runCronJob(&chief.CronJob{ID: "job-2", SessionKey: "telegram:missing", Prompt: "no fallback"}); err == nil {
		t.Fatal("unknown SessionKey unexpectedly fell back to another Chief session")
	}
	if got := mainRec.Labels[agentlabels.ChiefSessionKeyLabel]; got != "main" {
		t.Fatalf("main record was mutated to %q", got)
	}
}

func TestChiefCronLegacyJobUsesTelegramDefaultChatID(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := newChiefBridge(srv)
	if err := os.MkdirAll(bridge.workspaceDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := bridge.EnsureMainAgent(); err != nil {
		t.Fatal(err)
	}
	rec, err := bridge.createSideAgent("telegram:42", "Telegram default chat")
	if err != nil {
		t.Fatal(err)
	}
	session := &chiefPromptSignalSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		prompted:       make(chan struct{}),
		promptText:     make(chan string, 1),
	}
	srv.mu.Lock()
	srv.agents[rec.ID] = &managedPi{record: *rec, session: session}
	srv.mu.Unlock()
	srv.store.SaveDaemonConfig(map[string]any{
		"chief": map[string]any{"telegram": map[string]any{"defaultChatId": 42}},
	})

	done := make(chan error, 1)
	go func() {
		done <- bridge.runCronJob(&chief.CronJob{ID: "job-default-chat", Prompt: "legacy reminder"})
	}()
	var prompt string
	select {
	case prompt = <-session.promptText:
	case err := <-done:
		t.Fatalf("cron finished without prompting the default chat session: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("cron did not resolve the empty SessionKey from DefaultChatID")
	}
	if !strings.Contains(prompt, "legacy reminder") {
		t.Fatalf("default chat prompt = %q, want reminder", prompt)
	}
	bridge.OnAgentTurnCompleted(*rec, "Delivered in Telegram chat.")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runCronJob with DefaultChatID: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cron did not finish after the default chat turn completed")
	}

	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 2 {
		t.Fatalf("cron persisted %d agents, want main and the default chat only: %+v", len(agents), agents)
	}
}

func TestChiefAutomaticPromptsWaitForTurnCompletion(t *testing.T) {
	tests := map[string]func(*chiefBridge) error{
		"cron": func(bridge *chiefBridge) error {
			return bridge.runCronJob(&chief.CronJob{Description: "check", SessionKey: "main", Prompt: "run cron", Mute: true})
		},
	}
	for name, run := range tests {
		t.Run(name, func(t *testing.T) {
			srv := newTestServer(t, t.TempDir())
			bridge := newChiefBridge(srv)
			main, err := bridge.EnsureMainAgent()
			if err != nil {
				t.Fatal(err)
			}
			rec := *main
			session := &chiefPromptSignalSession{
				ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
				prompted:       make(chan struct{}),
			}
			mp := &managedPi{record: rec, session: session}
			srv.mu.Lock()
			srv.agents[rec.ID] = mp
			srv.mu.Unlock()

			done := make(chan error, 1)
			go func() { done <- run(bridge) }()
			select {
			case <-session.prompted:
			case <-time.After(5 * time.Second):
				t.Fatal("automatic prompt was not submitted")
			}
			bridge.OnAgentTurnCompleted(rec, "finished")
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("%s returned error after successful turn: %v", name, err)
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("%s did not return after turn completion", name)
			}
		})
	}
}

func TestChiefDreamTriggerWaitReturnsSummary(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := srv.chief
	started := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	bridge.mu.Lock()
	bridge.dream = chief.NewDreamScheduler(bridge.workspaceDir(), chief.DefaultConfig().Dream, chief.DefaultConfig().Location(), func(string) (string, error) {
		close(started)
		<-release
		return "dream summary", nil
	})
	bridge.dream.Start()
	bridge.mu.Unlock()
	// Dream only runs the agent when a journal record is pending after the last cursor.
	if _, err := chief.AppendCheckpoint(bridge.workspaceDir(), "test", "checkpoint", time.Now()); err != nil {
		t.Fatalf("append checkpoint: %v", err)
	}
	responded := make(chan string, 1)
	sink := &recordingSink{onText: func(text string) {
		if strings.Contains(text, "chief.trigger.response") {
			responded <- text
		}
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.handleChiefTrigger(context.Background(), sink, json.RawMessage(`{"type":"chief.trigger.request","requestId":"dream-wait","action":"dream","wait":true}`))
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("synchronous Dream did not start")
	}
	close(release)
	select {
	case text := <-responded:
		if !strings.Contains(text, "dream summary") {
			t.Fatalf("Dream response did not include summary: %s", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Dream summary response was not sent")
	}
	<-done
}

func TestChiefDreamUsesEphemeralSession(t *testing.T) {
	tmp := t.TempDir()
	faithful := writeFaithfulFakePi(t)
	argvLog := filepath.Join(tmp, "argv.log")
	wrapper := filepath.Join(tmp, "fake-pi-with-log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"" + argvLog + "\"\nexec \"" + faithful + "\" \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: wrapper}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	bridge := newChiefBridge(srv)
	srv.chief = bridge
	if _, err := bridge.runDreamPrompt("dream task"); err != nil {
		t.Fatalf("run Dream: %v", err)
	}
	argv, err := os.ReadFile(argvLog)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(argv), "--no-session") {
		t.Fatalf("Dream did not use an ephemeral provider session: %s", argv)
	}
	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 0 {
		t.Fatalf("ephemeral Dream leaked %d persisted agents", len(agents))
	}
	srv.mu.Lock()
	loaded := len(srv.agents)
	srv.mu.Unlock()
	if loaded != 0 {
		t.Fatalf("ephemeral Dream leaked %d loaded agents", loaded)
	}
}

func TestChiefCronPiScheduledPromptWithoutDefault(t *testing.T) {
	const title = "Review {content} changes"
	const body = "Compare {description} with last week's 50% sample"
	prompts := make(chan string, 2)
	srv := newHeartbeatPi(t, func(_, last string) string {
		prompts <- last
		return "Review complete."
	})
	jobs := srv.chief.cron.Store()
	if err := jobs.Add(&chief.CronJob{
		Description: title, Prompt: body, Enabled: true,
		RunAt: time.Now().Add(-time.Minute).Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, 45*time.Second, func() bool {
		pending := jobs.List()
		if len(pending) != 0 && pending[0].LastError != "" {
			t.Fatal(pending[0].LastError)
		}
		return len(pending) == 0
	}, "scheduled reminder to finish")
	if len(prompts) != 1 {
		t.Fatalf("got %d scheduled prompts, want one", len(prompts))
	}
	prompt := <-prompts
	for _, literal := range []string{title, body, "{content}", "{description}"} {
		if strings.Count(prompt, literal) != 1 {
			t.Errorf("want %q exactly once in %s", literal, prompt)
		}
	}
	agents, err := srv.Store().ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || !agentlabels.IsChiefMainSession(agents[0].Labels) {
		t.Fatalf("cron without a default persisted agents = %+v, want only main", agents)
	}
	mp, err := srv.chief.loadMainSession()
	if err != nil {
		t.Fatal(err)
	}
	if got := mp.session.LastAssistantText(); !strings.Contains(got, "Review complete.") {
		t.Fatalf("main reply = %q, want scheduled answer", got)
	}
}

func TestChiefCronWithoutSessionPromptsMainSession(t *testing.T) {
	tmp := t.TempDir()
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(tmp, "home"), Version: "test", PiCommand: filepath.Join(tmp, "missing-pi")}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	bridge := newChiefBridge(srv)
	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	rec := *main
	session := &chiefPromptSignalSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		prompted:       make(chan struct{}),
		promptText:     make(chan string, 1),
	}
	mp := &managedPi{record: rec, session: session}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		done <- bridge.runCronJob(&chief.CronJob{ID: "job-main-cron", Description: "Drink water", Prompt: "Remind me to drink water"})
	}()
	var prompt string
	select {
	case prompt = <-session.promptText:
	case err := <-done:
		t.Fatalf("cron finished without prompting main: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("cron did not prompt the main session")
	}
	if !strings.HasPrefix(prompt, "⏰ Scheduled reminder") {
		t.Fatalf("main prompt = %q, want concise scheduled reminder heading", prompt)
	}
	for _, literal := range []string{"Drink water", "Remind me to drink water"} {
		if strings.Count(prompt, literal) != 1 {
			t.Fatalf("main prompt = %q, want %q exactly once", prompt, literal)
		}
	}
	for _, forbidden := range []string{"Execute this scheduled cron job", "Rules:", "Scheduled task:"} {
		if strings.Contains(prompt, forbidden) {
			t.Fatalf("main prompt leaked internal text %q: %s", forbidden, prompt)
		}
	}
	bridge.OnAgentTurnCompleted(rec, "Time to drink water.")
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runCronJob: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cron did not return after the main turn completed")
	}
	agents, err := srv.store.ListAgents()
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 1 || !agentlabels.IsChiefMainSession(agents[0].Labels) {
		t.Fatalf("cron persisted agents = %+v, want only main", agents)
	}
}

func TestChiefAutomaticTurnReturnsFailure(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	bridge := newChiefBridge(srv)
	main, err := bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	rec := *main
	rec.LastStatus = "running"
	session := &chiefPromptSignalSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: rec.Cwd}),
		prompted:       make(chan struct{}),
	}
	mp := &managedPi{record: rec, session: session}
	srv.mu.Lock()
	srv.agents[rec.ID] = mp
	srv.mu.Unlock()

	type dreamResult struct {
		text string
		err  error
	}
	done := make(chan dreamResult, 1)
	go func() {
		text, err := bridge.runChiefTurn(context.Background(), mp, "consolidate memory", true)
		done <- dreamResult{text: text, err: err}
	}()
	select {
	case <-session.prompted:
	case <-time.After(5 * time.Second):
		t.Fatal("Dream prompt was not submitted")
	}

	bridge.OnAgentTurnFailed(rec, "provider exploded")
	select {
	case result := <-done:
		if result.err == nil || !strings.Contains(result.err.Error(), "provider exploded") {
			t.Fatalf("Dream error = %v, want provider failure", result.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Dream did not finish after the provider turn failed")
	}
}
