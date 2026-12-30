package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/schedule"
)

var mcpDurationPartPattern = regexp.MustCompile(`(\d+)([smh])`)

func mcpParseDurationString(input string) (time.Duration, error) {
	trimmed := strings.TrimSpace(input)
	if trimmed == "" {
		return 0, fmt.Errorf("Invalid duration format: %s. Use formats like: 5m, 30s, 1h, 2h30m", input)
	}
	if digitsOnly, _ := regexp.MatchString(`^\d+$`, trimmed); digitsOnly {
		seconds, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("Invalid duration format: %s. Use formats like: 5m, 30s, 1h, 2h30m", input)
		}
		return time.Duration(seconds) * time.Second, nil
	}
	if !regexp.MustCompile(`^(\d+[smh])+$`).MatchString(trimmed) {
		return 0, fmt.Errorf("Invalid duration format: %s. Use formats like: 5m, 30s, 1h, 2h30m", input)
	}
	matches := mcpDurationPartPattern.FindAllStringSubmatch(trimmed, -1)
	var total time.Duration
	for _, match := range matches {
		value, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("Invalid duration format: %s. Use formats like: 5m, 30s, 1h, 2h30m", input)
		}
		switch match[2] {
		case "s":
			total += time.Duration(value) * time.Second
		case "m":
			total += time.Duration(value) * time.Minute
		case "h":
			total += time.Duration(value) * time.Hour
		}
	}
	return total, nil
}

func mcpEveryMsToFiveFieldCron(ms int64) string {
	if ms <= 0 || ms%60_000 != 0 {
		return ""
	}
	minutes := ms / 60_000
	if minutes < 60 && 60%minutes == 0 {
		return fmt.Sprintf("*/%d * * * *", minutes)
	}
	if minutes == 60 {
		return "0 * * * *"
	}
	if minutes%60 != 0 {
		return ""
	}
	hours := minutes / 60
	if hours < 24 && 24%hours == 0 {
		return fmt.Sprintf("0 */%d * * *", hours)
	}
	if hours == 24 {
		return "0 0 * * *"
	}
	return ""
}

func mcpScheduleExpiry(duration time.Duration) string {
	return time.Now().UTC().Add(duration).Format("2006-01-02T15:04:05.000Z")
}

func mcpScheduleMap(value any) map[string]any {
	out := mcpMapStringAny(value)
	delete(out, "revision") // Editor preconditions belong to the WebSocket contract.
	return out
}

func mcpScheduleFullOutput(stored *schedule.StoredSchedule) (map[string]any, error) {
	if stored == nil {
		return nil, errors.New("Schedule was not found")
	}
	out := mcpScheduleMap(stored)
	if out == nil {
		return nil, errors.New("Schedule was not found")
	}
	if runs, ok := out["runs"].([]any); !ok || runs == nil {
		out["runs"] = []any{}
	}
	return out, nil
}

func (r *mcpServerRuntime) mcpCreateSchedule(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	providerInput := strings.TrimSpace(mcpStringField(input, "provider"))
	provider, model, err := mcpParseProviderModel(providerInput)
	if err != nil {
		return nil, err
	}
	cwd := ""
	if raw, present := input["cwd"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("cwd must be a string")
		}
		cwd = strings.TrimSpace(value)
	}
	if cwd == "" {
		if wd, wdErr := os.Getwd(); wdErr == nil {
			cwd = wd
		}
	} else {
		cwd = expandUserPath(cwd)
	}
	if cwd == "" {
		return nil, errors.New("cwd is required")
	}
	config := &schedule.TargetConfig{
		Provider: provider,
		Cwd:      cwd,
		Model:    model,
	}
	if raw, present := input["isolation"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("isolation must be a string")
		}
		value = strings.TrimSpace(value)
		if value != "local" && value != "worktree" {
			return nil, fmt.Errorf("Invalid isolation: %q", value)
		}
		config.Isolation = value
	}
	if raw, present := input["archiveOnFinish"]; present {
		value, ok := raw.(bool)
		if !ok {
			return nil, errors.New("archiveOnFinish must be a boolean")
		}
		config.ArchiveOnFinish = &value
	}
	return r.saveMCPSchedule(input, schedule.Target{Type: "new-agent", Config: config})
}

