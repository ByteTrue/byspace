// Package schedule validates schedules and runs them on their cadence.
//
// The service owns scheduling policy, cadence and execution over the records persisted by
// internal/store's ScheduleStore (one JSON file each under $BYSPACE_HOME/schedules). A one-second
// tick fires every active schedule whose next run is due. What a run does - start an agent, prompt
// an existing one - lives with the daemon and is reached through Hooks.
package schedule

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ByteTrue/byspace/internal/store"
)

type Cadence = store.Cadence
type TargetConfig = store.TargetConfig
type Target = store.Target
type Run = store.Run
type StoredSchedule = store.StoredSchedule
type Summary = store.Summary

type CreateInput struct {
	Name      *string
	Prompt    string
	Cadence   Cadence
	Target    Target
	MaxRuns   *int
	ExpiresAt *string
	// RunOnCreate nil means the default: an interval schedule fires at once, a cron one waits for
	// its first slot.
	RunOnCreate *bool
}

// Optional is a field an update may set, clear (Set with a nil Value), or leave alone (not Set).
type Optional[T any] struct {
	Set   bool
	Value *T
}

// Present returns an Optional that sets the field to v (nil clears it).
func Present[T any](v *T) Optional[T] { return Optional[T]{Set: true, Value: v} }

// NewAgentConfigPatch is the writable half of a new-agent target's config.
type NewAgentConfigPatch struct {
	Provider         *string
	Cwd              *string
	Model            Optional[string]
	ModeID           Optional[string]
	ThinkingOptionID Optional[string]
	ArchiveOnFinish  *bool
	Isolation        *string
}

var (
	ErrEditConflict = errors.New("This schedule changed since you opened it")
	ErrEditDenied   = errors.New("Schedule access denied")
)

// EditRevision binds a persisted edit version to the Host and record being edited.
// An existing record with no version has a distinct initial base without a write on read.
func EditRevision(hostID, id, version string) string {
	return hostID + ":" + id + ":" + version
}

type EditPrecondition struct {
	HostID           string
	ExpectedRevision string
	// Check the current target and grant under the same lock as the edit.
	Allowed func(Target) bool
}

type UpdateInput struct {
	// Explicit command patches (MCP) do not originate from an editor snapshot.
	Edit           *EditPrecondition
	ID             string
	Name           Optional[string]
	Prompt         *string
	Cadence        *Cadence
	NewAgentConfig *NewAgentConfigPatch
	MaxRuns        Optional[int]
	ExpiresAt      Optional[string]
}

type ExecutionResult struct {
	CleanupError *string
	AgentID      *string
	Output       *string
}

// RunHandle is the run an Execute call is performing.
type RunHandle struct {
	ID     string
	record func(workspaceID string, agentID *string) error
}

// RecordWorkspace persists the run's Workspace before launch and its Agent
// before prompting. The runner must stop if either binding fails.
func (h RunHandle) RecordWorkspace(workspaceID string, agentID *string) error {
	if h.record == nil {
		return errors.New("schedule run has no workspace recorder")
	}
	return h.record(workspaceID, agentID)
}

// InterruptedWorkspace carries the durable claim across the recovery boundary.
type InterruptedWorkspace struct {
	ScheduleID, RunID, WorkspaceID string
	AgentID                        *string
	Isolation                      string
}

// Hooks connect the service to the daemon.
type Hooks struct {
	// Execute performs one run of a schedule.
	Execute func(ctx context.Context, sched StoredSchedule, run RunHandle) (ExecutionResult, error)
	// AgentLive reports whether an agent exists and is not archived.
	AgentLive func(agentID string) (bool, error)
	// ArchiveWorkspace archives the workspace of a run the daemon restart interrupted.
	ArchiveWorkspace func(InterruptedWorkspace) error
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// Logf reports failures the tick cannot return to anyone. Nil discards them.
	Logf func(format string, args ...any)
}

// TargetGoneError reports that a schedule's target no longer exists.
//
// Ported from ScheduleTargetGoneError: the agent was deleted or archived, or a new-agent cwd was
// removed. These are permanent, so the schedule completes instead of being retried until it
// burns through its budget.
type TargetGoneError struct {
	Reason string
}

func (e TargetGoneError) Error() string { return e.Reason }

const tickInterval = time.Second

type scheduleStore interface {
	GetSchedule(id string) (*StoredSchedule, error)
	ListSchedules() ([]StoredSchedule, error)
	SaveSchedule(record StoredSchedule) error
	DeleteSchedule(id string) error
}

// Service manages persisted schedules under $BYSPACE_HOME/schedules/*.json.
type Service struct {
	// mu serializes every read-modify-write of the schedule files.
	mu    sync.Mutex
	files scheduleStore
	hooks Hooks
	// Protected by mu. Waiting requests exclude other manual requests but
	// must not reserve execution until recovery has settled the saved runs.
	recovering chan struct{}
	waiting    map[string]bool

	runningMu sync.Mutex
	running   map[string]bool

	ctx     context.Context
	cancel  context.CancelFunc
	workers sync.WaitGroup
	started bool
}

func NewService(homeDir string, hooks Hooks) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		files:   store.NewScheduleStore(homeDir),
		hooks:   hooks,
		running: map[string]bool{},
		ctx:     ctx, cancel: cancel,
	}
}

