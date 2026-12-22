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
	return mcpMapStringAny(value)
}

func (r *mcpServerRuntime) mcpCreateSchedule(ctx context.Context, permissions []string, input map[string]any) (map[string]any, error) {
	prompt := strings.TrimSpace(mcpStringField(input, "prompt"))
	if prompt == "" {
		return nil, errors.New("prompt is required")
	}
	cron := strings.TrimSpace(mcpStringField(input, "cron"))
	if cron == "" {
		return nil, errors.New("cron is required")
	}
	providerInput := strings.TrimSpace(mcpStringField(input, "provider"))
	provider, model, err := mcpParseProviderModel(providerInput)
	if err != nil {
		return nil, err
	}
	cadence := map[string]any{"type": "cron", "expression": cron}
	if raw, present := input["timezone"]; present {
		timezone, ok := raw.(string)
		if !ok {
			return nil, errors.New("timezone must be a string")
		}
		timezone = strings.TrimSpace(timezone)
		if timezone == "" {
			return nil, errors.New("timezone must not be empty")
		}
		cadence["timezone"] = timezone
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
	config := map[string]any{
		"provider": provider,
		"cwd":      cwd,
	}
	if model != "" {
		config["model"] = model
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
		config["isolation"] = value
	}
	if raw, present := input["archiveOnFinish"]; present {
		value, ok := raw.(bool)
		if !ok {
			return nil, errors.New("archiveOnFinish must be a boolean")
		}
		config["archiveOnFinish"] = value
	}
	request := map[string]any{
		"prompt":  prompt,
		"cadence": cadence,
		"target":  map[string]any{"type": "new-agent", "config": config},
	}
	if raw, present := input["name"]; present {
		value, ok := raw.(string)
		if !ok {
			return nil, errors.New("name must be a string")
		}
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			request["name"] = trimmed
		}
	}
	if value, ok := mcpIntField(input, "maxRuns"); ok {
		if value <= 0 {
			return nil, errors.New("maxRuns must be a positive integer")
		}
		request["maxRuns"] = value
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
		request["expiresAt"] = mcpScheduleExpiry(duration)
	}
	payload, err := r.invokeRPC(ctx, permissions, "schedule/create", request, nil)
	if err != nil {
		return nil, err
	}
	schedule := mcpScheduleMap(payload["schedule"])
	if schedule == nil {
		return nil, errors.New("Schedule was not created")
	}
	return schedule, nil
}

func (r *mcpServerRuntime) mcpListSchedules(ctx context.Context, permissions []string) (map[string]any, error) {
	payload, err := r.invokeRPC(ctx, permissions, "schedule/list", nil, nil)
	if err != nil {
		return nil, err
	}
	schedules := make([]any, 0)
	if raw, ok := payload["schedules"].([]any); ok {
		for _, item := range raw {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			target, _ := entry["target"].(map[string]any)
			if targetType, _ := target["type"].(string); targetType != "" && targetType != "new-agent" {
				continue
			}
			schedules = append(schedules, entry)
		}
	}
	return map[string]any{"schedules": schedules}, nil
}