func (r *mcpServerRuntime) saveMCPSchedule(input map[string]any, target schedule.Target) (map[string]any, error) {
	prompt := strings.TrimSpace(mcpStringField(input, "prompt"))
	if prompt == "" {
		return nil, errors.New("prompt is required")
	}
	cron := strings.TrimSpace(mcpStringField(input, "cron"))
	if cron == "" {
		return nil, errors.New("cron is required")
	}
	cadence := schedule.Cadence{Type: "cron", Expression: cron}
	if raw, present := input["timezone"]; present {
		timezone, ok := raw.(string)
		if !ok {
			return nil, errors.New("timezone must be a string")
		}
		timezone = strings.TrimSpace(timezone)
		if timezone == "" {
			return nil, errors.New("timezone must not be empty")
		}
		cadence.Timezone = timezone
	}
	create := schedule.CreateInput{Prompt: prompt, Cadence: cadence, Target: target}
	if raw, present := input["name"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("name must be a string")
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			create.Name = &trimmed
		}
	}
	if value, ok := mcpIntField(input, "maxRuns"); ok {
		if value <= 0 {
			return nil, errors.New("maxRuns must be a positive integer")
		}
		create.MaxRuns = &value
	}
	if raw, present := input["expiresIn"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("expiresIn must be a string")
		}
		duration, parseErr := mcpParseDurationString(value)
		if parseErr != nil {
			return nil, parseErr
		}
		expiresAt := mcpScheduleExpiry(duration)
		create.ExpiresAt = &expiresAt
	}
	created, err := r.s.commands().createOrReplaceSchedule(create)
	if err != nil {
		return nil, err
	}
	if created == nil {
		return nil, errors.New("Schedule was not created")
	}
	summary := mcpScheduleMap(created.ToSummary())
	if summary == nil {
		return nil, errors.New("Schedule was not created")
	}
	return summary, nil
}

func (r *mcpServerRuntime) mcpListSchedules(ctx context.Context, permissions []string) (map[string]any, error) {
	list, err := r.s.queries().listSchedules(nil)
	if err != nil {
		return nil, err
	}
	schedules := make([]any, 0, len(list))
	for _, item := range list {
		if item.Target.Type != "" && item.Target.Type != "new-agent" {
			continue
		}
		schedules = append(schedules, mcpScheduleMap(item))
	}
	return map[string]any{"schedules": schedules}, nil
}

func (r *mcpServerRuntime) mcpRequireNewAgentSchedule(id string) error {
	sched, err := r.s.queries().inspectSchedule(id)
	if err != nil {
		return err
	}
	if sched.Target.Type != "new-agent" {
		return fmt.Errorf("Schedule %s is not a new-agent schedule", id)
	}
	return nil
}