func (s *Service) now() time.Time {
	if s.hooks.Now != nil {
		return s.hooks.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) logf(format string, args ...any) {
	if s.hooks.Logf != nil {
		s.hooks.Logf(format, args...)
	}
}

// isoTime formats a time the way Node's toISOString does.
func isoTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func parseTime(value string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, value)
}

func stringPtr(value string) *string { return &value }

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// newScheduleID is eight hex characters, as Node's generateScheduleId.
func newScheduleID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func notFound(id string) error { return fmt.Errorf("Schedule not found: %s", id) }

// update applies fn to one schedule under the lock. fn returns the next record and whether it
// changed; an unchanged record is not rewritten. A missing schedule is (nil, nil).
func (s *Service) update(id string, fn func(StoredSchedule) (StoredSchedule, bool, error)) (*StoredSchedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.files.GetSchedule(id)
	if err != nil || current == nil {
		return nil, err
	}
	next, changed, err := fn(*current)
	if err != nil {
		return nil, err
	}
	if !changed {
		return current, nil
	}
	if err := validateRecord(next); err != nil {
		return nil, err
	}
	if err := s.files.SaveSchedule(next); err != nil {
		return nil, err
	}
	return &next, nil
}

// validateRecord is the part of the protocol schema a record can violate through this service.
func validateRecord(sched StoredSchedule) error {
	if strings.TrimSpace(sched.Prompt) == "" {
		return errors.New("Schedule prompt is required")
	}
	if err := validateStoredCadence(sched.Cadence); err != nil {
		return err
	}
	switch sched.Target.Type {
	case "agent":
		if strings.TrimSpace(sched.Target.AgentID) == "" {
			return errors.New("agentId is required for an agent target")
		}
	case "new-agent":
		config := sched.Target.Config
		if config == nil || strings.TrimSpace(config.Provider) == "" {
			return errors.New("provider is required when target is new-agent")
		}
		if strings.TrimSpace(config.Cwd) == "" {
			return errors.New("cwd is required when target is new-agent")
		}
		if config.Isolation != "" && config.Isolation != "local" && config.Isolation != "worktree" {
			return fmt.Errorf("Invalid isolation: %q", config.Isolation)
		}
	default:
		return fmt.Errorf("Invalid schedule target type: %q", sched.Target.Type)
	}
	if sched.MaxRuns != nil && *sched.MaxRuns <= 0 {
		return errors.New("maxRuns must be a positive integer")
	}
	return nil
}

// ------------------------------------------------------------------------------------- helpers

func trimOptionalName(name *string) *string {
	if name == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*name)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func normalizePrompt(prompt string) (string, error) {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return "", errors.New("Schedule prompt is required")
	}
	return trimmed, nil
}

func normalizeMaxRuns(value *int) (*int, error) {
	if value == nil {
		return nil, nil
	}
	if *value <= 0 {
		return nil, errors.New("maxRuns must be a positive integer")
	}
	v := *value
	return &v, nil
}

// hasRunCapacity gates automatic admission. Every durable receipt reserves
// capacity, including when its terminal write fails. Recovery settles the same
// receipt in place.
func hasRunCapacity(sched StoredSchedule) bool {
	return sched.MaxRuns == nil || len(sched.Runs) < *sched.MaxRuns
}

func countCompletedRuns(sched StoredSchedule) int {
	count := 0
	for _, run := range sched.Runs {
		if run.Status != "running" {
			count++
		}
	}
	return count
}

// ShouldArchiveRunWorkspace: a run that never got an agent leaves nothing to inspect, so its
// workspace goes regardless of the setting; otherwise archiveOnFinish decides, defaulting to yes.
func ShouldArchiveRunWorkspace(agentID *string, archiveOnFinish *bool) bool {
	return agentID == nil || archiveOnFinish == nil || *archiveOnFinish
}

func shouldComplete(sched StoredSchedule, now time.Time) bool {
	if sched.ExpiresAt != nil {
		if expires, err := parseTime(*sched.ExpiresAt); err == nil && !expires.After(now) {
			return true
		}
	}
	if sched.MaxRuns == nil {
		return false
	}
	return countCompletedRuns(sched) >= *sched.MaxRuns
}

func completeSchedule(sched StoredSchedule, now time.Time) StoredSchedule {
	sched.Status = "completed"
	sched.NextRunAt = nil
	sched.PausedAt = nil
	sched.UpdatedAt = isoTime(now)
	return sched
}

// mergeCadenceTimezone keeps a cron schedule's time zone when an update sends a cron cadence
// without one.
func mergeCadenceTimezone(current, next Cadence) Cadence {
	if current.Type == "cron" && next.Type == "cron" && next.Timezone == "" && current.Timezone != "" {
		next.Timezone = current.Timezone
	}
	return next
}

func pauseSchedule(sched StoredSchedule, now time.Time) StoredSchedule {
	stamp := isoTime(now)
	sched.Status = "paused"
	sched.NextRunAt = nil
	sched.PausedAt = &stamp
	sched.UpdatedAt = stamp
	return sched
}

// advanceSchedule consumes a due slot even if there is no reachable successor.
// The caller commits the receipt and pause together, then reports the cadence error.
func advanceSchedule(sched StoredSchedule, from, now time.Time) (StoredSchedule, error) {
	next, err := nextRunAfter(sched.Cadence, from, now)
	if err != nil {
		return pauseSchedule(sched, now), err
	}
	sched.NextRunAt = stringPtr(isoTime(next))
	sched.UpdatedAt = isoTime(now)
	return sched, nil
}

