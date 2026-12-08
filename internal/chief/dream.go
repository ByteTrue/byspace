package chief

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

type DreamRunnerFunc func(prompt string) (string, error)

type DreamStatus struct {
	Enabled        bool   `json:"enabled"`
	Running        bool   `json:"running"`
	IntervalHours  int    `json:"intervalHours"`
	MinEntries     int    `json:"minEntries"`
	PendingEntries int    `json:"pendingEntries"`
	Cursor         int    `json:"cursor"`
	LastRun        string `json:"lastRun,omitempty"`
	LastSummary    string `json:"lastSummary,omitempty"`
}

type DreamScheduler struct {
	workspaceDir  string
	intervalHours int
	minEntries    int
	enabled       bool
	runner        DreamRunnerFunc
	mu            sync.Mutex
	running       bool
	lastRun       time.Time
	lastSummary   string
	stopCh        chan struct{}
	doneCh        chan struct{}
	stopOnce      sync.Once
}

func NewDreamScheduler(workspaceDir string, cfg DreamConfig, runner DreamRunnerFunc) *DreamScheduler {
	hours := cfg.IntervalHours
	if hours <= 0 {
		hours = 6
	}
	minE := cfg.MinEntries
	if minE <= 0 {
		minE = 6
	}
	return &DreamScheduler{
		workspaceDir:  ExpandPath(workspaceDir),
		intervalHours: hours,
		minEntries:    minE,
		enabled:       cfg.Enabled,
		runner:        runner,
		stopCh:        make(chan struct{}),
		doneCh:        make(chan struct{}),
	}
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

func (ds *DreamScheduler) loop() {
	ticker := time.NewTicker(time.Duration(ds.intervalHours) * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ds.stopCh:
			return
		case <-ticker.C:
			_, _ = ds.Run(false)
		}
	}
}

func (ds *DreamScheduler) Run(force bool) (string, error) {
	ds.mu.Lock()
	if ds.running {
		ds.mu.Unlock()
		return "", fmt.Errorf("dream is already running")
	}
	ds.running = true
	ds.mu.Unlock()

	defer func() {
		ds.mu.Lock()
		ds.running = false
		ds.mu.Unlock()
	}()

	cursor, err := ReadDreamCursor(ds.workspaceDir)
	if err != nil {
		return "", err
	}
	entries, err := ReadJournalSinceCursor(ds.workspaceDir, cursor)
	if err != nil {
		return "", err
	}
	newCursor := cursor
	if len(entries) > 0 {
		newCursor = entries[len(entries)-1].Cursor
	}
	if !force && len(entries) < ds.minEntries {
		slog.Debug("dream: not enough new journal entries, skipping", "entries", len(entries), "min", ds.minEntries)
		return fmt.Sprintf("Skipped: only %d new journal entries (min %d). Use force to run anyway.", len(entries), ds.minEntries), nil
	}

	dreamTemplate := MustReadEmbeddedTemplate("agent/dream.md")
	var sb strings.Builder
	sb.WriteString(strings.TrimSpace(dreamTemplate))
	sb.WriteString("\n\n## New Conversation Journal Entries\n\n")
	if len(entries) == 0 {
		sb.WriteString("(No new journal entries since last cursor; review existing memory/MEMORY.md and memory/wiki/ for consistency and cleanup.)\n")
	} else {
		for _, e := range entries {
			content := e.Content
			if len([]rune(content)) > 1500 {
				content = string([]rune(content)[:1500]) + "...(truncated)"
			}
			line := fmt.Sprintf("- [cursor %d] [%s]", e.Cursor, e.Timestamp)
			if e.SessionKey != "" {
				line += fmt.Sprintf(" (%s)", e.SessionKey)
			}
			sb.WriteString(line + ": " + content + "\n")
		}
	}

	slog.Info("dream: starting consolidation", "entries", len(entries), "new_cursor", newCursor)
	summary, err := ds.runner(sb.String())
	if err != nil {
		return "", err
	}

	if contextChanged, syncErr := SyncWorkspaceContext(ds.workspaceDir); syncErr != nil {
		slog.Warn("dream: workspace context sync failed", "err", syncErr)
	} else {
		slog.Info("dream: workspace context synced", "changed", contextChanged)
	}
	_ = GitCommitWorkspace(ds.workspaceDir, "dream: consolidate memory and workspace")
	if newCursor > 0 {
		_ = SaveDreamCursor(ds.workspaceDir, newCursor)
	}

	ds.mu.Lock()
	ds.lastRun = time.Now()
	ds.lastSummary = strings.TrimSpace(summary)
	ds.mu.Unlock()

	return strings.TrimSpace(summary), nil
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
		MinEntries:     ds.minEntries,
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
	out := fmt.Sprintf("Dream: enabled=%v (every %dh, min %d entries)\nPending journal entries: %d (total lines: %d)\nLast run: %s",
		st.Enabled, st.IntervalHours, st.MinEntries, st.PendingEntries, st.Cursor, last)
	if st.LastSummary != "" {
		out += "\nLast summary:\n" + st.LastSummary
	}
	return out
}