func (r *mcpServerRuntime) mcpScheduleOperation(ctx context.Context, permissions []string, operation string, input map[string]any) (map[string]any, error) {
	id := strings.TrimSpace(mcpStringField(input, "id"))
	if id == "" {
		return nil, errors.New("id is required")
	}
	if err := r.mcpRequireNewAgentSchedule(id); err != nil {
		return nil, err
	}
	switch operation {
	case "schedule.inspect.request":
		sched, err := r.s.queries().inspectSchedule(id)
		if err != nil {
			return nil, err
		}
		return mcpScheduleFullOutput(sched)
	case "schedule.run_once.request":
		sched, err := r.s.commands().runScheduleOnce(ctx, id)
		if err != nil {
			return nil, err
		}
		return mcpScheduleFullOutput(sched)
	case "schedule.logs.request":
		runs, err := r.s.queries().scheduleLogs(id)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(runs))
		for _, run := range runs {
			out = append(out, mcpScheduleMap(run))
		}
		return map[string]any{"runs": out}, nil
	case "schedule.pause.request":
		if _, err := r.s.commands().pauseSchedule(id); err != nil {
			return nil, err
		}
		return map[string]any{"success": true}, nil
	case "schedule.resume.request":
		if _, err := r.s.commands().resumeSchedule(id); err != nil {
			return nil, err
		}
		return map[string]any{"success": true}, nil
	case "schedule.delete.request":
		if err := r.s.commands().deleteSchedule(id); err != nil {
			return nil, err
		}
		return map[string]any{"success": true}, nil
	default:
		return nil, fmt.Errorf("Unsupported schedule operation %q", operation)
	}
}

