package server

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// idleChiefSession is a Chief session whose busy signals the idle sweep reads. The signals are set
// directly so a test can prove what "not idle" means without running a provider.
type idleChiefSession struct {
	providers.ManagedSession
	mu            sync.Mutex
	status        string
	activeTurn    string
	permissions   []map[string]any
	subagents     []sdk.SubagentDescriptor
	background    []sdk.BackgroundTask
	prompts       []string
	compactions   []string
	promptErr     error
	promptEntered chan struct{}
	promptGate    chan struct{}
}

func newIdleChiefSession(cwd string) *idleChiefSession {
	return &idleChiefSession{
		ManagedSession: providers.StartMockSession(providers.MockLaunchOptions{Cwd: cwd}),
		status:         "idle",
	}
}

func (s *idleChiefSession) Status() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *idleChiefSession) ActiveTurn() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != "running" {
		return "", ""
	}
	return s.activeTurn, ""
}

func (s *idleChiefSession) PendingPermissions() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.permissions...)
}

func (s *idleChiefSession) ListSubagents(string) []sdk.SubagentDescriptor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.SubagentDescriptor(nil), s.subagents...)
}

func (s *idleChiefSession) ManageBackgroundTerminal(context.Context, string) ([]sdk.BackgroundTask, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]sdk.BackgroundTask(nil), s.background...), nil
}

func (s *idleChiefSession) Prompt(_ context.Context, text string, _ []sdk.ImageContent) error {
	s.mu.Lock()
	s.prompts = append(s.prompts, text)
	promptErr := s.promptErr
	entered := s.promptEntered
	s.promptEntered = nil
	gate := s.promptGate
	s.mu.Unlock()
	if promptErr != nil {
		return promptErr
	}
	if entered != nil {
		close(entered)
	}
	if gate != nil {
		<-gate
	}
	return nil
}

func (s *idleChiefSession) refusePrompts(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.promptErr = err
}

func (s *idleChiefSession) Compact(_ context.Context, instructions string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compactions = append(s.compactions, instructions)
	return nil
}

func (s *idleChiefSession) startTurn(turnID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = "running"
	s.activeTurn = turnID
}

func (s *idleChiefSession) holdPermission(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.permissions = append(s.permissions, map[string]any{"id": id})
}

func (s *idleChiefSession) setSubagents(descriptors ...sdk.SubagentDescriptor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subagents = descriptors
}

func (s *idleChiefSession) setBackground(tasks ...sdk.BackgroundTask) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.background = tasks
}

func (s *idleChiefSession) recordedPrompts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.prompts...)
}

func (s *idleChiefSession) recordedCompactions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.compactions...)
}

// gatePrompt makes the next prompt block until the returned func is called, and reports when the
// session was prompted.
func (s *idleChiefSession) gatePrompt() (entered <-chan struct{}, release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	enteredCh := make(chan struct{})
	releaseCh := make(chan struct{})
	s.promptEntered = enteredCh
	s.promptGate = releaseCh
	var once sync.Once
	return enteredCh, func() { once.Do(func() { close(releaseCh) }) }
}

func idleChiefTimeline() []sdk.TimelineEntry {
	return []sdk.TimelineEntry{
		{Seq: 1, SeqEnd: 1, Item: sdk.TimelineItem{Type: "user_message", Text: "we decided to use Postgres"}},
		{Seq: 2, SeqEnd: 2, Item: sdk.TimelineItem{Type: "assistant_message", Text: "noted: Postgres it is"}},
	}
}

// idleChiefFixture is a daemon with one loaded Chief side session and an injected clock. The idle
// window is always swept at an explicit time, so nothing here waits for wall-clock time to pass.
type idleChiefFixture struct {
	t                   *testing.T
	srv                 *Server
	bridge              *chiefBridge
	rec                 store.AgentRecord
	session             *idleChiefSession
	now                 time.Time
	finishAutomaticTurn func()
}

