package chief

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

const MainSessionKey = "main"

// ResolveCronSessionKey returns the session that receives an existing cron job's result:
// an explicit job target wins, then the configured Telegram default, then the main session.
func ResolveCronSessionKey(jobSessionKey string, cfg TelegramConfig) string {
	if key := strings.TrimSpace(jobSessionKey); key != "" {
		return key
	}
	if key := DefaultTelegramSessionKey(cfg); key != "" {
		return key
	}
	return MainSessionKey
}

type CronJob struct {
	ID          string    `json:"id"`
	SessionKey  string    `json:"session_key,omitempty"`
	CronExpr    string    `json:"cron_expr,omitempty"`
	RunAt       string    `json:"run_at,omitempty"`
	Prompt      string    `json:"prompt"`
	Description string    `json:"description,omitempty"`
	Enabled     bool      `json:"enabled"`
	Mute        bool      `json:"mute,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	LastRun     time.Time `json:"last_run,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
}

type CronStore struct {
	path string
	mu   sync.Mutex
	jobs []*CronJob
}

func NewCronStore(dataDir string) (*CronStore, error) {
	p := filepath.Join(ExpandPath(dataDir), "crons.json")
	s := &CronStore{path: p}
	_ = s.Load()
	return s, nil
}

func (s *CronStore) Path() string { return s.path }

func (s *CronStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			s.jobs = nil
			return nil
		}
		return err
	}
	var jobs []*CronJob
	if err := json.Unmarshal(data, &jobs); err != nil {
		return err
	}
	s.jobs = jobs
	return nil
}

func (s *CronStore) saveLocked() error {
	data, err := json.MarshalIndent(s.jobs, "", "  ")
	if err != nil {
		return err
	}
	return AtomicWriteFile(s.path, append(data, '\n'), 0o600)
}

func (s *CronStore) Add(job *CronJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	if job.ID == "" {
		b := make([]byte, 3)
		_, _ = rand.Read(b)
		job.ID = hex.EncodeToString(b)
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = time.Now()
	}
	s.jobs = append(s.jobs, job)
	return s.saveLocked()
}

func (s *CronStore) reloadUnlocked() error {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return err
	}
	var jobs []*CronJob
	if err := json.Unmarshal(data, &jobs); err == nil {
		s.jobs = jobs
	}
	return nil
}

func (s *CronStore) List() []*CronJob {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	out := make([]*CronJob, len(s.jobs))
	for i, j := range s.jobs {
		cp := *j
		out[i] = &cp
	}
	return out
}

func (s *CronStore) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	for i, j := range s.jobs {
		if j.ID == id {
			s.jobs = append(s.jobs[:i], s.jobs[i+1:]...)
			_ = s.saveLocked()
			return true
		}
	}
	return false
}

// CronJobPatch describes the fields a cron edit changes. Nil fields stay as stored.
type CronJobPatch struct {
	CronExpr    *string
	RunAt       *string
	Prompt      *string
	Description *string
	SessionKey  *string
	Mute        *bool
}

// Update applies a field patch to one job in place. The job ID, creation time and last-run time
// survive; changing the schedule, prompt or target clears a stale failure, and repairing a failed
// one-shot re-enables it. A missing ID returns (nil, false, nil).
func (s *CronStore) Update(id string, patch CronJobPatch) (*CronJob, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	for _, j := range s.jobs {
		if j.ID != id {
			continue
		}
		wasFailedOneShot := !j.Enabled && strings.TrimSpace(j.LastError) != "" && j.RunAt != "" && j.CronExpr == ""
		behaviorChanged := false
		scheduleChanged := false
		if patch.CronExpr != nil {
			j.CronExpr = strings.TrimSpace(*patch.CronExpr)
			if j.CronExpr != "" {
				j.RunAt = ""
			}
			behaviorChanged = true
			scheduleChanged = true
		}
		if patch.RunAt != nil {
			j.RunAt = strings.TrimSpace(*patch.RunAt)
			if j.RunAt != "" {
				j.CronExpr = ""
			}
			behaviorChanged = true
			scheduleChanged = true
		}
		if patch.Prompt != nil {
			j.Prompt = strings.TrimSpace(*patch.Prompt)
			behaviorChanged = true
		}
		if patch.Description != nil {
			j.Description = strings.TrimSpace(*patch.Description)
		}
		if patch.SessionKey != nil {
			j.SessionKey = strings.TrimSpace(*patch.SessionKey)
			behaviorChanged = true
		}
		if patch.Mute != nil {
			j.Mute = *patch.Mute
		}
		if behaviorChanged {
			if scheduleChanged && wasFailedOneShot {
				j.Enabled = true
			}
			j.LastError = ""
		}
		if err := s.saveLocked(); err != nil {
			return nil, true, err
		}
		copy := *j
		return &copy, true, nil
	}
	return nil, false, nil
}

func (s *CronStore) SetEnabled(id string, enabled bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	for _, j := range s.jobs {
		if j.ID == id {
			j.Enabled = enabled
			_ = s.saveLocked()
			return true
		}
	}
	return false
}

func (s *CronStore) SetMute(id string, mute bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	for _, j := range s.jobs {
		if j.ID == id {
			j.Mute = mute
			_ = s.saveLocked()
			return true
		}
	}
	return false
}