func (r *mcpServerRuntime) mcpUpdateSchedule(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	id := strings.TrimSpace(mcpStringField(input, "id"))
	if id == "" {
		return nil, errors.New("id is required")
	}
	rawCron := ""
	if raw, present := input["cron"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("cron must be a string")
		}
		rawCron = strings.TrimSpace(value)
	}
	rawEvery := ""
	if raw, present := input["every"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("every must be a string")
		}
		rawEvery = strings.TrimSpace(value)
	}
	if rawEvery != "" && rawCron != "" {
		return nil, errors.New("Specify at most one of every or cron")
	}
	timezoneValue := ""
	if raw, present := input["timezone"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("timezone must be a string")
		}
		timezoneValue = strings.TrimSpace(value)
		if timezoneValue == "" {
			return nil, errors.New("timezone must not be empty")
		}
		if rawCron == "" {
			return nil, errors.New("timezone can only be used with cron")
		}
	}
	update := schedule.UpdateInput{ID: id}
	if rawEvery != "" {
		duration, parseErr := mcpParseDurationString(rawEvery)
		if parseErr != nil {
			return nil, parseErr
		}
		expression := mcpEveryMsToFiveFieldCron(duration.Milliseconds())
		if expression == "" {
			return nil, fmt.Errorf("%s cannot be represented faithfully by five-field cron", rawEvery)
		}
		update.Cadence = &schedule.Cadence{Type: "cron", Expression: expression}
	} else if rawCron != "" {
		cadence := schedule.Cadence{Type: "cron", Expression: rawCron}
		if timezoneValue != "" {
			cadence.Timezone = timezoneValue
		}
		update.Cadence = &cadence
	}
	if raw, present := input["name"]; present {
		if raw == nil {
			update.Name = schedule.Present[string](nil)
		} else if value, ok := raw.(string); ok {
			update.Name = schedule.Present(&value)
		} else {
			return nil, errors.New("name must be a string or null")
		}
	}
	if raw, present := input["prompt"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("prompt must be a string")
		}
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return nil, errors.New("prompt is required")
		}
		update.Prompt = &trimmed
	}
	if raw, present := input["maxRuns"]; present {
		if raw == nil {
			update.MaxRuns = schedule.Present[int](nil)
		} else if value, ok := mcpIntField(input, "maxRuns"); ok {
			if value <= 0 {
				return nil, errors.New("maxRuns must be a positive integer")
			}
			update.MaxRuns = schedule.Present(&value)
		} else {
			return nil, errors.New("maxRuns must be a positive integer or null")
		}
	}
	if raw, present := input["expiresIn"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("expiresIn must be a string")
		}
		duration, parseErr := mcpParseDurationString(value)
		if parseErr != nil {
			return nil, parseErr
		}
		if clear, _ := input["clearExpires"].(bool); clear {
			return nil, errors.New("Specify at most one of expiresIn or clearExpires")
		}
		expiresAt := mcpScheduleExpiry(duration)
		update.ExpiresAt = schedule.Present(&expiresAt)
	} else if clear, _ := input["clearExpires"].(bool); clear {
		update.ExpiresAt = schedule.Present[string](nil)
	}
	patch := &schedule.NewAgentConfigPatch{}
	hasNewAgentConfig := false
	providerRaw, hasProvider := input["provider"]
	modelRaw, hasModel := input["model"]
	if hasProvider {
		providerValue, ok := providerRaw.(string)
		if !ok {
			return nil, errors.New("provider must be a string")
		}
		providerValue = strings.TrimSpace(providerValue)
		if providerValue == "" {
			return nil, errors.New("provider cannot be empty")
		}
		hasNewAgentConfig = true
		if strings.Contains(providerValue, "/") {
			provider, modelFromProvider, parseErr := mcpParseProviderModel(providerValue)
			if parseErr != nil {
				return nil, parseErr
			}
			if hasModel {
				if modelRaw == nil {
					return nil, errors.New("provider specifies a model but model is null")
				}
				modelText, ok := modelRaw.(string)
				if !ok {
					return nil, errors.New("model must be a string or null")
				}
				modelText = strings.TrimSpace(modelText)
				if modelText == "" {
					return nil, errors.New("model cannot be empty")
				}
				if modelText != modelFromProvider {
					return nil, errors.New("Conflicting model values provided")
				}
				patch.Model = schedule.Present(&modelText)
			} else {
				patch.Model = schedule.Present(&modelFromProvider)
			}
			patch.Provider = &provider
		} else {
			patch.Provider = &providerValue
			if hasModel {
				if modelRaw == nil {
					patch.Model = schedule.Present[string](nil)
				} else if modelText, ok := modelRaw.(string); ok {
					modelText = strings.TrimSpace(modelText)
					if modelText == "" {
						return nil, errors.New("model cannot be empty")
					}
					patch.Model = schedule.Present(&modelText)
				} else {
					return nil, errors.New("model must be a string or null")
				}
			}
		}
	} else if hasModel {
		hasNewAgentConfig = true
		if modelRaw == nil {
			patch.Model = schedule.Present[string](nil)
		} else if modelText, ok := modelRaw.(string); ok {
			modelText = strings.TrimSpace(modelText)
			if modelText == "" {
				return nil, errors.New("model cannot be empty")
			}
			patch.Model = schedule.Present(&modelText)
		} else {
			return nil, errors.New("model must be a string or null")
		}
	}
	if raw, present := input["mode"]; present {
		hasNewAgentConfig = true
		if raw == nil {
			patch.ModeID = schedule.Present[string](nil)
		} else if modeText, ok := raw.(string); ok {
			modeText = strings.TrimSpace(modeText)
			if modeText == "" {
				return nil, errors.New("mode cannot be empty")
			}
			patch.ModeID = schedule.Present(&modeText)
		} else {
			return nil, errors.New("mode must be a string or null")
		}
	}
	if raw, present := input["cwd"]; present {
		cwdText, ok := raw.(string)
		if !ok {
			return nil, errors.New("cwd must be a string")
		}
		cwdText = strings.TrimSpace(cwdText)
		if cwdText == "" {
			return nil, errors.New("cwd cannot be empty")
		}
		cwdText = expandUserPath(cwdText)
		patch.Cwd = &cwdText
		hasNewAgentConfig = true
	}
	if raw, present := input["archiveOnFinish"]; present {
		value, ok := raw.(bool)
		if !ok {
			return nil, errors.New("archiveOnFinish must be a boolean")
		}
		patch.ArchiveOnFinish = &value
		hasNewAgentConfig = true
	}
	if hasNewAgentConfig {
		update.NewAgentConfig = patch
	}
	if err := r.mcpRequireNewAgentSchedule(id); err != nil {
		return nil, err
	}
	updated, err := r.s.commands().updateSchedule(update)
	if err != nil {
		return nil, err
	}
	return mcpScheduleFullOutput(updated)
}
