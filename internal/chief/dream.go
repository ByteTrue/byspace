package chief

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

type DreamRunnerFunc func(prompt string) (string, error)

// defaultDreamIntervalHours is how often Dream runs when neither an interval nor a cron
// expression is configured.
const defaultDreamIntervalHours = 2

type DreamStatus struct {
	Enabled        bool   `json:"enabled"`
	Running        bool   `json:"running"`
	IntervalHours  int    `json:"intervalHours"`
	PendingEntries int    `json:"pendingEntries"`
	Cursor         int    `json:"cursor"`
	LastRun        string `json:"lastRun,omitempty"`
	LastSummary    string `json:"lastSummary,omitempty"`
}

type DreamScheduler struct {
	// OnContextChanged runs after a successful publication releases the workspace and journal locks.
	// Set it before starting the scheduler.
	OnContextChanged func()

	workspaceDir  string
	intervalHours int
	cronExpr      string
	schedule      cron.Schedule
	loc           *time.Location
	enabled       bool
	runner        DreamRunnerFunc
	now           func() time.Time
	after         func(time.Duration) <-chan time.Time
	mu            sync.Mutex
	running       bool
	lastRun       time.Time
	lastSummary   string
	stopCh        chan struct{}
	doneCh        chan struct{}
	stopOnce      sync.Once
}