const idleChiefCheckpoint = "[durable] the database is Postgres"

func newIdleChiefFixture(t *testing.T) *idleChiefFixture {
	t.Helper()
	// The server starts its own sweep goroutine; keep it away from the injected clock.
	previousInterval := chiefIdleSweepInterval
	chiefIdleSweepInterval = time.Hour
	t.Cleanup(func() { chiefIdleSweepInterval = previousInterval })

	srv, err := New(Options{HomeDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	bridge := srv.chief
	rec, err := bridge.createSideAgent("telegram:1", "Telegram test")
	if err != nil {
		t.Fatal(err)
	}
	f := &idleChiefFixture{
		t:      t,
		srv:    srv,
		bridge: bridge,
		rec:    *rec,
		now:    time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC),
	}
	bridge.now = func() time.Time { return f.now }
	f.session = f.load(*rec, idleChiefTimeline())
	bridge.archiveRunner = func(string) (string, error) { return idleChiefCheckpoint, nil }
	return f
}

// load installs a loaded runtime for a record and seeds its transcript.
func (f *idleChiefFixture) load(rec store.AgentRecord, timeline []sdk.TimelineEntry) *idleChiefSession {
	f.t.Helper()
	session := newIdleChiefSession(rec.Cwd)
	session.SeedTimeline(timeline)
	f.srv.mu.Lock()
	f.srv.agents[rec.ID] = &managedPi{record: rec, session: session}
	f.srv.mu.Unlock()
	return session
}

func (f *idleChiefFixture) sweep() {
	f.bridge.sweepIdleSessions(f.now)
}

func (f *idleChiefFixture) sweepAfter(d time.Duration) {
	f.bridge.sweepIdleSessions(f.now.Add(d))
}

func (f *idleChiefFixture) advance(d time.Duration) {
	f.now = f.now.Add(d)
}

func (f *idleChiefFixture) journal() []chief.JournalEntry {
	f.t.Helper()
	entries, err := chief.ReadJournal(f.bridge.workspaceDir())
	if err != nil {
		f.t.Fatal(err)
	}
	return entries
}

func (f *idleChiefFixture) saveChiefConfig(patch map[string]any) {
	f.t.Helper()
	f.srv.store.SaveDaemonConfig(map[string]any{"chief": patch})
}

// startAutomaticTurn runs an automatic Chief turn (cron, heartbeat or dream) against the session and
// returns once the bridge has registered the turn as in flight. The returned func ends the turn.
func (f *idleChiefFixture) startAutomaticTurn(prompt string) func() {
	f.t.Helper()
	f.srv.mu.Lock()
	mp := f.srv.agents[f.rec.ID]
	f.srv.mu.Unlock()
	if mp == nil {
		f.t.Fatal("the Chief session is not loaded")
	}
	entered, release := f.session.gatePrompt()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = f.bridge.runChiefTurn(ctx, mp, prompt, true)
	}()
	// runChiefTurn registers the in-flight turn before it prompts the session.
	<-entered
	var once sync.Once
	return func() {
		cancel()
		once.Do(release)
		<-done
	}
}

// addManagedChild records a managed subagent of the session and loads it with the given status.
func (f *idleChiefFixture) addManagedChild(status string) store.AgentRecord {
	f.t.Helper()
	ws, err := f.bridge.homeWorkspace()
	if err != nil {
		f.t.Fatal(err)
	}
	parentID := f.rec.ID
	rec := f.bridge.buildChiefAgentRecord(ws, "Child", map[string]string{ParentAgentIDLabel: parentID})
	rec.ParentAgentID = &parentID
	if err := f.srv.store.UpsertAgent(rec); err != nil {
		f.t.Fatal(err)
	}
	child := newIdleChiefSession(rec.Cwd)
	if status == "running" {
		child.startTurn("turn-child")
	}
	f.srv.mu.Lock()
	f.srv.agents[rec.ID] = &managedPi{record: rec, session: child}
	f.srv.mu.Unlock()
	return rec
}