// nextRunAfter advances from `from` until the next run is strictly after now.
func nextRunAfter(cadence Cadence, from, now time.Time) (time.Time, error) {
	next, err := ComputeNextRunAt(cadence, from)
	if err != nil {
		return time.Time{}, err
	}
	for !next.After(now) {
		if next, err = ComputeNextRunAt(cadence, next); err != nil {
			return time.Time{}, err
		}
	}
	return next, nil
}

func (s *Service) buildRecord(in CreateInput, name *string, prompt string, now time.Time) (StoredSchedule, error) {
	runOnCreate := in.Cadence.Type == "every"
	if in.RunOnCreate != nil {
		runOnCreate = *in.RunOnCreate
	}
	nextRunAt := now
	if !runOnCreate {
		computed, err := ComputeNextRunAt(in.Cadence, now)
		if err != nil {
			return StoredSchedule{}, err
		}
		nextRunAt = computed
	}
	maxRuns, err := normalizeMaxRuns(in.MaxRuns)
	if err != nil {
		return StoredSchedule{}, err
	}
	nowStr := isoTime(now)
	return StoredSchedule{
		Name:      name,
		Prompt:    prompt,
		Cadence:   in.Cadence,
		Target:    in.Target,
		Status:    "active",
		CreatedAt: nowStr,
		UpdatedAt: nowStr,
		NextRunAt: stringPtr(isoTime(nextRunAt)),
		ExpiresAt: in.ExpiresAt,
		MaxRuns:   maxRuns,
		Runs:      []Run{},
	}, nil
}

func (s *Service) createLocked(record StoredSchedule) (*StoredSchedule, error) {
	record.ID = newScheduleID()
	record.Revision = newUUID()
	if err := validateRecord(record); err != nil {
		return nil, err
	}
	if err := s.files.SaveSchedule(record); err != nil {
		return nil, err
	}
	return &record, nil
}

// --------------------------------------------------------------------------------- operations

func (s *Service) Create(in CreateInput) (*StoredSchedule, error) {
	prompt, err := normalizePrompt(in.Prompt)
	if err != nil {
		return nil, err
	}
	if err := ValidateCadence(in.Cadence); err != nil {
		return nil, err
	}
	record, err := s.buildRecord(in, trimOptionalName(in.Name), prompt, s.now())
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createLocked(record)
}

// CreateOrReplace creates a schedule, or refreshes the live one with the same name and target.
//
// Ported from createOrReplace: the MCP create tools call it, and a model re-running "set up a
// nightly check" must not mint one schedule per call. The match is the name and target
// (excluding archive policy). A completed schedule never matches.
func (s *Service) CreateOrReplace(in CreateInput) (*StoredSchedule, error) {
	name := trimOptionalName(in.Name)
	prompt, err := normalizePrompt(in.Prompt)
	if err != nil {
		return nil, err
	}
	if err := ValidateCadence(in.Cadence); err != nil {
		return nil, err
	}
	if name == nil {
		return s.Create(in)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.files.ListSchedules()
	if err != nil {
		return nil, err
	}
	if current := findScheduleReplacement(all, *name, in.Target); current != nil {
		now := s.now()
		cadence := mergeCadenceTimezone(current.Cadence, in.Cadence)
		updated := *current
		updated.Revision = newUUID()
		updated.Name = name
		updated.Prompt = prompt
		updated.Cadence = cadence
		updated.Target = inheritArchivePolicy(in.Target, current.Target)
		updated.NextRunAt = nil
		updated.UpdatedAt = isoTime(now)
		if in.MaxRuns != nil {
			maxRuns, err := normalizeMaxRuns(in.MaxRuns)
			if err != nil {
				return nil, err
			}
			updated.MaxRuns = maxRuns
		}
		if in.ExpiresAt != nil {
			updated.ExpiresAt = in.ExpiresAt
		}
		if !shouldComplete(updated, now) && hasRunCapacity(updated) {
			nextRunAt, err := replacementDeadline(in.RunOnCreate, cadence, current.Runs, now)
			if err != nil {
				return nil, err
			}
			if !shouldComplete(updated, nextRunAt) {
				updated.Status = "active"
				updated.PausedAt = nil
				updated.NextRunAt = stringPtr(isoTime(nextRunAt))
			}
		}
		// When saved limits prevent the next run, keep this match available
		// so a retry cannot create an unrestricted sibling.
		if updated.NextRunAt == nil && updated.Status != "paused" {
			updated = pauseSchedule(updated, now)
		}
		if err := validateRecord(updated); err != nil {
			return nil, err
		}
		if err := s.files.SaveSchedule(updated); err != nil {
			return nil, err
		}
		return &updated, nil
	}
	record, err := s.buildRecord(in, name, prompt, s.now())
	if err != nil {
		return nil, err
	}
	return s.createLocked(record)
}

func replacementDeadline(immediate *bool, cadence Cadence, runs []Run, now time.Time) (time.Time, error) {
	runOnCreate := cadence.Type == "every"
	if immediate != nil {
		runOnCreate = *immediate
	}
	if runOnCreate {
		return now, nil
	}

	// A clock rollback must not reopen the portion of the cadence already
	// covered by retained receipts.
	from := now
	for _, run := range runs {
		if due, err := parseTime(run.ScheduledFor); err == nil && due.After(from) {
			from = due
		}
	}
	return ComputeNextRunAt(cadence, from)
}

func findScheduleReplacement(schedules []StoredSchedule, name string, target Target) *StoredSchedule {
	identity := targetKey(withoutArchivePolicy(target))
	exact := targetKey(target)
	var fallback *StoredSchedule
	for i := range schedules {
		current := &schedules[i]
		if current.Status != "active" && current.Status != "paused" {
			continue
		}
		currentName := trimOptionalName(current.Name)
		if currentName == nil || *currentName != name ||
			targetKey(withoutArchivePolicy(current.Target)) != identity {
			continue
		}
		// Plain creates can leave siblings that differ only by archive policy.
		if targetKey(current.Target) == exact {
			return current
		}
		if fallback == nil {
			fallback = current
		}
	}
	return fallback
}

func withoutArchivePolicy(target Target) Target {
	if target.Type == "new-agent" && target.Config != nil && target.Config.ArchiveOnFinish != nil {
		config := *target.Config
		config.ArchiveOnFinish = nil
		target.Config = &config
	}
	return target
}

func inheritArchivePolicy(target, current Target) Target {
	if target.Type == "new-agent" && target.Config != nil && target.Config.ArchiveOnFinish == nil &&
		current.Config != nil && current.Config.ArchiveOnFinish != nil {
		config := *target.Config
		config.ArchiveOnFinish = current.Config.ArchiveOnFinish
		target.Config = &config
	}
	return target
}

// targetKey returns canonical JSON for a target, including nested option objects.
func targetKey(target Target) string {
	var identity map[string]any
	if target.Type == "agent" {
		identity = map[string]any{"type": target.Type, "agentId": target.AgentID}
	} else {
		identity = map[string]any{"type": target.Type, "config": target.Config}
	}
	raw, err := json.Marshal(identity)
	if err != nil {
		return ""
	}
	// Round-trip through a generic value so every object's keys come out sorted.
	var generic any
	if err := json.Unmarshal(raw, &generic); err != nil {
		return string(raw)
	}
	canonical, _ := json.Marshal(generic)
	return string(canonical)
}

func (s *Service) List() ([]StoredSchedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files.ListSchedules()
}

func (s *Service) Inspect(id string) (*StoredSchedule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inspectLocked(id)
}

func (s *Service) inspectLocked(id string) (*StoredSchedule, error) {
	sched, err := s.files.GetSchedule(id)
	if err != nil {
		return nil, err
	}
	if sched == nil {
		return nil, notFound(id)
	}
	return sched, nil
}

// Logs returns a schedule's runs, oldest first.
func (s *Service) Logs(id string) ([]Run, error) {
	sched, err := s.Inspect(id)
	if err != nil {
		return nil, err
	}
	runs := append([]Run(nil), sched.Runs...)
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].StartedAt < runs[j].StartedAt })
	return runs, nil
}