func NewDreamScheduler(workspaceDir string, cfg DreamConfig, loc *time.Location, runner DreamRunnerFunc) *DreamScheduler {
	hours := cfg.IntervalHours
	if hours <= 0 {
		hours = defaultDreamIntervalHours
	}
	if loc == nil {
		loc = time.Local
	}
	ds := &DreamScheduler{
		workspaceDir:  ExpandPath(workspaceDir),
		intervalHours: hours,
		cronExpr:      cfg.Cron,
		loc:           loc,
		enabled:       cfg.Enabled,
		runner:        runner,
		now:           time.Now,
		after:         time.After,
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
	if cfg.Cron != "" {
		schedule, err := cron.ParseStandard(cfg.Cron)
		if err != nil {
			slog.Warn("dream: cron expression does not parse, falling back to the interval", "cron", cfg.Cron, "err", err)
		} else {
			ds.schedule = schedule
		}
	}
	return ds
}

func (ds *DreamScheduler) Start() {
	if !ds.enabled {
		close(ds.doneCh)
		return
	}
	go func() {
		defer close(ds.doneCh)
		ds.loop()
	}()
}

func (ds *DreamScheduler) Stop() {
	ds.stopOnce.Do(func() {
		close(ds.stopCh)
		<-ds.doneCh
	})
}

// nextRun is the next time Dream runs after now: the cron expression on the Chief timezone's
// wall clock when one is configured, otherwise one interval from now.
func (ds *DreamScheduler) nextRun(now time.Time) time.Time {
	if ds.schedule != nil {
		return ds.schedule.Next(now.In(ds.loc))
	}
	return now.Add(time.Duration(ds.intervalHours) * time.Hour)
}

func (ds *DreamScheduler) loop() {
	for {
		wait := ds.nextRun(ds.now()).Sub(ds.now())
		select {
		case <-ds.stopCh:
			return
		case <-ds.after(wait):
			if _, err := ds.Run(false); err != nil {
				slog.Warn("dream: scheduled run failed", "err", err)
			}
		}
	}
}

// Run consolidates the journal records after the cursor. manual marks a run the user asked for;
// it only decides the subject of the memory commit.
func (ds *DreamScheduler) Run(manual bool) (string, error) {
	ds.mu.Lock()
	if ds.running {
		ds.mu.Unlock()
		return "", fmt.Errorf("dream is already running")
	}
	ds.running = true
	ds.mu.Unlock()

	var published bool
	defer func() {
		if published && ds.OnContextChanged != nil {
			ds.OnContextChanged()
		}
		ds.mu.Lock()
		ds.running = false
		ds.mu.Unlock()
	}()

	// The workspace memory lock keeps a memory restore from rewriting the memory while the run
	// writes it, and keeps two restores from colliding. It is taken before the snapshot, so the
	// lock file is part of the state a run compares itself against.
	release, err := AcquireDreamLock(ds.workspaceDir)
	if err != nil {
		return "", err
	}
	defer release()

	// The prompt names physical journal lines, so retention must not rewrite the file from here
	// until the agent is done reading them.
	endRead := beginDreamRead()
	defer endRead()

	cursor, err := ReadDreamCursor(ds.workspaceDir)
	if err != nil {
		return "", err
	}

	entries, err := ReadJournalSinceCursor(ds.workspaceDir, cursor)
	if err != nil {
		return "", err
	}

	if len(entries) == 0 {
		slog.Debug("dream: no pending journal records, skipping", "cursor", cursor)
		return "Nothing to consolidate: no journal records after the last processed cursor.", nil
	}
	newCursor := lastPendingCursor(entries)

	slog.Info("dream: starting consolidation", "entries", len(entries), "since_cursor", cursor, "new_cursor", newCursor)

	snapshot, err := takeWorkspaceSnapshot(ds.workspaceDir)
	if err != nil {
		return "", fmt.Errorf("chief: could not snapshot Dream workspace: %w", err)
	}

	// Restore puts back the original daily files. Replay the pending range to keep
	// decisions archived during Dream and retry any failed daily writes.
	restore := func(rollback bool) ([]string, []string, error) {
		reverted, leftAlone, err := snapshot.restore(ds.workspaceDir, rollback)
		if err == nil {
			err = syncDailyDecisions(ds.workspaceDir, cursor)
		}
		return reverted, leftAlone, err
	}

	// The cursor and generated context are part of the same update as the memory files.
	// Until the commit succeeds, any error must leave the journal range retryable.
	originalGit := snapshot.git
	rollback := func(cause error) (string, error) {
		snapshot.git = originalGit
		_, _, restoreErr := restore(true)
		return "", errors.Join(cause, restoreErr)
	}
	// Otherwise undoing Dream would also undo edits the user made since the last run.
	if _, changed, err := CommitMemory(ds.workspaceDir, "memory: preserve edits before Dream"); err != nil {
		return rollback(fmt.Errorf("chief: preserve edits before Dream: %w", err))
	} else if changed {
		snapshot.git, err = takeWorkspaceGitState(ds.workspaceDir)
		if err != nil {
			return rollback(err)
		}
	}
	summary, runErr := ds.runner(ds.buildPrompt(cursor, entries, newCursor))
	if runErr != nil {
		return rollback(runErr)
	}
	reverted, leftAlone, err := restore(false)
	if err != nil {
		return rollback(err)
	}
	contextChanged, err := SyncWorkspaceContext(ds.workspaceDir)
	if err != nil {
		return rollback(fmt.Errorf("chief: sync Dream workspace context: %w", err))
	}
	if newCursor > 0 {
		if err := SaveDreamCursor(ds.workspaceDir, newCursor); err != nil {
			return rollback(fmt.Errorf("chief: save Dream cursor: %w", err))
		}
	}
	subject := dreamCommitPeriodic
	if manual {
		subject = dreamCommitManual
	}
	if _, changed, err := CommitMemory(ds.workspaceDir, subject); err != nil {
		return rollback(fmt.Errorf("chief: commit Dream memory: %w", err))
	} else if changed {
		slog.Info("dream: memory recorded", "subject", subject)
	}

	summary = strings.TrimSpace(summary)
	if len(reverted) > 0 {
		summary += "\n\nReverted changes outside the memory: " + strings.Join(reverted, ", ")
	}
	if len(leftAlone) > 0 {
		summary += "\n\nSession notes left alone (written while the run was in flight): " + strings.Join(leftAlone, ", ")
	}

	ds.mu.Lock()
	ds.lastRun = ds.now()
	ds.lastSummary = summary
	ds.mu.Unlock()

	published = contextChanged
	return summary, nil
}

// lastPendingCursor is the newest pending record: the cursor Dream advances to once the run
// completes.
func lastPendingCursor(pending []JournalEntry) int {
	last := pending[0].Cursor
	for _, entry := range pending {
		if entry.Cursor > last {
			last = entry.Cursor
		}
	}
	return last
}

// buildPrompt is the Dream instruction followed by the history range the agent has to read. The
// journal contents stay in the journal: the agent reads the named lines itself.
func (ds *DreamScheduler) buildPrompt(cursor int, pending []JournalEntry, lastCursor int) string {
	dream := dreamPrompt(ds.workspaceDir)
	history := strings.TrimRight(renderDreamHistory(ds.workspaceDir, cursor, pending, lastCursor), " \t\r\n")
	return dream + "\n\n" + history
}

// DreamPromptOverrideMaxChars caps a workspace prompt override so a runaway file cannot fill the
// agent's context.
const DreamPromptOverrideMaxChars = 32_000

const dreamPromptTruncationMarker = "\n... (truncated)"

// DreamPromptOverridePath is the workspace file that replaces the bundled Dream prompt. It
// sits inside the Chief workspace, next to the files the agent owns, so it travels with them.
func DreamPromptOverridePath(workspaceDir string) string {
	return filepath.Join(ExpandPath(workspaceDir), "prompts", "dream.md")
}

// dreamPrompt is the instruction part of the prompt: the workspace override when there is one,
// the bundled prompt otherwise.
func dreamPrompt(workspaceDir string) string {
	if text, ok := dreamPromptOverride(workspaceDir); ok {
		return text
	}
	return BundledDreamPrompt(workspaceDir)
}

// dreamPromptOverride reads the workspace override. An unreadable, empty or blank override is no
// override, and an oversized one is truncated with a visible marker inside the cap.
func dreamPromptOverride(workspaceDir string) (string, bool) {
	path := DreamPromptOverridePath(workspaceDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	text := strings.TrimRight(string(raw), " \t\r\n")
	if text == "" {
		return "", false
	}
	runes := []rune(text)
	if len(runes) <= DreamPromptOverrideMaxChars {
		return text, true
	}
	slog.Warn("dream: workspace prompt override exceeds the cap, truncating", "path", path, "chars", len(runes), "cap", DreamPromptOverrideMaxChars)
	keep := DreamPromptOverrideMaxChars - len([]rune(dreamPromptTruncationMarker))
	return string(runes[:keep]) + dreamPromptTruncationMarker, true
}

// DreamPromptInfo describes the prompt a Dream run would use and where it comes from.
type DreamPromptInfo struct {
	// Override reports whether the workspace file replaces the bundled prompt.
	Override bool   `json:"override"`
	Path     string `json:"path"`
	Prompt   string `json:"prompt"`
}

// DreamPromptState reports the effective Dream prompt, the override file it would come from, and
// whether that file is in use. It reads the same state a run reads.
func DreamPromptState(workspaceDir string) DreamPromptInfo {
	override, inUse := dreamPromptOverride(workspaceDir)
	info := DreamPromptInfo{Override: inUse, Path: DreamPromptOverridePath(workspaceDir)}
	if inUse {
		info.Prompt = override
		return info
	}
	info.Prompt = BundledDreamPrompt(workspaceDir)
	return info
}

// BundledDreamPrompt is the Dream prompt BySpace ships, with its workspace paths filled in.
func BundledDreamPrompt(workspaceDir string) string {
	return strings.TrimRight(renderDreamTemplate(workspaceDir), " \t\r\n")
}

// InitializeDreamPromptOverride writes the bundled Dream prompt into the workspace override file
// when that file is missing or blank, and reports whether it wrote it. An override that already
// has content is left exactly as it is; an override that cannot be read is an error, because
// writing over it could destroy a prompt the user cannot see.
func InitializeDreamPromptOverride(workspaceDir string) (bool, error) {
	path := DreamPromptOverridePath(workspaceDir)
	if raw, err := os.ReadFile(path); err == nil {
		if strings.TrimSpace(string(raw)) != "" {
			return false, nil
		}
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("chief: could not read %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, []byte(BundledDreamPrompt(workspaceDir)+"\n"), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// renderDreamTemplate substitutes nanobot's placeholders, which are not Go template actions.
func renderDreamTemplate(workspaceDir string) string {
	return strings.NewReplacer(
		"{{ skill_creator_path }}", absolutePath(filepath.Join(ExpandPath(workspaceDir), ".agents", "skills", "skill-creator", "SKILL.md")),
	).Replace(bundledSection("agent/dream.md"))
}

func renderDreamHistory(workspaceDir string, cursor int, pending []JournalEntry, lastCursor int) string {
	last := pending[len(pending)-1]
	return strings.NewReplacer(
		"{{ path }}", absolutePath(JournalPath(workspaceDir)),
		"{{ start_line }}", strconv.Itoa(pending[0].Line),
		"{{ end_line }}", strconv.Itoa(last.Line),
		"{{ count }}", strconv.Itoa(len(pending)),
		"{{ since_cursor }}", strconv.Itoa(cursor),
		"{{ last_cursor }}", strconv.Itoa(lastCursor),
	).Replace(bundledSection("agent/dream_history.md"))
}

func absolutePath(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func (ds *DreamScheduler) Status() DreamStatus {
	ds.mu.Lock()
	defer ds.mu.Unlock()
	cursor, _ := ReadDreamCursor(ds.workspaceDir)
	entries, _ := ReadJournalSinceCursor(ds.workspaceDir, cursor)
	var last string
	if !ds.lastRun.IsZero() {
		last = ds.lastRun.Format(time.RFC3339)
	}
	return DreamStatus{
		Enabled:        ds.enabled,
		Running:        ds.running,
		IntervalHours:  ds.intervalHours,
		PendingEntries: len(entries),
		Cursor:         cursor,
		LastRun:        last,
		LastSummary:    ds.lastSummary,
	}
}

func (ds *DreamScheduler) StatusText() string {
	st := ds.Status()
	last := "never"
	if st.LastRun != "" {
		last = st.LastRun
	}
	schedule := fmt.Sprintf("every %dh", st.IntervalHours)
	if ds.cronExpr != "" {
		schedule = "cron " + ds.cronExpr + " " + ds.loc.String()
	}
	out := fmt.Sprintf("Dream: enabled=%v (%s)\nPending journal entries: %d (total lines: %d)\nLast run: %s",
		st.Enabled, schedule, st.PendingEntries, st.Cursor, last)
	if st.LastSummary != "" {
		out += "\nLast summary:\n" + st.LastSummary
	}
	return out
}