func TestIdleChiefSessionArchivesAfterTheDefaultWindow(t *testing.T) {
	f := newIdleChiefFixture(t)

	f.sweep()
	f.sweepAfter(14*time.Minute + 59*time.Second)
	if entries := f.journal(); len(entries) != 0 {
		t.Fatalf("archived before the window elapsed: %#v", entries)
	}

	f.sweepAfter(15 * time.Minute)
	entries := f.journal()
	if len(entries) != 1 || entries[0].Content != idleChiefCheckpoint || entries[0].SessionKey != "telegram:1" {
		t.Fatalf("journal = %#v, want one checkpoint for telegram:1", entries)
	}
}

func TestIdleChiefArchiveWindowComesFromConfig(t *testing.T) {
	t.Run("canonical key", func(t *testing.T) {
		f := newIdleChiefFixture(t)
		f.saveChiefConfig(map[string]any{"sessionTtlMinutes": 1})

		f.sweep()
		f.sweepAfter(59 * time.Second)
		if entries := f.journal(); len(entries) != 0 {
			t.Fatalf("archived before the configured window: %#v", entries)
		}
		f.sweepAfter(time.Minute)
		if entries := f.journal(); len(entries) != 1 {
			t.Fatalf("journal = %#v, want one checkpoint", entries)
		}
	})

	t.Run("alias", func(t *testing.T) {
		f := newIdleChiefFixture(t)
		f.saveChiefConfig(map[string]any{"idleCompactAfterMinutes": 2})

		f.sweep()
		f.sweepAfter(119 * time.Second)
		if entries := f.journal(); len(entries) != 0 {
			t.Fatalf("archived before the aliased window: %#v", entries)
		}
		f.sweepAfter(2 * time.Minute)
		if entries := f.journal(); len(entries) != 1 {
			t.Fatalf("journal = %#v, want one checkpoint", entries)
		}
	})

	t.Run("zero disables idle archiving", func(t *testing.T) {
		f := newIdleChiefFixture(t)
		f.saveChiefConfig(map[string]any{"sessionTtlMinutes": 0})

		f.sweep()
		f.sweepAfter(24 * time.Hour)
		if entries := f.journal(); len(entries) != 0 {
			t.Fatalf("idle archiving ran while disabled: %#v", entries)
		}
	})

	t.Run("a config change applies without a restart", func(t *testing.T) {
		f := newIdleChiefFixture(t)
		f.saveChiefConfig(map[string]any{"sessionTtlMinutes": 60})
		f.bridge.ApplyConfig()

		f.sweep()
		f.sweepAfter(time.Hour)
		if entries := f.journal(); len(entries) != 1 {
			t.Fatalf("journal = %#v, want one checkpoint", entries)
		}

		f.saveChiefConfig(map[string]any{"sessionTtlMinutes": 0})
		f.bridge.ApplyConfig()
		f.load(f.rec, idleChiefTimeline())
		f.sweep()
		f.sweepAfter(24 * time.Hour)
		if entries := f.journal(); len(entries) != 1 {
			t.Fatalf("idle archiving kept running after being disabled: %#v", entries)
		}
	})
}

func TestIdleChiefArchiveLeavesTheProviderContextAlone(t *testing.T) {
	f := newIdleChiefFixture(t)
	mainRec, err := f.bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	mainSession := f.load(*mainRec, nil)

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	if entries := f.journal(); len(entries) != 1 || entries[0].SessionKey != "telegram:1" {
		t.Fatalf("journal = %#v, want one checkpoint for telegram:1", entries)
	}
	if compactions := f.session.recordedCompactions(); len(compactions) != 0 {
		t.Fatalf("idle archiving compacted the provider context: %q", compactions)
	}
	if prompts := f.session.recordedPrompts(); len(prompts) != 0 {
		t.Fatalf("idle archiving prompted the session: %q", prompts)
	}
	if compactions := mainSession.recordedCompactions(); len(compactions) != 0 {
		t.Fatalf("idle archiving compacted the main session: %q", compactions)
	}
	if prompts := mainSession.recordedPrompts(); len(prompts) != 0 {
		t.Fatalf("idle archiving sent something to the main session: %q", prompts)
	}
}

