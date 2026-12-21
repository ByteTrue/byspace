package providers

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/proc"
)

// Antigravity quota is manual-only: each /usage invocation refreshes Google's quota.
func fetchAntigravityAccountUsage(ctx context.Context, cfg LaunchConfig) (AccountUsage, error) {
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return AccountUsage{}, err
	}
	args := append([]string(nil), argv[min(1, len(argv)):]...)
	if len(args) == 0 {
		args = append(args, spec.DefaultArgs...)
	}
	// The preset's session subcommand is terminal. Earlier "acp" tokens may
	// be literal wrapper/profile values; an adjacent bare flag may own the
	// final token as its value, so do not guess that it is a subcommand.
	acp := len(args) - 1
	if acp < 0 || args[acp] != "acp" || (acp > 0 && strings.HasPrefix(args[acp-1], "-") && args[acp-1] != "--" && !strings.Contains(args[acp-1], "=")) {
		return AccountUsage{}, errors.New("Antigravity launch does not contain an unambiguous terminal acp subcommand")
	}
	args = append(args[:acp], "-p", "/usage", "--output-format", "json")
	cmd := proc.CommandContext(ctx, command, args...)
	cmd.Dir, cmd.Env = cfg.Cwd, cfg.Env
	raw, runErr := cmd.Output()
	var response struct {
		Status   string `json:"status"`
		Error    string `json:"error"`
		Response string `json:"response"`
		Command  *struct {
			Name string `json:"name"`
			Data struct {
				Groups []struct {
					Name    string `json:"name"`
					Buckets []struct {
						ID        string   `json:"id"`
						Name      string   `json:"name"`
						Window    string   `json:"window"`
						Remaining *float64 `json:"remaining_fraction"`
						Reset     string   `json:"reset_time"`
						Disabled  bool     `json:"disabled"`
					} `json:"buckets"`
				} `json:"groups"`
			} `json:"data"`
		} `json:"command"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return AccountUsage{}, errors.New("Antigravity usage command failed or returned invalid JSON")
	}
	report := AccountUsage{Provider: "antigravity", DisplayName: "Antigravity", Status: "available", Windows: []AccountUsageWindow{}}
	if response.Status != "SUCCESS" {
		message := strings.TrimSpace(response.Error + " " + response.Response)
		if strings.Contains(strings.ToLower(message), "api key") || strings.Contains(message, "GEMINI_API_KEY") {
			report.Status = "unavailable"
			reason := "Antigravity subscription quota requires Google sign-in; API key billing has no subscription quota."
			report.Error = &reason
			return report, nil
		}
		return AccountUsage{}, errors.New("Antigravity usage command failed; check Google sign-in and retry.")
	}
	if runErr != nil || response.Command == nil || response.Command.Name != "usage" {
		return AccountUsage{}, errors.New("Antigravity did not return usage data")
	}
	for _, group := range response.Command.Data.Groups {
		for _, bucket := range group.Buckets {
			if bucket.ID == "" {
				return AccountUsage{}, errors.New("Antigravity usage bucket has no ID")
			}
			if !bucket.Disabled && bucket.Remaining == nil {
				continue
			}
			window := AccountUsageWindow{ID: bucket.ID, Label: group.Name + " · " + bucket.Name}
			if bucket.Disabled {
				window.Label += " · Disabled"
			} else {
				remaining := *bucket.Remaining
				if math.IsNaN(remaining) || math.IsInf(remaining, 0) || remaining < 0 || remaining > 1 {
					return AccountUsage{}, errors.New("Antigravity returned an invalid remaining fraction")
				}
				used := math.Round((1-remaining)*10000) / 100
				window.UsedPct = &used
				if at, err := time.Parse(time.RFC3339, bucket.Reset); err == nil && at.Unix() > 0 {
					window.ResetsAt = &bucket.Reset
				}
			}
			switch strings.ToLower(bucket.Window) {
			case "weekly":
				duration := float64(7 * 86400)
				window.DurationSeconds = &duration
			case "5h":
				duration := float64(5 * 3600)
				window.DurationSeconds = &duration
			}
			report.Windows = append(report.Windows, window)
		}
	}
	if len(report.Windows) == 0 {
		report.Status = "unavailable"
		reason := "No usage quota reported by agy"
		report.Error = &reason
	}
	return report, nil
}