func (s *Service) Pause(id string) (*StoredSchedule, error) {
	paused, err := s.update(id, func(sched StoredSchedule) (StoredSchedule, bool, error) {
		if sched.Status == "completed" {
			return sched, false, fmt.Errorf("Schedule %s is already completed", id)
		}
		if sched.Status == "paused" {
			return sched, false, nil
		}
		return pauseSchedule(sched, s.now()), true, nil
	})
	if err != nil {
		return nil, err
	}
	if paused == nil {
		return nil, notFound(id)
	}
	return paused, nil
}

func (s *Service) Resume(id string) (*StoredSchedule, error) {
	resumed, err := s.update(id, func(sched StoredSchedule) (StoredSchedule, bool, error) {
		if sched.Status == "completed" {
			return sched, false, fmt.Errorf("Schedule %s is already completed", id)
		}
		if sched.Status == "active" {
			return sched, false, nil
		}
		now := s.now()
		next, err := ComputeNextRunAt(sched.Cadence, now)
		if err != nil {
			return sched, false, err
		}
		sched.Status = "active"
		sched.PausedAt = nil
		sched.NextRunAt = stringPtr(isoTime(next))
		sched.UpdatedAt = isoTime(now)
		return sched, true, nil
	})
	if err != nil {
		return nil, err
	}
	if resumed == nil {
		return nil, notFound(id)
	}
	return resumed, nil
}

func (s *Service) Update(in UpdateInput) (*StoredSchedule, error) {
	updated, err := s.update(in.ID, func(sched StoredSchedule) (StoredSchedule, bool, error) {
		if edit := in.Edit; edit != nil {
			if edit.Allowed == nil || !edit.Allowed(sched.Target) {
				return sched, false, ErrEditDenied
			}
			if edit.ExpectedRevision != EditRevision(edit.HostID, sched.ID, sched.Revision) {
				return sched, false, ErrEditConflict
			}
		}
		sched.Revision = newUUID()
		now := s.now()
		if in.Prompt != nil {
			prompt, err := normalizePrompt(*in.Prompt)
			if err != nil {
				return sched, false, err
			}
			sched.Prompt = prompt
		}
		if in.Name.Set {
			sched.Name = trimOptionalName(in.Name.Value)
		}
		if in.Cadence != nil {
			cadence := mergeCadenceTimezone(sched.Cadence, *in.Cadence)
			if err := ValidateCadence(cadence); err != nil {
				return sched, false, err
			}
			sched.Cadence = cadence
			sched.NextRunAt = nil
			if sched.Status == "active" {
				next, err := ComputeNextRunAt(cadence, now)
				if err != nil {
					return sched, false, err
				}
				sched.NextRunAt = stringPtr(isoTime(next))
			}
		}
		if in.NewAgentConfig != nil {
			if sched.Target.Type != "new-agent" {
				return sched, false, errors.New("new-agent config updates are only valid for new-agent target schedules")
			}
			target, err := applyNewAgentConfig(sched.Target, *in.NewAgentConfig)
			if err != nil {
				return sched, false, err
			}
			sched.Target = target
		}
		if in.MaxRuns.Set {
			maxRuns, err := normalizeMaxRuns(in.MaxRuns.Value)
			if err != nil {
				return sched, false, err
			}
			sched.MaxRuns = maxRuns
		}
		if in.ExpiresAt.Set {
			sched.ExpiresAt = in.ExpiresAt.Value
		}
		sched.UpdatedAt = isoTime(now)
		return sched, true, nil
	})
	if err != nil {
		return nil, err
	}
	if updated == nil {
		return nil, notFound(in.ID)
	}
	return updated, nil
}