func (r *mcpServerRuntime) mcpRequireNewAgentSchedule(id string) error {
	sched, err := r.s.schedules.Inspect(id)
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
	payload, err := r.invokeRPC(ctx, permissions, operation, map[string]any{"scheduleId": id}, nil)
	if err != nil {
		return nil, err
	}
	switch operation {
	case "schedule/inspect", "schedule/run-once":
		schedule := mcpScheduleMap(payload["schedule"])
		if schedule == nil {
			return nil, errors.New("Schedule was not found")
		}
		if runs, ok := schedule["runs"].([]any); !ok || runs == nil {
			schedule["runs"] = []any{}
		}
		return schedule, nil
	case "schedule/logs":
		runs, ok := payload["runs"].([]any)
		if !ok || runs == nil {
			runs = []any{}
		}
		return map[string]any{"runs": runs}, nil
	default:
		return map[string]any{"success": true}, nil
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
	request := map[string]any{"scheduleId": id}
	if rawEvery != "" {
		duration, parseErr := mcpParseDurationString(rawEvery)
		if parseErr != nil {
			return nil, parseErr
		}
		expression := mcpEveryMsToFiveFieldCron(duration.Milliseconds())
		if expression == "" {
			return nil, fmt.Errorf("%s cannot be represented faithfully by five-field cron", rawEvery)
		}
		request["cadence"] = map[string]any{"type": "cron", "expression": expression}
	} else if rawCron != "" {
		cadence := map[string]any{"type": "cron", "expression": rawCron}
		if timezoneValue != "" {
			cadence["timezone"] = timezoneValue
		}
		request["cadence"] = cadence
	}
	if raw, present := input["name"]; present {
		if raw == nil {
			request["name"] = nil
		} else if value, ok := raw.(string); ok {
			request["name"] = value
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
		request["prompt"] = trimmed
	}
	if raw, present := input["maxRuns"]; present {
		if raw == nil {
			request["maxRuns"] = nil
		} else if value, ok := mcpIntField(input, "maxRuns"); ok {
			if value <= 0 {
				return nil, errors.New("maxRuns must be a positive integer")
			}
			request["maxRuns"] = value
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
		request["expiresAt"] = mcpScheduleExpiry(duration)
	} else if clear, _ := input["clearExpires"].(bool); clear {
		request["expiresAt"] = nil
	} else if _, present := input["expiresIn"]; present {
		if clear, _ := input["clearExpires"].(bool); clear {
			return nil, errors.New("Specify at most one of expiresIn or clearExpires")
		}
	}
	newAgentConfig := map[string]any{}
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
				newAgentConfig["model"] = modelText
			} else {
				newAgentConfig["model"] = modelFromProvider
			}
			newAgentConfig["provider"] = provider
		} else {
			newAgentConfig["provider"] = providerValue
			if hasModel {
				if modelRaw == nil {
					newAgentConfig["model"] = nil
				} else if modelText, ok := modelRaw.(string); ok {
					modelText = strings.TrimSpace(modelText)
					if modelText == "" {
						return nil, errors.New("model cannot be empty")
					}
					newAgentConfig["model"] = modelText
				} else {
					return nil, errors.New("model must be a string or null")
				}
			}
		}
	} else if hasModel {
		if modelRaw == nil {
			newAgentConfig["model"] = nil
		} else if modelText, ok := modelRaw.(string); ok {
			modelText = strings.TrimSpace(modelText)
			if modelText == "" {
				return nil, errors.New("model cannot be empty")
			}
			newAgentConfig["model"] = modelText
		} else {
			return nil, errors.New("model must be a string or null")
		}
	}
	if raw, present := input["mode"]; present {
		if raw == nil {
			newAgentConfig["modeId"] = nil
		} else if modeText, ok := raw.(string); ok {
			modeText = strings.TrimSpace(modeText)
			if modeText == "" {
				return nil, errors.New("mode cannot be empty")
			}
			newAgentConfig["modeId"] = modeText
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
		newAgentConfig["cwd"] = expandUserPath(cwdText)
	}
	if raw, present := input["archiveOnFinish"]; present {
		value, ok := raw.(bool)
		if !ok {
			return nil, errors.New("archiveOnFinish must be a boolean")
		}
		newAgentConfig["archiveOnFinish"] = value
	}
	if len(newAgentConfig) > 0 {
		request["newAgentConfig"] = newAgentConfig
	}
	if err := r.mcpRequireNewAgentSchedule(id); err != nil {
		return nil, err
	}
	payload, err := r.invokeRPC(ctx, permissions, "schedule/update", request, nil)
	if err != nil {
		return nil, err
	}
	schedule := mcpScheduleMap(payload["schedule"])
	if schedule == nil {
		return nil, errors.New("Schedule was not found")
	}
	if runs, ok := schedule["runs"].([]any); !ok || runs == nil {
		schedule["runs"] = []any{}
	}
	return schedule, nil
}