func TestIdleChiefArchiveNeverWakesASessionThatIsNotLoaded(t *testing.T) {
	f := newIdleChiefFixture(t)
	f.srv.mu.Lock()
	delete(f.srv.agents, f.rec.ID)
	f.srv.mu.Unlock()

	previous := startProviderSession
	startProviderSession = func(providers.LaunchConfig) (providers.ManagedSession, error) {
		t.Error("the idle sweep loaded a session")
		return nil, errors.New("unexpected launch")
	}
	t.Cleanup(func() { startProviderSession = previous })

	f.sweep()
	f.sweepAfter(time.Hour)

	if entries := f.journal(); len(entries) != 0 {
		t.Fatalf("archived a session that was not loaded: %#v", entries)
	}
	f.srv.mu.Lock()
	loaded := len(f.srv.agents)
	f.srv.mu.Unlock()
	if loaded != 0 {
		t.Fatalf("%d sessions loaded, want none", loaded)
	}
}

func TestIdleChiefArchiveSkipsSessionsThatAreStillBusy(t *testing.T) {
	busy := []struct {
		name string
		busy func(f *idleChiefFixture)
	}{
		{"running turn", func(f *idleChiefFixture) { f.session.startTurn("turn-1") }},
		{"pending permission", func(f *idleChiefFixture) { f.session.holdPermission("permission-1") }},
		{"automatic chief turn in flight", func(f *idleChiefFixture) {
			f.finishAutomaticTurn = f.startAutomaticTurn("heartbeat check")
		}},
		{"running managed subagent", func(f *idleChiefFixture) { f.addManagedChild("running") }},
		{"running provider subagent", func(f *idleChiefFixture) {
			f.session.setSubagents(sdk.SubagentDescriptor{ID: "sub-1", ParentAgentID: f.rec.ID, Status: "running"})
		}},
		{"provider background work", func(f *idleChiefFixture) {
			f.session.setBackground(sdk.BackgroundTask{ID: "bg-1", Status: "running"})
		}},
	}
	for _, tc := range busy {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdleChiefFixture(t)
			tc.busy(f)

			f.sweep()
			f.sweepAfter(time.Hour)

			if entries := f.journal(); len(entries) != 0 {
				t.Fatalf("archived a busy session: %#v", entries)
			}
			if f.finishAutomaticTurn != nil {
				f.finishAutomaticTurn()
			}
		})
	}

	t.Run("finished work does not block", func(t *testing.T) {
		f := newIdleChiefFixture(t)
		f.addManagedChild("idle")
		f.session.setSubagents(sdk.SubagentDescriptor{ID: "sub-1", ParentAgentID: f.rec.ID, Status: "completed"})
		f.session.setBackground(sdk.BackgroundTask{ID: "bg-1", Status: "completed"})

		f.sweep()
		f.sweepAfter(15 * time.Minute)

		if entries := f.journal(); len(entries) != 1 {
			t.Fatalf("journal = %#v, want one checkpoint", entries)
		}
	})
}

