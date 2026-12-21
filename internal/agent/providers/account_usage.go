package providers

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/msp"
	"github.com/ByteTrue/byspace/internal/proc"
)

// AccountUsageWindow is provider quota usage. It is deliberately separate from sdk.AgentUsage,
// which is the token and context accounting for one Agent session.
type AccountUsageWindow struct {
	ID              string   `json:"id"`
	Label           string   `json:"label"`
	ShortLabel      string   `json:"shortLabel,omitempty"`
	UsedPct         *float64 `json:"usedPct,omitempty"`
	RemainingPct    *float64 `json:"remainingPct,omitempty"`
	ResetsAt        *string  `json:"resetsAt,omitempty"`
	DurationSeconds *float64 `json:"durationSeconds,omitempty"`
}

// AccountUsageBalance keeps currency and credit amounts distinct from quota percentages.
type AccountUsageBalance struct {
	ID        string   `json:"id"`
	Label     string   `json:"label"`
	Unit      string   `json:"unit"`
	Used      *float64 `json:"used,omitempty"`
	Remaining *float64 `json:"remaining,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
}

type AccountUsageDetail struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type AccountUsage struct {
	// AgentID scopes native observations; provider ID alone is not an account identity.
	ID             string                `json:"id,omitempty"`
	SourceID       string                `json:"sourceId,omitempty"`
	HostID         string                `json:"hostId,omitempty"`
	AccountID      string                `json:"accountId,omitempty"`
	AccountLabel   string                `json:"accountLabel,omitempty"`
	Refresh        string                `json:"refresh,omitempty"`
	AgentID        string                `json:"agentId,omitempty"`
	Provider       string                `json:"providerId"`
	DisplayName    string                `json:"displayName"`
	Status         string                `json:"status"`
	PlanLabel      *string               `json:"planLabel"`
	SourceLabel    *string               `json:"sourceLabel,omitempty"`
	FetchedAt      *string               `json:"fetchedAt,omitempty"`
	Windows        []AccountUsageWindow  `json:"windows"`
	Balances       []AccountUsageBalance `json:"balances,omitempty"`
	Details        []AccountUsageDetail  `json:"details,omitempty"`
	Error          *string               `json:"error,omitempty"`
	LastSuccessful *AccountUsage         `json:"lastSuccessful,omitempty"`
}

// AccountUsageObserver is implemented by native sessions that publish account quota.
// Reading it must not launch a process or perform a network request.
type AccountUsageObserver interface {
	AccountUsage() AccountUsage
}

type ompUsageEnvelope struct {
	GeneratedAt float64          `json:"generatedAt"`
	Reports     []ompUsageReport `json:"reports"`
}
type ompUsageReport struct {
	Provider string `json:"provider"`
	Metadata struct {
		AccountID string `json:"accountId"`
		Email     string `json:"email"`
		OrgID     string `json:"orgId"`
		ProjectID string `json:"projectId"`
	} `json:"metadata"`
	Limits []ompUsageLimit `json:"limits"`
}
type ompUsageLimit struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Scope struct {
		Tier      string `json:"tier"`
		AccountID string `json:"accountId"`
		OrgID     string `json:"orgId"`
		ProjectID string `json:"projectId"`
	} `json:"scope"`
	Window struct {
		DurationMs float64 `json:"durationMs"`
		ResetsAt   float64 `json:"resetsAt"`
	} `json:"window"`
	Amount struct {
		UsedFraction      *float64 `json:"usedFraction"`
		RemainingFraction *float64 `json:"remainingFraction"`
	} `json:"amount"`
}

func usageTimestamp(ms float64) *string {
	if ms <= 0 {
		return nil
	}
	value := time.UnixMilli(int64(ms)).UTC().Format(time.RFC3339Nano)
	return &value
}

func parseOMPAccountUsage(raw []byte) (AccountUsage, error) {
	reports, err := parseOMPAccountUsageReports(raw)
	if err != nil {
		return AccountUsage{}, err
	}
	return reports[0], nil
}

func parseOMPAccountUsageReports(raw []byte) ([]AccountUsage, error) {
	var envelope ompUsageEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, errors.New("OMP returned invalid account usage")
	}
	if len(envelope.Reports) == 0 {
		return nil, errors.New("OMP returned no account usage")
	}
	reports := make([]AccountUsage, 0, len(envelope.Reports))
	for _, report := range envelope.Reports {
		if strings.TrimSpace(report.Provider) == "" {
			return nil, errors.New("OMP returned invalid account usage")
		}
		usage := AccountUsage{Provider: "omp", DisplayName: "Oh My Pi", Status: "available", Windows: []AccountUsageWindow{}}
		accountID, orgID, projectID := report.Metadata.AccountID, report.Metadata.OrgID, report.Metadata.ProjectID
		for _, limit := range report.Limits {
			if !validOMPUsageLimit(limit) {
				return nil, errors.New("OMP returned invalid account usage")
			}
			if accountID == "" {
				accountID = limit.Scope.AccountID
			}
			if orgID == "" {
				orgID = limit.Scope.OrgID
			}
			if projectID == "" {
				projectID = limit.Scope.ProjectID
			}
			if limit.Amount.UsedFraction == nil && limit.Amount.RemainingFraction == nil {
				continue
			}
			label := limit.Label
			if label == "" {
				label = limit.ID
			}
			window := AccountUsageWindow{ID: limit.ID, Label: label}
			if limit.Amount.UsedFraction != nil {
				value := *limit.Amount.UsedFraction * 100
				window.UsedPct = &value
			}
			if limit.Amount.RemainingFraction != nil {
				value := *limit.Amount.RemainingFraction * 100
				window.RemainingPct = &value
			}
			window.ResetsAt = usageTimestamp(limit.Window.ResetsAt)
			if limit.Window.DurationMs > 0 {
				value := limit.Window.DurationMs / 1000
				window.DurationSeconds = &value
			}
			usage.Windows = append(usage.Windows, window)
			if usage.PlanLabel == nil && limit.Scope.Tier != "" {
				tier := limit.Scope.Tier
				usage.PlanLabel = &tier
			}
		}
		identity := []any{report.Provider, accountID, orgID, projectID, report.Metadata.Email}
		if accountID != "" || report.Metadata.Email != "" {
			label := accountID
			if report.Metadata.Email != "" {
				label = report.Metadata.Email
			}
			usage.AccountLabel = report.Provider + " · " + label
			if orgID != "" {
				usage.AccountLabel += " · " + orgID
			}
			encoded, _ := json.Marshal(identity)
			usage.AccountID = fmt.Sprintf("%x", sha256.Sum256(encoded))
		}
		usage.FetchedAt = usageTimestamp(envelope.GeneratedAt)
		if len(usage.Windows) == 0 {
			usage.Status = "unavailable"
			reason := "OMP returned no quota windows"
			usage.Error = &reason
		}
		reports = append(reports, usage)
	}
	return reports, nil
}

func validOMPUsageLimit(limit ompUsageLimit) bool {
	if strings.TrimSpace(limit.ID) == "" || limit.Window.DurationMs < 0 {
		return false
	}
	for _, fraction := range []*float64{limit.Amount.UsedFraction, limit.Amount.RemainingFraction} {
		if fraction != nil && (*fraction < 0 || *fraction > 1) {
			return false
		}
	}
	return true
}

func fetchOMPAccountUsageReports(ctx context.Context, cfg LaunchConfig) ([]AccountUsage, error) {
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return nil, err
	}
	if AccountUsageFamily(cfg.Provider, cfg.ProviderConfig) != "omp" {
		return nil, fmt.Errorf("account usage is not supported for %q", spec.ID)
	}
	args := []string(nil)
	if len(argv) > 1 {
		args = append(args, argv[1:]...)
	}
	// The opt-in launch ends with the RPC session mode. Usage is a separate
	// CLI command; remove only that suffix, preserving wrapper/profile arguments.
	if n := len(args); n >= 2 && args[n-2] == "--mode" && (args[n-1] == "rpc" || args[n-1] == "rpc-ui") {
		args = args[:n-2]
	} else if n > 0 && (args[n-1] == "--mode=rpc" || args[n-1] == "--mode=rpc-ui") {
		args = args[:n-1]
	}
	args = append(args, "usage", "--json")
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, errors.New("OMP command is unavailable")
	}
	cmd := proc.CommandContext(ctx, command, args...)
	cmd.Dir = cfg.Cwd
	if cfg.Env != nil {
		cmd.Env = cfg.Env
	}
	output, err := cmd.Output()
	if err != nil {
		return nil, errors.New("OMP usage command failed; check the configured launch and sign-in, then retry.")
	}
	return parseOMPAccountUsageReports(output)
}

func fetchMuseAccountUsage(ctx context.Context, cfg LaunchConfig) (AccountUsage, error) {
	spec, command, argv, err := resolveProviderLaunch(cfg)
	if err != nil {
		return AccountUsage{}, err
	}
	if AccountUsageFamily(cfg.Provider, cfg.ProviderConfig) != "muse" {
		return AccountUsage{}, fmt.Errorf("account usage is not supported for %q", spec.ID)
	}
	museArgs := []string(nil)
	if len(argv) > 1 {
		museArgs = append(museArgs, argv[1:]...)
	}
	conn, err := msp.Start(msp.LaunchOptions{Command: command, Args: append(museArgs, "serve"), Cwd: cfg.Cwd, Env: cfg.Env})
	if err != nil {
		return AccountUsage{}, err
	}
	defer conn.Close()
	if err := conn.Initialize(ctx); err != nil {
		return AccountUsage{}, err
	}
	raw, err := conn.Request(ctx, "usage/read", map[string]any{})
	if err != nil {
		return AccountUsage{}, err
	}
	var response struct {
		Usage *struct {
			Tier         string  `json:"tier"`
			ObservedAtMs float64 `json:"observedAtMs"`
			Window       struct {
				UsedPercent        float64 `json:"usedPercent"`
				ResetsAtMs         float64 `json:"resetsAtMs"`
				WindowDurationMins float64 `json:"windowDurationMins"`
			} `json:"window"`
			Weekly struct {
				UsedPercent float64 `json:"usedPercent"`
				ResetsAtMs  float64 `json:"resetsAtMs"`
			} `json:"weekly"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return AccountUsage{}, fmt.Errorf("decode Muse usage: %w", err)
	}
	if response.Usage == nil {
		return AccountUsage{}, errors.New("Muse returned no account usage")
	}
	u := response.Usage
	usage := AccountUsage{Provider: "muse", DisplayName: "Muse Code", Status: "available", Windows: []AccountUsageWindow{}}
	if u.Tier != "" {
		usage.PlanLabel = &u.Tier
	}
	current := AccountUsageWindow{ID: "window", Label: "Current window"}
	current.UsedPct = &u.Window.UsedPercent
	current.ResetsAt = usageTimestamp(u.Window.ResetsAtMs)
	if u.Window.WindowDurationMins > 0 {
		seconds := u.Window.WindowDurationMins * 60
		current.DurationSeconds = &seconds
	}
	usage.Windows = append(usage.Windows, current)
	weekly := AccountUsageWindow{ID: "weekly", Label: "Weekly", ShortLabel: "wk", UsedPct: &u.Weekly.UsedPercent}
	weekly.ResetsAt = usageTimestamp(u.Weekly.ResetsAtMs)
	usage.Windows = append(usage.Windows, weekly)
	if observed := usageTimestamp(u.ObservedAtMs); observed != nil {
		usage.FetchedAt = observed
		usage.Details = []AccountUsageDetail{{ID: "observed", Label: "Observed", Value: *observed}}
	}
	return usage, nil
}