// applyNewAgentConfig patches a new-agent target. A string field set to empty clears an optional
// knob (model, mode, thinking) and is refused for the two the run cannot do without.
func applyNewAgentConfig(target Target, patch NewAgentConfigPatch) (Target, error) {
	config := TargetConfig{}
	if target.Config != nil {
		config = *target.Config
	}
	if patch.Provider != nil {
		trimmed := strings.TrimSpace(*patch.Provider)
		if trimmed == "" {
			return target, errors.New("provider cannot be empty")
		}
		config.Provider = trimmed
	}
	if patch.Cwd != nil {
		trimmed := strings.TrimSpace(*patch.Cwd)
		if trimmed == "" {
			return target, errors.New("cwd cannot be empty")
		}
		config.Cwd = trimmed
	}
	setOptional := func(field Optional[string], into *string) {
		if !field.Set {
			return
		}
		if field.Value == nil {
			*into = ""
			return
		}
		*into = strings.TrimSpace(*field.Value)
	}
	setOptional(patch.Model, &config.Model)
	setOptional(patch.ModeID, &config.ModeID)
	setOptional(patch.ThinkingOptionID, &config.ThinkingOptionID)
	if patch.ArchiveOnFinish != nil {
		archive := *patch.ArchiveOnFinish
		config.ArchiveOnFinish = &archive
	}
	if patch.Isolation != nil {
		config.Isolation = *patch.Isolation
	}
	target.Config = &config
	return target, nil
}

func (s *Service) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files.DeleteSchedule(id)
}

// CompleteForAgent ends every heartbeat that targets an archived agent: it can never fire again.
func (s *Service) CompleteForAgent(agentID string) (int, error) {
	all, err := s.List()
	if err != nil {
		return 0, err
	}
	completed := 0
	for _, sched := range all {
		if sched.Target.Type != "agent" || sched.Target.AgentID != agentID || sched.Status == "completed" {
			continue
		}
		changed := false
		if _, err := s.update(sched.ID, func(current StoredSchedule) (StoredSchedule, bool, error) {
			if current.Target.Type != "agent" || current.Target.AgentID != agentID || current.Status == "completed" {
				return current, false, nil
			}
			changed = true
			return completeSchedule(current, s.now()), true, nil
		}); err != nil {
			s.logf("schedule %s: failed to complete for archived agent %s: %v", sched.ID, agentID, err)
			continue
		}
		if changed {
			completed++
		}
	}
	return completed, nil
}

// RunOnce runs a schedule now, outside its cadence, and returns it once the run has finished.
//
// A manual run does not move the next slot or complete the schedule. Its receipt stays in history.
func (s *Service) RunOnce(ctx context.Context, id string) (*StoredSchedule, error) {
	sched, err := s.reserveManualRun(ctx, id)
	if err != nil {
		return nil, err
	}
	defer s.unmarkRunning(id)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	s.runSchedule(runCtx, *sched, s.now(), true)
	return s.Inspect(id)
}

func (s *Service) reserveManualRun(ctx context.Context, id string) (*StoredSchedule, error) {
	// Read the persisted claims and reserve execution together. Startup recovery
	// must be able to reserve a stale record when manual admission refuses it.
	s.mu.Lock()
	defer s.mu.Unlock()
	// A manual run admitted before Start keeps its reservation. Once startup
	// begins, wait without holding the file lock needed by recovery.
	runningErr := fmt.Errorf("Schedule %s is already running", id)
	busy := s.waiting[id] || s.isRunning(id)
	if busy {
		return nil, runningErr
	}
	if ready := s.recovering; ready != nil {
		s.waiting[id] = true
		s.mu.Unlock()
		select {
		case <-s.ctx.Done():
		case <-ctx.Done():
		case <-ready:
		}
		s.mu.Lock()
		delete(s.waiting, id)
	}

	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sched, err := s.inspectLocked(id)
	if err != nil {
		return nil, err
	}
	if sched.Status == "completed" {
		return nil, fmt.Errorf("Schedule %s is already completed", id)
	}
	if slices.ContainsFunc(sched.Runs, func(run Run) bool { return run.Status == "running" }) {
		return nil, fmt.Errorf("Schedule %s has a run whose outcome has not been recorded", id)
	}
	if !s.markRunning(id) {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		return nil, runningErr
	}
	return sched, nil
}

func (s *Service) markRunning(id string) bool {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if s.ctx.Err() != nil || s.running[id] {
		return false
	}
	s.workers.Add(1)
	s.running[id] = true
	return true
}