func TestIdleChiefActivityResetsTheWindow(t *testing.T) {
	activity := []struct {
		name string
		act  func(f *idleChiefFixture)
	}{
		{"web prompt", func(f *idleChiefFixture) {
			f.bridge.OnWebPromptSubmitted(f.rec, "remember my editor is Neovim")
		}},
		{"telegram prompt", func(f *idleChiefFixture) {
			// The provider refuses the prompt, so no turn-end hook ever runs: the submitted prompt
			// is the only thing that can keep the session from being archived.
			f.session.refusePrompts(errors.New("provider refused the prompt"))
			msg := &chief.TelegramMessage{
				SessionKey: "telegram:1",
				Content:    "remember my editor is Neovim",
				ReplyCtx:   chief.TelegramReplyContext{ChatID: 1},
			}
			f.bridge.handleTelegramText(&fakeChiefCommandPlatform{}, msg, true)
		}},
		{"stream item", func(f *idleChiefFixture) {
			f.bridge.OnAgentStreamItem(f.rec, sdk.TimelineItem{Type: "assistant_message", Text: "thinking it over"})
		}},
		{"turn completed", func(f *idleChiefFixture) {
			f.bridge.OnAgentTurnCompleted(f.rec, "done")
		}},
		{"turn failed", func(f *idleChiefFixture) {
			f.bridge.OnAgentTurnFailed(f.rec, "boom")
		}},
		{"turn canceled", func(f *idleChiefFixture) {
			f.bridge.OnAgentTurnCanceled(f.rec)
		}},
		{"automatic turn", func(f *idleChiefFixture) {
			finish := f.startAutomaticTurn("heartbeat check")
			finish()
		}},
	}
	for _, tc := range activity {
		t.Run(tc.name, func(t *testing.T) {
			f := newIdleChiefFixture(t)
			f.sweep()

			f.advance(10 * time.Minute)
			tc.act(f)

			f.sweepAfter(14 * time.Minute)
			if entries := f.journal(); len(entries) != 0 {
				t.Fatalf("archived while the session was still active: %#v", entries)
			}
			f.sweepAfter(15 * time.Minute)
			if entries := f.journal(); len(entries) != 1 {
				t.Fatalf("journal = %#v, want one checkpoint after the window", entries)
			}
		})
	}
}

func TestIdleChiefArchiveSkipsEphemeralAndForeignSessions(t *testing.T) {
	f := newIdleChiefFixture(t)
	ws, err := f.bridge.homeWorkspace()
	if err != nil {
		t.Fatal(err)
	}

	ephemeral := f.bridge.buildChiefAgentRecord(ws, "Chief archiver", map[string]string{
		agentlabels.ChiefEphemeralSessionLabel: "true",
		agentlabels.ChiefSessionKeyLabel:       "archiver",
	})
	if err := f.srv.store.UpsertAgent(ephemeral); err != nil {
		t.Fatal(err)
	}
	f.load(ephemeral, idleChiefTimeline())

	foreign := f.bridge.buildChiefAgentRecord(ws, "Elsewhere", map[string]string{
		agentlabels.ChiefSessionKeyLabel: "elsewhere",
	})
	foreign.WorkspaceID = "workspace-elsewhere"
	if err := f.srv.store.UpsertAgent(foreign); err != nil {
		t.Fatal(err)
	}
	f.load(foreign, idleChiefTimeline())

	f.sweep()
	f.sweepAfter(time.Hour)

	// The fixture's own side session is a Chief session and archives; the ephemeral archiver turn and
	// the session in another workspace must not.
	for _, entry := range f.journal() {
		if entry.SessionKey != "telegram:1" {
			t.Fatalf("archived a session that is not a Chief session: %#v", entry)
		}
	}
	if entries := f.journal(); len(entries) != 1 {
		t.Fatalf("journal = %#v, want only the fixture session's checkpoint", entries)
	}
}

func TestIdleChiefArchiveCoversMainAndSideSessions(t *testing.T) {
	f := newIdleChiefFixture(t)
	mainRec, err := f.bridge.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	f.load(*mainRec, idleChiefTimeline())

	f.sweep()
	f.sweepAfter(15 * time.Minute)

	entries := f.journal()
	if len(entries) != 2 {
		t.Fatalf("journal = %#v, want a checkpoint for the main and the side session", entries)
	}
	keys := map[string]bool{}
	for _, entry := range entries {
		keys[entry.SessionKey] = true
	}
	if !keys["main"] || !keys["telegram:1"] {
		t.Fatalf("journal session keys = %v, want main and telegram:1", keys)
	}
}