func (s *CronStore) MarkRun(id string, runErr error, removeIfOneShot bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reloadUnlocked()
	for i, j := range s.jobs {
		if j.ID == id {
			if removeIfOneShot && j.RunAt != "" && j.CronExpr == "" && runErr == nil {
				s.jobs = append(s.jobs[:i], s.jobs[i+1:]...)
			} else {
				if removeIfOneShot && j.RunAt != "" && j.CronExpr == "" {
					j.Enabled = false
				}
				j.LastRun = time.Now()
				if runErr != nil {
					j.LastError = runErr.Error()
				} else {
					j.LastError = ""
				}
			}
			_ = s.saveLocked()
			return
		}
	}
}

// ValidateCronExpr validates a standard five-field cron expression (including CRON_TZ and
// descriptors) with the same parser the scheduler uses.
func ValidateCronExpr(expr string) error {
	expr = strings.TrimSpace(expr)
	if _, err := cron.ParseStandard(expr); err != nil {
		return fmt.Errorf("invalid cron expression %q: %w", expr, err)
	}
	return nil
}

// ParseAtTime resolves a one-shot time; a time without an explicit zone is read in loc.
func ParseAtTime(raw string, loc *time.Location) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	layouts := []string{
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
	}
	for _, l := range layouts {
		if l == time.RFC3339 {
			if t, err := time.Parse(l, raw); err == nil {
				return t, nil
			}
		} else {
			if t, err := time.ParseInLocation(l, raw, loc); err == nil {
				return t, nil
			}
		}
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return time.Now().Add(d), nil
	}
	return time.Time{}, fmt.Errorf("unsupported time format %q (use RFC3339, 'YYYY-MM-DD HH:MM', or duration like '15m')", raw)
}

type CronRunnerFunc func(job *CronJob) error

type CronScheduler struct {
	store       *CronStore
	runner      CronRunnerFunc
	cronEngine  *cron.Cron
	mu          sync.Mutex
	entryMap    map[string]cron.EntryID
	timers      map[string]*time.Timer
	running     map[string]bool
	lastModTime time.Time
	stopCh      chan struct{}
	doneCh      chan struct{}
	stopOnce    sync.Once
}

func (cs *CronScheduler) Store() *CronStore {
	return cs.store
}

func NewCronScheduler(store *CronStore, runner CronRunnerFunc, loc *time.Location) *CronScheduler {
	return &CronScheduler{
		store:      store,
		runner:     runner,
		cronEngine: cron.New(cron.WithLocation(loc)),
		entryMap:   make(map[string]cron.EntryID),
		timers:     make(map[string]*time.Timer),
		running:    make(map[string]bool),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
}

func (cs *CronScheduler) Start() {
	cs.Reload()
	cs.cronEngine.Start()
	go func() {
		defer close(cs.doneCh)
		cs.watchLoop()
	}()
}

func (cs *CronScheduler) Stop() {
	cs.stopOnce.Do(func() {
		close(cs.stopCh)
		<-cs.doneCh
		<-cs.cronEngine.Stop().Done()
		cs.mu.Lock()
		for _, t := range cs.timers {
			t.Stop()
		}
		cs.timers = make(map[string]*time.Timer)
		cs.mu.Unlock()
	})
}

func (cs *CronScheduler) watchLoop() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-cs.stopCh:
			return
		case <-ticker.C:
			if info, err := os.Stat(cs.store.Path()); err == nil {
				if !info.ModTime().Equal(cs.lastModTime) {
					cs.Reload()
				}
			}
		}
	}
}

func (cs *CronScheduler) Reload() {
	cs.mu.Lock()
	defer cs.mu.Unlock()

	if info, err := os.Stat(cs.store.Path()); err == nil {
		cs.lastModTime = info.ModTime()
	}

	for id, eid := range cs.entryMap {
		cs.cronEngine.Remove(eid)
		delete(cs.entryMap, id)
	}
	for id, t := range cs.timers {
		t.Stop()
		delete(cs.timers, id)
	}

	jobs := cs.store.List()
	for _, job := range jobs {
		if !job.Enabled {
			continue
		}
		j := job
		if j.CronExpr != "" {
			eid, err := cs.cronEngine.AddFunc(j.CronExpr, func() {
				cs.fire(j, false)
			})
			if err != nil {
				slog.Warn("cron: invalid expression", "id", j.ID, "expr", j.CronExpr, "err", err)
				continue
			}
			cs.entryMap[j.ID] = eid
		} else if j.RunAt != "" {
			at, err := time.Parse(time.RFC3339, j.RunAt)
			if err != nil {
				slog.Warn("cron: invalid run_at", "id", j.ID, "run_at", j.RunAt, "err", err)
				continue
			}
			delay := time.Until(at)
			if delay < 0 {
				delay = 500 * time.Millisecond
			}
			cs.timers[j.ID] = time.AfterFunc(delay, func() {
				cs.fire(j, true)
			})
		}
	}
}

func (cs *CronScheduler) fire(job *CronJob, oneShot bool) {
	cs.mu.Lock()
	if cs.running[job.ID] {
		cs.mu.Unlock()
		slog.Warn("cron: skipping overlapping run", "id", job.ID)
		return
	}
	cs.running[job.ID] = true
	cs.mu.Unlock()
	defer func() {
		cs.mu.Lock()
		delete(cs.running, job.ID)
		cs.mu.Unlock()
	}()

	slog.Info("cron: firing job", "id", job.ID, "desc", job.Description)
	err := cs.runner(job)
	cs.store.MarkRun(job.ID, err, oneShot)
}
