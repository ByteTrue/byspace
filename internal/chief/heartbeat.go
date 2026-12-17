package chief

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const HeartbeatPreamble = "[System Heartbeat Check]\nHere is the current HEARTBEAT.md from your workspace.\nExecute any active or due tasks under \"## Active Tasks\".\nIf nothing needs to be reported to the user right now, reply with ONLY \"HEARTBEAT_OK\" and nothing else.\n\n"

func HeartbeatHasActiveTasks(content string) (bool, string) {
	lines := strings.Split(content, "\n")
	inActive := false
	inComment := false
	var activeLines []string

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if inComment {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		if strings.HasPrefix(line, "<!--") {
			inComment = !strings.Contains(line, "-->")
			continue
		}
		if strings.HasPrefix(line, "##") && !strings.HasPrefix(line, "###") {
			heading := strings.TrimSpace(line[2:])
			inActive = strings.HasPrefix(strings.ToLower(heading), "active tasks")
		}
		if !inActive || line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		activeLines = append(activeLines, raw)
	}
	return len(activeLines) > 0, strings.Join(activeLines, "\n")
}

type HeartbeatRunnerFunc func(prompt string) error

type HeartbeatStatus struct {
	Enabled      bool   `json:"enabled"`
	Paused       bool   `json:"paused"`
	IntervalMins int    `json:"intervalMins"`
	RunCount     int    `json:"runCount"`
	SkipCount    int    `json:"skipCount"`
	LastRun      string `json:"lastRun,omitempty"`
	HasTasks     bool   `json:"hasTasks"`
	ActiveTasks  string `json:"activeTasks,omitempty"`
}

type HeartbeatScheduler struct {
	// CheckInbox runs independently of routine tasks. Set before Start.
	CheckInbox   func()
	workspaceDir string
	intervalMins int
	enabled      bool
	runner       HeartbeatRunnerFunc
	mu           sync.Mutex
	paused       bool
	running      bool
	runCount     int
	skipCount    int
	lastRun      time.Time
	stopCh       chan struct{}
	doneCh       chan struct{}
	stopOnce     sync.Once
}

func NewHeartbeatScheduler(workspaceDir string, cfg HeartbeatConfig, runner HeartbeatRunnerFunc) *HeartbeatScheduler {
	mins := cfg.IntervalMins
	if mins <= 0 {
		mins = 30
	}
	return &HeartbeatScheduler{
		workspaceDir: ExpandPath(workspaceDir),
		intervalMins: mins,
		enabled:      cfg.Enabled,
		runner:       runner,
		stopCh:       make(chan struct{}),
		doneCh:       make(chan struct{}),
	}
}

func (hs *HeartbeatScheduler) Start() {
	if !hs.enabled {
		close(hs.doneCh)
		return
	}
	go func() {
		defer close(hs.doneCh)
		hs.loop()
	}()
}

func (hs *HeartbeatScheduler) Stop() {
	hs.stopOnce.Do(func() {
		close(hs.stopCh)
		<-hs.doneCh
	})
}

func (hs *HeartbeatScheduler) loop() {
	ticker := time.NewTicker(time.Duration(hs.intervalMins) * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-hs.stopCh:
			return
		case <-ticker.C:
			hs.mu.Lock()
			paused := hs.paused
			hs.mu.Unlock()
			if !paused {
				hs.TriggerAndLog()
			}
		}
	}
}

func (hs *HeartbeatScheduler) TriggerAndLog() {
	if err := hs.Trigger(); err != nil {
		slog.Warn("chief: heartbeat failed", "err", err)
	}
}

func (hs *HeartbeatScheduler) Trigger() error {
	if hs.CheckInbox != nil {
		hs.CheckInbox()
	}
	hbPath := filepath.Join(hs.workspaceDir, "HEARTBEAT.md")
	data, err := os.ReadFile(hbPath)
	if err != nil {
		return err
	}
	hasTasks, _ := HeartbeatHasActiveTasks(string(data))
	hs.mu.Lock()
	if !hasTasks || hs.running {
		hs.skipCount++
		hs.mu.Unlock()
		return nil
	}
	hs.running = true
	hs.runCount++
	hs.lastRun = time.Now()
	hs.mu.Unlock()

	defer func() { hs.mu.Lock(); hs.running = false; hs.mu.Unlock() }()
	prompt := HeartbeatPreamble + string(data)
	return hs.runner(prompt)
}

func (hs *HeartbeatScheduler) Pause()  { hs.mu.Lock(); hs.paused = true; hs.mu.Unlock() }
func (hs *HeartbeatScheduler) Resume() { hs.mu.Lock(); hs.paused = false; hs.mu.Unlock() }

func (hs *HeartbeatScheduler) SetInterval(mins int) {
	if mins < 1 {
		mins = 1
	}
	hs.mu.Lock()
	hs.intervalMins = mins
	hs.mu.Unlock()
}

func (hs *HeartbeatScheduler) Status() HeartbeatStatus {
	hs.mu.Lock()
	defer hs.mu.Unlock()
	hbPath := filepath.Join(hs.workspaceDir, "HEARTBEAT.md")
	data, _ := os.ReadFile(hbPath)
	hasTasks, tasks := HeartbeatHasActiveTasks(string(data))
	var last string
	if !hs.lastRun.IsZero() {
		last = hs.lastRun.Format(time.RFC3339)
	}
	return HeartbeatStatus{
		Enabled:      hs.enabled,
		Paused:       hs.paused,
		IntervalMins: hs.intervalMins,
		RunCount:     hs.runCount,
		SkipCount:    hs.skipCount,
		LastRun:      last,
		HasTasks:     hasTasks,
		ActiveTasks:  tasks,
	}
}

func (hs *HeartbeatScheduler) StatusText() string {
	st := hs.Status()
	state := "enabled"
	if !st.Enabled {
		state = "disabled"
	} else if st.Paused {
		state = "paused"
	}
	last := "never"
	if st.LastRun != "" {
		last = st.LastRun
	}
	out := fmt.Sprintf("Heartbeat: %s (every %d mins)\nRuns: %d | Skips: %d | Last run: %s\nActive tasks in HEARTBEAT.md: %v",
		state, st.IntervalMins, st.RunCount, st.SkipCount, last, st.HasTasks)
	if st.HasTasks {
		out += "\n\n" + st.ActiveTasks
	}
	return out
}
