package providers

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// AccountUsage reads only observations from this app-server process. It does not query an
// account endpoint or join sessions: Codex does not attach an account identity to these snapshots.
func (s *CodexSession) AccountUsage() AccountUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := AccountUsage{Provider: "codex", DisplayName: "Codex", Status: "unavailable", Windows: []AccountUsageWindow{}}
	if s.lastAccountUsage == nil {
		return report
	}
	good := *s.lastAccountUsage
	if s.closed || s.accountUsageInvalid {
		report.LastSuccessful = &good
		return report
	}
	return good
}

func codexUsageNumber(raw any) *float64 {
	value, ok := raw.(float64)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func codexUsageReset(raw any) *string {
	seconds := codexUsageNumber(raw)
	// Keep conversion in the RFC3339 year range, including the Unix epoch.
	if seconds == nil || *seconds < 0 || *seconds > 253402300799 {
		return nil
	}
	value := time.Unix(int64(*seconds), 0).UTC().Format(time.RFC3339)
	return &value
}

func codexAccountUsage(raw any) *AccountUsage {
	data, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	report := &AccountUsage{Provider: "codex", DisplayName: "Codex", Status: "available", Windows: []AccountUsageWindow{}}
	if plan, _ := data["planType"].(string); strings.TrimSpace(plan) != "" {
		plan = strings.TrimSpace(plan)
		report.PlanLabel = &plan
	}
	limitID, _ := data["limitId"].(string)
	limitName, _ := data["limitName"].(string)
	prefix, labelPrefix := "", ""
	if limitID = strings.TrimSpace(limitID); limitID != "" && limitID != "codex" {
		prefix = "limit:" + limitID + ":"
		if strings.TrimSpace(limitName) == "" {
			limitName = limitID
		}
		labelPrefix = limitName + " · "
	}
	for _, slot := range []struct{ id, label string }{{"primary", "Primary limit"}, {"secondary", "Secondary limit"}} {
		window, _ := data[slot.id].(map[string]any)
		used := codexUsageNumber(window["usedPercent"])
		if used == nil {
			continue
		}
		row := AccountUsageWindow{ID: prefix + slot.id, Label: labelPrefix + slot.label, UsedPct: used, ResetsAt: codexUsageReset(window["resetsAt"])}
		if duration := codexUsageNumber(window["windowDurationMins"]); duration != nil && *duration > 0 && *duration <= math.MaxFloat64/60 {
			seconds := *duration * 60
			row.DurationSeconds = &seconds
		}
		report.Windows = append(report.Windows, row)
	}
	individual, _ := data["individualLimit"].(map[string]any)
	used, remaining := codexUsageNumber(individual["usedPercent"]), codexUsageNumber(individual["remainingPercent"])
	if used == nil && remaining != nil {
		value := math.Max(0, math.Min(100, 100-*remaining))
		used = &value
	}
	if used != nil {
		report.Windows = append(report.Windows, AccountUsageWindow{ID: prefix + "individual_limit", Label: labelPrefix + "Individual spend limit", UsedPct: used, RemainingPct: remaining, ResetsAt: codexUsageReset(individual["resetsAt"])})
	}
	credits, _ := data["credits"].(map[string]any)
	balance := codexUsageNumber(credits["balance"])
	if text, ok := credits["balance"].(string); ok {
		if value, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil {
			balance = codexUsageNumber(value)
		}
	}
	if balance != nil {
		report.Details = []AccountUsageDetail{{ID: "credits", Label: "Credits", Value: strconv.FormatFloat(*balance, 'f', -1, 64)}}
	}
	if len(report.Windows) == 0 && len(report.Details) == 0 {
		return nil
	}
	observed := time.Now().UTC().Format(time.RFC3339Nano)
	report.FetchedAt = &observed
	return report
}