func (s *Service) unmarkRunning(id string) {
	s.runningMu.Lock()
	delete(s.running, id)
	s.runningMu.Unlock()
	s.workers.Done()
}

func (s *Service) isRunning(id string) bool {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	return s.running[id]
}

// --------------------------------------------------------------------------------- the clock

// Start settles what the last daemon left behind, then fires due schedules every second.
func (s *Service) Start() {
	s.mu.Lock()
	s.runningMu.Lock()
	if s.started || s.ctx.Err() != nil {
		s.runningMu.Unlock()
		s.mu.Unlock()
		return
	}
	s.started = true
	s.recovering = make(chan struct{})
	s.waiting = make(map[string]bool)
	s.workers.Add(1)
	s.runningMu.Unlock()
	s.mu.Unlock()
	s.recoverInterruptedRuns()
	s.sweepOrphanedSchedules()
	s.mu.Lock()
	close(s.recovering)
	s.recovering = nil
	s.mu.Unlock()
	go func() {
		defer s.workers.Done()
		ticker := time.NewTicker(tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.Tick()
			}
		}
	}()
}

// Stop closes admission before waiting for the clock and both kinds of run to persist their outcome.
func (s *Service) Stop() {
	s.runningMu.Lock()
	s.cancel()
	s.runningMu.Unlock()
	s.workers.Wait()
}

// Tick completes the schedules that have run out and starts the ones that are due.
func (s *Service) Tick() {
	now := s.now()
	all, err := s.List()
	if err != nil {
		s.logf("schedule tick: %v", err)
		return
	}
	for _, sched := range all {
		if sched.Status != "active" || sched.NextRunAt == nil || s.isRunning(sched.ID) {
			continue
		}
		if shouldComplete(sched, now) {
			s.completeIfDue(sched.ID, now)
			continue
		}
		if !hasRunCapacity(sched) {
			continue
		}
		next, err := parseTime(*sched.NextRunAt)
		if err != nil || next.After(now) {
			continue
		}
		if !s.markRunning(sched.ID) {
			continue
		}
		go func(sched StoredSchedule) {
			defer s.unmarkRunning(sched.ID)
			s.runSchedule(s.ctx, sched, now, false)
		}(sched)
	}
}

func (s *Service) completeIfDue(id string, now time.Time) {
	if _, err := s.update(id, func(sched StoredSchedule) (StoredSchedule, bool, error) {
		if sched.Status != "active" || sched.NextRunAt == nil || !shouldComplete(sched, now) {
			return sched, false, nil
		}
		return completeSchedule(sched, now), true, nil
	}); err != nil {
		s.logf("schedule %s: failed to complete: %v", id, err)
	}
}

// recoverInterruptedRuns records unconfirmed outcomes and skips overdue slots.
func (s *Service) recoverInterruptedRuns() {
	all, err := s.List()
	if err != nil {
		s.logf("schedule recovery: %v", err)
		return
	}
	now := s.now()
	for _, sched := range all {
		s.recoverInterruptedSchedule(sched.ID, now)
	}
}

func (s *Service) recoverInterruptedSchedule(id string, now time.Time) {
	// Recovery and an arriving manual run use the same per-schedule reservation.
	if !s.markRunning(id) {
		return
	}
	defer s.unmarkRunning(id)

	var interruptedWorkspace *InterruptedWorkspace
	var advanceErr error
	_, err := s.update(id, func(current StoredSchedule) (StoredSchedule, bool, error) {
		priorRuns := current.Runs
		runs, workspace := settleInterruptedRuns(current, now)
		interruptedWorkspace = workspace
		interrupted := runs != nil
		if interrupted {
			current.Runs = runs
			current.UpdatedAt = isoTime(now)
		}
		if current.Status != "active" {
			return current, interrupted, nil
		}
		due, needsRecovery := recoverySlot(current.NextRunAt, priorRuns, now)
		if (interrupted || needsRecovery) && shouldComplete(current, now) {
			// Do not expand archive eligibility when recovery can now complete
			// the schedule without calculating a reachable successor.
			interruptedWorkspace = nil
			return completeSchedule(current, now), true, nil
		}
		if !needsRecovery {
			return current, interrupted, nil
		}
		current, advanceErr = advanceSchedule(current, due, now)
		return current, true, nil
	})
	if err != nil {
		s.logf("schedule %s: recovery failed: %v", id, err)
		return
	}
	if advanceErr != nil {
		s.logf("schedule %s: paused during recovery after successor calculation failed: %v", id, advanceErr)
		// Previously this path could not persist recovery or reach cleanup.
		// Ownership of these legacy workspaces is not established here.
		return
	}
	if interruptedWorkspace != nil && s.hooks.ArchiveWorkspace != nil {
		if err := s.hooks.ArchiveWorkspace(*interruptedWorkspace); err != nil {
			s.logf("schedule %s: failed to archive interrupted run workspace %s: %v", id, interruptedWorkspace.WorkspaceID, err)
		}
	}
}

func recoverySlot(next *string, runs []Run, now time.Time) (time.Time, bool) {
	if next != nil {
		due, err := parseTime(*next)
		// The clock may have moved backwards since this slot was durably claimed.
		return due, err == nil && (!due.After(now) || hasUnresolvedScheduledSlot(runs, due))
	}
	// A spent budget can leave an interrupted receipt and no cursor. If the
	// limit was raised, continue after the newest claim, which may already
	// have a terminal receipt.
	for i := len(runs) - 1; i >= 0; i-- {
		if runs[i].Status == "running" {
			due, err := parseTime(runs[len(runs)-1].ScheduledFor)
			if err != nil {
				due, err = parseTime(runs[i].ScheduledFor)
			}
			return due, err == nil
		}
	}
	return time.Time{}, false
}

