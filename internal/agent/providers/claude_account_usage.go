package providers

import (
	"math"
	"time"
)

// AccountUsage exposes only quota actually published by this Claude process.
func (s *ClaudeSession) AccountUsage() AccountUsage {
	s.mu.Lock()
	defer s.mu.Unlock()
	report := AccountUsage{Provider: "claude", DisplayName: "Claude", Status: "unavailable", Windows: []AccountUsageWindow{}}
	if s.lastAccountUsage == nil {
		return report
	}
	good := *s.lastAccountUsage
	if s.status == "closed" || s.accountUsageInvalid {
		report.LastSuccessful = &good
		return report
	}
	return good
}

func (s *ClaudeSession) observeClaudeAccountUsageLocked(raw any) {
	info, ok := raw.(map[string]any)
	if !ok {
		s.accountUsageInvalid = true
		return
	}
	unified, _ := info["unifiedWindows"].(map[string]any)
	kind, _ := info["rateLimitType"].(string)
	observed := make(map[string]AccountUsageWindow)
	for _, spec := range []struct {
		native, id, label, short string
		seconds                  float64
	}{
		{"five_hour", "five_hour", "Session", "5h", 18000},
		{"seven_day", "weekly", "Weekly", "wk", 604800},
	} {
		window, _ := unified[spec.native].(map[string]any)
		used := codexUsageNumber(window["utilization"])
		reset := codexUsageReset(window["resetsAt"])
		if used == nil && kind == spec.native {
			used = codexUsageNumber(info["utilization"])
			reset = codexUsageReset(info["resetsAt"])
		}
		if used == nil || *used < 0 || *used > math.MaxFloat64/10000 {
			continue
		}
		percent := math.Round(*used*10000) / 100
		observed[spec.id] = AccountUsageWindow{ID: spec.id, Label: spec.label, ShortLabel: spec.short, UsedPct: &percent, ResetsAt: reset, DurationSeconds: &spec.seconds}
	}
	if len(observed) == 0 {
		s.accountUsageInvalid = true
		return
	}
	report := AccountUsage{Provider: "claude", DisplayName: "Claude", Status: "available", Windows: []AccountUsageWindow{}}
	if s.lastAccountUsage != nil {
		for _, window := range s.lastAccountUsage.Windows {
			if _, replaced := observed[window.ID]; !replaced {
				observed[window.ID] = window
			}
		}
	}
	for _, id := range []string{"five_hour", "weekly"} {
		if window, ok := observed[id]; ok {
			report.Windows = append(report.Windows, window)
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	report.FetchedAt = &now
	s.lastAccountUsage = &report
	s.accountUsageInvalid = false
}