func TestIdleChiefArchiveNeverRunsTwoArchivesForOneSession(t *testing.T) {
	f := newIdleChiefFixture(t)
	var calls, inFlight, maxInFlight int32
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	f.bridge.archiveRunner = func(string) (string, error) {
		atomic.AddInt32(&calls, 1)
		running := atomic.AddInt32(&inFlight, 1)
		for {
			seen := atomic.LoadInt32(&maxInFlight)
			if running <= seen || atomic.CompareAndSwapInt32(&maxInFlight, seen, running) {
				break
			}
		}
		enteredOnce.Do(func() { close(entered) })
		<-release
		atomic.AddInt32(&inFlight, -1)
		return idleChiefCheckpoint, nil
	}

	f.sweep()
	first := make(chan struct{})
	go func() {
		defer close(first)
		f.sweepAfter(15 * time.Minute)
	}()
	<-entered

	second := make(chan struct{})
	go func() {
		defer close(second)
		f.sweepAfter(15 * time.Minute)
	}()
	// Both sweeps are past their idle checks now: the second one has to wait for the per-session
	// archive lock instead of starting a second archive.
	waitForArchiveLockWaiter(t)
	close(release)
	<-first
	<-second

	if got := atomic.LoadInt32(&maxInFlight); got != 1 {
		t.Fatalf("%d archives ran at once for one session", got)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("archiver ran %d times, want once", got)
	}
	if entries := f.journal(); len(entries) != 1 {
		t.Fatalf("journal = %#v, want one checkpoint", entries)
	}
}

// waitForArchiveLockWaiter waits until a goroutine is parked inside the archiver waiting on the
// per-session archive lock. The first sweep is parked in the archiver runner, so whoever is waiting
// there is the second sweep, and the two archives really did overlap in time.
func waitForArchiveLockWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !goroutineWaitingInsideArchiver() {
		if time.Now().After(deadline) {
			t.Fatal("the second sweep never reached the per-session archive lock")
		}
		runtime.Gosched()
	}
}

func goroutineWaitingInsideArchiver() bool {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	for _, stack := range strings.Split(string(buf), "\n\n") {
		// The per-session archive path blocks on its mutex; a Chief scheduler waiting on some other
		// sync primitive must not be mistaken for it.
		if strings.Contains(stack, "/internal/chief.") && strings.Contains(stack, "sync.(*Mutex).Lock") {
			return true
		}
	}
	return false
}

func TestChiefIdleSweepRunsFromTheServerAndStopsOnClose(t *testing.T) {
	previousInterval := chiefIdleSweepInterval
	chiefIdleSweepInterval = 5 * time.Millisecond
	t.Cleanup(func() { chiefIdleSweepInterval = previousInterval })

	srv, err := New(Options{HomeDir: t.TempDir(), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	bridge := srv.chief
	rec, err := bridge.createSideAgent("telegram:1", "Telegram test")
	if err != nil {
		t.Fatal(err)
	}
	session := newIdleChiefSession(rec.Cwd)
	session.SeedTimeline(idleChiefTimeline())
	srv.mu.Lock()
	srv.agents[rec.ID] = &managedPi{record: *rec, session: session}
	srv.mu.Unlock()
	bridge.archiveRunner = func(string) (string, error) { return idleChiefCheckpoint, nil }

	// The window is measured from the last activity the bridge recorded: seeding it an hour ago says
	// this session has already been quiet for longer than the default window.
	bridge.mu.Lock()
	bridge.lastActivity[rec.ID] = time.Now().Add(-time.Hour)
	bridge.mu.Unlock()

	entries := waitForJournalEntries(t, bridge.workspaceDir(), 1)
	if entries[0].Content != idleChiefCheckpoint {
		t.Fatalf("journal = %#v, want the checkpoint the server sweep wrote", entries)
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = srv.Close()
	}()
	select {
	case <-closed:
	case <-time.After(30 * time.Second):
		t.Fatal("Close did not stop the idle sweep")
	}
}