func settleInterruptedRuns(sched StoredSchedule, now time.Time) ([]Run, *InterruptedWorkspace) {
	var runs []Run
	var workspace *InterruptedWorkspace
	ended := isoTime(now)
	message := "Daemon restarted before the scheduled run outcome was recorded"
	for i, run := range sched.Runs {
		if run.Status != "running" {
			continue
		}
		if runs == nil {
			runs = append([]Run(nil), sched.Runs...)
			// Preserve the existing cleanup decision for the first interrupted run.
			workspace = interruptedRunWorkspace(sched, run)
		}
		runs[i].Status = "failed"
		runs[i].WorkspacePolicy = nil
		runs[i].EndedAt = &ended
		runs[i].Error = &message
	}
	return runs, workspace
}

func interruptedRunWorkspace(sched StoredSchedule, run Run) *InterruptedWorkspace {
	config := sched.Target.Config
	if sched.Target.Type != "new-agent" || config == nil || run.WorkspaceID == nil || run.ID == "" {
		return nil
	}
	isolation, archive := config.Isolation, config.ArchiveOnFinish
	if policy := run.WorkspacePolicy; policy != nil {
		isolation, archive = policy.Isolation, policy.ArchiveOnFinish
	}
	if !ShouldArchiveRunWorkspace(run.AgentID, archive) {
		return nil
	}
	return &InterruptedWorkspace{
		ScheduleID: sched.ID, RunID: run.ID, WorkspaceID: *run.WorkspaceID,
		AgentID: run.AgentID, Isolation: isolation,
	}
}

// sweepOrphanedSchedules completes heartbeats whose agent was deleted or archived while the daemon
// was down: they can never fire successfully.
func (s *Service) sweepOrphanedSchedules() {
	if s.hooks.AgentLive == nil {
		return
	}
	all, err := s.List()
	if err != nil {
		s.logf("schedule sweep: %v", err)
		return
	}
	now := s.now()
	for _, sched := range all {
		if sched.Target.Type != "agent" || sched.Status == "completed" {
			continue
		}
		live, err := s.hooks.AgentLive(sched.Target.AgentID)
		if err != nil {
			s.logf("schedule %s: read heartbeat target: %v", sched.ID, err)
			continue
		}
		if live {
			continue
		}
		if _, err := s.update(sched.ID, func(current StoredSchedule) (StoredSchedule, bool, error) {
			if current.Target.Type != "agent" || current.Status == "completed" {
				return current, false, nil
			}
			return completeSchedule(current, now), true, nil
		}); err != nil {
			s.logf("schedule %s: failed to complete orphaned heartbeat: %v", sched.ID, err)
		}
	}
}

func matchesScheduledInstant(timestamp string, instant time.Time) bool {
	parsed, err := parseTime(timestamp)
	return err == nil && parsed.Equal(instant)
}

func hasUnresolvedScheduledSlot(runs []Run, due time.Time) bool {
	for _, run := range runs {
		if run.Status == "running" && matchesScheduledInstant(run.ScheduledFor, due) {
			return true
		}
	}
	return false
}

func canClaimScheduledSlot(sched StoredSchedule, scheduledFor string, now time.Time) bool {
	if sched.Status != "active" || sched.NextRunAt == nil || shouldComplete(sched, now) || !hasRunCapacity(sched) {
		return false
	}
	due, err := parseTime(scheduledFor)
	if err != nil || due.After(now) || !matchesScheduledInstant(*sched.NextRunAt, due) {
		return false
	}
	// A durable claim may outlive a failed terminal write. Recovery settles its
	// uncertain outcome; another tick cannot dispatch that same slot.
	return !hasUnresolvedScheduledSlot(sched.Runs, due)
}

func scheduledSuccessor(sched StoredSchedule, scheduledFor string, now time.Time) (*string, error) {
	// A final scheduled run does not need a successor.
	if sched.MaxRuns != nil && len(sched.Runs)+1 >= *sched.MaxRuns {
		return nil, nil
	}
	due, err := parseTime(scheduledFor)
	if err != nil {
		return nil, err
	}
	next, err := nextRunAfter(sched.Cadence, due, now)
	if err != nil {
		return nil, err
	}
	return stringPtr(isoTime(next)), nil
}

