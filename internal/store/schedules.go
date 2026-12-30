package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ByteTrue/byspace/internal/home"
)

type Cadence struct {
	Type       string `json:"type"` // "every" | "cron"
	EveryMs    int64  `json:"everyMs,omitempty"`
	Expression string `json:"expression,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
}

type TargetConfig struct {
	Provider         string `json:"provider"`
	Cwd              string `json:"cwd"`
	ModeID           string `json:"modeId,omitempty"`
	Model            string `json:"model,omitempty"`
	ThinkingOptionID string `json:"thinkingOptionId,omitempty"`
	// ArchiveOnFinish is a pointer because the field is tri-state: absent means "archive" (the
	// default the runner applies), false means the user turned it off. A plain bool with omitempty
	// dropped every explicit false, so the form read the knob back as "not set".
	ArchiveOnFinish *bool   `json:"archiveOnFinish,omitempty"`
	Isolation       string  `json:"isolation,omitempty"`
	Title           *string `json:"title,omitempty"`
	// The rest of a new agent's config. A schedule created from an agent carries them over so each
	// run starts the agent the way the caller runs; dropping them on save loses them for every run.
	ProviderOptions map[string]any `json:"providerOptions,omitempty"`
	FeatureValues   map[string]any `json:"featureValues,omitempty"`
	SystemPrompt    *string        `json:"systemPrompt,omitempty"`
}

type Target struct {
	Type    string        `json:"type"` // "agent" | "new-agent"
	AgentID string        `json:"agentId,omitempty"`
	Config  *TargetConfig `json:"config,omitempty"`
}

// RunWorkspacePolicy is retained only while a run is unresolved. Editing the
// schedule must not change the disposition of an already launched Workspace.
type RunWorkspacePolicy struct {
	Isolation       string `json:"isolation"`
	ArchiveOnFinish *bool  `json:"archiveOnFinish,omitempty"`
}

type Run struct {
	WorkspacePolicy *RunWorkspacePolicy `json:"workspacePolicy,omitempty"`
	ID              string              `json:"id"`
	ScheduledFor    string              `json:"scheduledFor"`
	StartedAt       string              `json:"startedAt"`
	EndedAt         *string             `json:"endedAt"`
	Status          string              `json:"status"` // "running" | "succeeded" | "failed"
	AgentID         *string             `json:"agentId"`
	WorkspaceID     *string             `json:"workspaceId,omitempty"`
	Output          *string             `json:"output"`
	Error           *string             `json:"error"`
	CleanupError    *string             `json:"cleanupError,omitempty"`
}

type StoredSchedule struct {
	ID        string  `json:"id"`
	Revision  string  `json:"revision,omitempty"`
	Name      *string `json:"name"`
	Prompt    string  `json:"prompt"`
	Cadence   Cadence `json:"cadence"`
	Target    Target  `json:"target"`
	Status    string  `json:"status"` // "active" | "paused" | "completed"
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
	NextRunAt *string `json:"nextRunAt"`
	LastRunAt *string `json:"lastRunAt"`
	PausedAt  *string `json:"pausedAt"`
	ExpiresAt *string `json:"expiresAt"`
	MaxRuns   *int    `json:"maxRuns"`
	Runs      []Run   `json:"runs"`
}

type Summary struct {
	ID        string  `json:"id"`
	Revision  string  `json:"revision,omitempty"`
	Name      *string `json:"name"`
	Prompt    string  `json:"prompt"`
	Cadence   Cadence `json:"cadence"`
	Target    Target  `json:"target"`
	Status    string  `json:"status"`
	CreatedAt string  `json:"createdAt"`
	UpdatedAt string  `json:"updatedAt"`
	NextRunAt *string `json:"nextRunAt"`
	LastRunAt *string `json:"lastRunAt"`
	PausedAt  *string `json:"pausedAt"`
	ExpiresAt *string `json:"expiresAt"`
	MaxRuns   *int    `json:"maxRuns"`
}

func (s StoredSchedule) ToSummary() Summary {
	return Summary{
		ID:        s.ID,
		Revision:  s.Revision,
		Name:      s.Name,
		Prompt:    s.Prompt,
		Cadence:   s.Cadence,
		Target:    s.Target,
		Status:    s.Status,
		CreatedAt: s.CreatedAt,
		UpdatedAt: s.UpdatedAt,
		NextRunAt: s.NextRunAt,
		LastRunAt: s.LastRunAt,
		PausedAt:  s.PausedAt,
		ExpiresAt: s.ExpiresAt,
		MaxRuns:   s.MaxRuns,
	}
}

// ScheduleStore persists schedule records as one JSON file each under $BYSPACE_HOME/schedules.
// Scheduling policy, validation and execution stay with internal/schedule.
type ScheduleStore struct {
	*storeCore
	store *Store
}

func NewScheduleStore(homeDir string) *ScheduleStore {
	return newScheduleStore(&storeCore{homeDir: homeDir}, nil)
}

func newScheduleStore(core *storeCore, owner *Store) *ScheduleStore {
	return &ScheduleStore{storeCore: core, store: owner}
}

func validScheduleID(id string) bool {
	return strings.TrimSpace(id) != "" && !strings.ContainsAny(id, `/\`)
}

func (s *ScheduleStore) schedulePath(id string) string {
	return filepath.Join(s.homeDir, home.SchedulesDir, id+".json")
}

// ListSchedules returns every parseable schedule oldest first. A damaged file is skipped so one
// bad record cannot stop the remaining schedules from ticking.
func (s *ScheduleStore) ListSchedules() ([]StoredSchedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(filepath.Join(s.homeDir, home.SchedulesDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []StoredSchedule{}, nil
		}
		return nil, err
	}
	out := make([]StoredSchedule, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		fileID := strings.TrimSuffix(entry.Name(), ".json")
		var sched StoredSchedule
		if err := home.ReadJSONFile(filepath.Join(s.homeDir, home.SchedulesDir, entry.Name()), &sched); err != nil || sched.ID == "" || sched.ID != fileID {
			continue
		}
		if sched.Runs == nil {
			sched.Runs = []Run{}
		}
		out = append(out, sched)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].CreatedAt < out[j].CreatedAt
	})
	return out, nil
}

// GetSchedule reads one schedule; a missing or invalid id is (nil, nil).
func (s *ScheduleStore) GetSchedule(id string) (*StoredSchedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validScheduleID(id) {
		return nil, nil
	}
	var sched StoredSchedule
	if err := home.ReadJSONFile(s.schedulePath(id), &sched); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if sched.ID != id {
		return nil, fmt.Errorf("schedule %s: stored id %q does not match filename", id, sched.ID)
	}
	if sched.Runs == nil {
		sched.Runs = []Run{}
	}
	return &sched, nil
}

// SaveSchedule atomically writes one schedule record.
func (s *ScheduleStore) SaveSchedule(record StoredSchedule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validScheduleID(record.ID) {
		return fmt.Errorf("invalid schedule id: %q", record.ID)
	}
	path := s.schedulePath(record.ID)
	var existing StoredSchedule
	if err := home.ReadJSONFile(path, &existing); err == nil {
		if existing.ID != record.ID {
			return fmt.Errorf("refusing to overwrite schedule %s: stored id %q does not match", record.ID, existing.ID)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("refusing to overwrite damaged schedule %s: %w", record.ID, err)
	}
	if record.Runs == nil {
		record.Runs = []Run{}
	}
	return s.writeJSONValue(path, record, 0o600)
}

// DeleteSchedule removes one schedule; a missing or invalid id is a no-op.
func (s *ScheduleStore) DeleteSchedule(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validScheduleID(id) {
		return nil
	}
	err := os.Remove(s.schedulePath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