// FetchAccountUsageReports obtains reports only from the explicitly selected native source.
func FetchAccountUsageReports(ctx context.Context, cfg LaunchConfig) ([]AccountUsage, error) {
	if AccountUsageFamily(cfg.Provider, cfg.ProviderConfig) == "omp" {
		return fetchOMPAccountUsageReports(ctx, cfg)
	}
	report, err := FetchAccountUsage(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return []AccountUsage{report}, nil
}

// FetchAccountUsage obtains account quota through the provider's native usage interface.
func FetchAccountUsage(ctx context.Context, cfg LaunchConfig) (AccountUsage, error) {
	if _, _, err := ProviderSpecForLaunch(cfg.Provider, cfg.ProviderConfig); err != nil {
		return AccountUsage{}, err
	}
	if AccountUsageFamily(cfg.Provider, cfg.ProviderConfig) == "antigravity" {
		return fetchAntigravityAccountUsage(ctx, cfg)
	}
	switch ResolveProviderSpecWithConfig(cfg.Provider, cfg.ProviderConfig).Protocol {
	case "omp-rpc":
		reports, err := fetchOMPAccountUsageReports(ctx, cfg)
		if err != nil {
			return AccountUsage{}, err
		}
		return reports[0], nil
	case "msp":
		return fetchMuseAccountUsage(ctx, cfg)
	default:
		return AccountUsage{}, fmt.Errorf("account usage is not supported for %q", cfg.Provider)
	}
}