// runSchedule records a running run, executes it and records the outcome. The caller has already
// marked the schedule running.
func (s *Service) runSchedule(ctx context.Context, sched StoredSchedule, now time.Time, manual bool) {
	runID := newUUID()
	scheduledFor := isoTime(now)
	if !manual && sched.NextRunAt != nil {
		scheduledFor = *sched.NextRunAt
	}
	started := isoTime(now)
	running := Run{
		ID:           runID,
		ScheduledFor: scheduledFor,
		StartedAt:    started,
		Status:       "running",
	}
	claimed := false
	var successorErr error
	withRun, err := s.update(sched.ID, func(current StoredSchedule) (StoredSchedule, bool, error) {
		if !manual {
			if !canClaimScheduledSlot(current, scheduledFor, now) {
				return current, false, nil
			}
			current.NextRunAt, successorErr = scheduledSuccessor(current, scheduledFor, now)
			if successorErr != nil {
				return pauseSchedule(current, now), true, nil
			}
		}
		// Persist the successor and the running receipt together. A failed
		// terminal write cannot make the old slot due a second time.
		claimed = true
		if config := current.Target.Config; current.Target.Type == "new-agent" && config != nil {
			running.WorkspacePolicy = &store.RunWorkspacePolicy{
				Isolation: config.Isolation, ArchiveOnFinish: config.ArchiveOnFinish,
			}
		}
		current.Runs = append(append([]Run(nil), current.Runs...), running)
		current.UpdatedAt = started
		return current, true, nil
	})
	if err != nil {
		s.logf("schedule %s: failed to persist run admission: %v", sched.ID, err)
		return
	}
	if successorErr != nil {
		s.logf("schedule %s: paused before dispatch after successor calculation failed: %v", sched.ID, successorErr)
	}
	if withRun == nil || !claimed {
		return
	}

	handle := RunHandle{ID: runID, record: func(workspaceID string, agentID *string) error {
		return s.recordRunWorkspace(sched.ID, runID, workspaceID, agentID, manual)
	}}
	var result ExecutionResult
	var execErr error
	if s.hooks.Execute == nil {
		execErr = errors.New("schedule runner is not configured")
	} else {
		result, execErr = s.hooks.Execute(ctx, *withRun, handle)
	}

	if execErr == nil {
		s.finishRun(sched.ID, runID, "succeeded", result, nil, false, manual)
		return
	}
	var gone TargetGoneError
	message := execErr.Error()
	s.finishRun(sched.ID, runID, "failed", ExecutionResult{CleanupError: result.CleanupError}, &message, errors.As(execErr, &gone), manual)
}

func (s *Service) recordRunWorkspace(scheduleID, runID, workspaceID string, agentID *string, manual bool) error {
	saved, err := s.update(scheduleID, func(current StoredSchedule) (StoredSchedule, bool, error) {
		index := slices.IndexFunc(current.Runs, func(run Run) bool { return run.ID == runID && run.Status == "running" })
		if index < 0 {
			return current, false, errors.New("schedule run is no longer active")
		}
		// For an existing Agent this write is the dispatch decision. Deletion,
		// a pause or expiry while loading must win before a provider sees the prompt.
		if current.Target.Type == "agent" {
			if current.Status == "completed" || (!manual && current.Status != "active") ||
				agentID == nil || current.Target.AgentID != *agentID || current.Runs[index].AgentID != nil {
				return current, false, errors.New("heartbeat is no longer available for dispatch")
			}
			if current.ExpiresAt != nil {
				expires, err := parseTime(*current.ExpiresAt)
				if err != nil || !expires.After(s.now()) {
					return current, false, TargetGoneError{Reason: "Heartbeat expired before dispatch"}
				}
			}
		}
		current.Runs[index].WorkspaceID = &workspaceID
		current.Runs[index].AgentID = agentID
		current.UpdatedAt = isoTime(s.now())
		return current, true, nil
	})
	if err == nil && saved == nil {
		return notFound(scheduleID)
	}
	return err
}

func (s *Service) finishRun(scheduleID, runID, status string, result ExecutionResult, runErr *string, targetGone, manual bool) {
	var advanceErr error
	_, err := s.update(scheduleID, func(current StoredSchedule) (StoredSchedule, bool, error) {
		now := s.now()
		ended := isoTime(now)
		index := slices.IndexFunc(current.Runs, func(run Run) bool { return run.ID == runID })
		if index < 0 {
			return current, false, nil
		}
		runs := append([]Run(nil), current.Runs...)
		runs[index].Status = status
		runs[index].WorkspacePolicy = nil
		runs[index].EndedAt = &ended
		if result.AgentID != nil {
			runs[index].AgentID = result.AgentID
		}
		runs[index].Output = result.Output
		// Only expose workspace diagnostics on a receipt with a durable scope binding.
		if runs[index].WorkspaceID != nil {
			runs[index].CleanupError = result.CleanupError
		}
		runs[index].Error = runErr
		from, err := parseTime(runs[index].ScheduledFor)
		if err != nil {
			from = now
		}
		preservePendingSlot := false
		if current.NextRunAt != nil {
			if pending, err := parseTime(*current.NextRunAt); err == nil {
				preservePendingSlot = !pending.Equal(from) && pending.After(now)
				from = pending
			}
		}
		current.Runs = runs
		current.LastRunAt = &ended
		current.UpdatedAt = ended

		switch {
		case targetGone:
			// The target is permanently gone; retrying only burns the schedule down to its expiry,
			// so complete it now whether the run was manual or scheduled.
			current = completeSchedule(current, now)
		case current.Status == "completed":
			// Completed while running (the target agent was archived mid-run): keep the outcome and
			// leave the schedule ended.
		case manual:
			// A manual run moves neither the cadence nor completion.
		case shouldComplete(current, now):
			current = completeSchedule(current, now)
		case current.Status == "paused" || !hasRunCapacity(current):
			current.NextRunAt = nil
		case preservePendingSlot:
			// Admission, a cadence edit, or resume already chose this future slot.
		default:
			current, advanceErr = advanceSchedule(current, from, now)
		}
		return current, true, nil
	})
	if err != nil {
		s.logf("schedule %s: failed to record run outcome: %v", scheduleID, err)
	} else if advanceErr != nil {
		s.logf("schedule %s: paused after successor calculation failed: %v", scheduleID, advanceErr)
	}
}
