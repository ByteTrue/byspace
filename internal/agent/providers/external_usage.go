package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ByteTrue/byspace/internal/netguard"
)

// UsageIntegration is an explicit, usage-only account scope, not an Agent provider.
// CredentialFile names one dedicated, user-provisioned key file. No environment,
// login store, CLI session, or inferred credential is consulted.
type UsageIntegration struct {
	Source         string `json:"source"`
	Meter          string `json:"meter"`
	Region         string `json:"region"`
	CredentialFile string `json:"credentialFile"`
	Revision       string `json:"revision"`
	Label          string `json:"label"`
	Enabled        bool   `json:"enabled"`
}

const externalUsageTimeout = 15 * time.Second

var errUnsafeUsageKey = errors.New("Dedicated usage key must be a regular local file; special files and unverified path redirection are not supported.")

type ExternalUsageReader struct{ client *http.Client }

// NewExternalUsageReader accepts a transport port for controlled fixture peers.
// Production uses a private transport: no ambient proxy, cookie jar, or redirects.
func NewExternalUsageReader(transport http.RoundTripper) *ExternalUsageReader {
	if transport == nil {
		transport = &http.Transport{DialContext: netguard.Wrap(nil), TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second, DisableKeepAlives: true}
	}
	return &ExternalUsageReader{client: &http.Client{Transport: transport, Timeout: externalUsageTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c UsageIntegration) Validate() error {
	if !c.Enabled {
		return errors.New("Usage integration is not enabled.")
	}
	if c.endpoint() == "" {
		return errors.New("Unsupported usage source, meter, or region; no request was sent.")
	}
	if strings.HasPrefix(strings.ReplaceAll(c.CredentialFile, `\`, "/"), "//") {
		return errors.New("Usage key files must be local; network and device paths are not supported.")
	}
	if strings.TrimSpace(c.Label) == "" || strings.TrimSpace(c.Revision) == "" || !filepath.IsAbs(c.CredentialFile) {
		return errors.New("Usage integration requires a label, revision, and absolute dedicated key-file path.")
	}
	return nil
}

func (c UsageIntegration) endpoint() string {
	if c.Source == "openrouter-host" && (c.Meter == "key" || c.Meter == "credits") && c.Region == "global" {
		return "https://openrouter.ai/api/v1/" + c.Meter
	}
	if c.Source == "minimax" && c.Meter == "quota" {
		if c.Region == "global" {
			return "https://api.minimax.io/backend/account/token_plan/remains_percent"
		}
		if c.Region == "cn" {
			return "https://api.minimax.cn/backend/account/token_plan/remains_percent"
		}
	}
	return ""
}

func (r *ExternalUsageReader) Read(ctx context.Context, c UsageIntegration) (AccountUsage, error) {
	ctx, cancel := context.WithTimeout(ctx, externalUsageTimeout)
	defer cancel()
	report := AccountUsage{Provider: c.Source, Status: "unavailable", Windows: []AccountUsageWindow{}}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := c.Validate(); err != nil {
		return report, err
	}
	file, err := openExternalUsageKey(ctx, c.CredentialFile)
	if err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		if errors.Is(err, errUnsafeUsageKey) {
			return report, errUnsafeUsageKey
		}
		return report, errors.New("Dedicated usage key file is unavailable; provision the configured integration and retry.")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return report, errors.New("Dedicated usage key must be a regular file of at most 4096 bytes.")
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if ctx.Err() != nil {
		return report, ctx.Err()
	}
	if err != nil || len(raw) > 4096 {
		return report, errors.New("Dedicated usage key could not be read.")
	}
	token := strings.TrimSpace(string(raw))
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return report, errors.New("Dedicated usage key is empty or invalid.")
	}
	for _, char := range token {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || strings.ContainsRune("-._~+/=", char)) {
			return report, errors.New("Dedicated usage key contains invalid characters.")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint(), nil)
	if err != nil {
		return report, errors.New("Could not construct usage request.")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if err := ctx.Err(); err != nil {
		return report, err
	}
	response, err := r.client.Do(req)
	if err != nil {
		return report, errors.New("Usage request failed; check connectivity and retry.")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		report.Error = stringPointerExternal("Usage authorization was rejected; replace this integration's dedicated key and revision.")
		return report, nil
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		return report, errors.New("Usage API redirect refused; no other endpoint was contacted.")
	}
	if response.StatusCode != http.StatusOK {
		return report, fmt.Errorf("Usage API returned HTTP %d; retry this integration later.", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if err != nil || len(body) > 1<<20 {
		return report, errors.New("Usage API returned an unreadable or oversized report.")
	}
	if c.Source == "minimax" {
		return parseMiniMaxUsage(body)
	}
	return parseOpenRouterUsage(c.Meter, body)
}

func parseOpenRouterUsage(meter string, body []byte) (AccountUsage, error) {
	report := AccountUsage{Provider: "openrouter-host", Status: "available", Windows: []AccountUsageWindow{}}
	var response struct {
		Data *struct {
			Daily   *float64 `json:"usage_daily"`
			Weekly  *float64 `json:"usage_weekly"`
			Monthly *float64 `json:"usage_monthly"`
			Credits *float64 `json:"total_credits"`
			Usage   *float64 `json:"total_usage"`
		} `json:"data"`
	}
	invalid := errors.New("OpenRouter returned an invalid usage report; missing amounts are not zero.")
	if json.Unmarshal(body, &response) != nil || response.Data == nil {
		return report, invalid
	}
	d := response.Data
	if meter == "key" {
		if d.Daily == nil || d.Weekly == nil || d.Monthly == nil || *d.Daily < 0 || *d.Weekly < 0 || *d.Monthly < 0 {
			return report, invalid
		}
		report.Balances = []AccountUsageBalance{
			{ID: "spend_daily", Label: "Spent today (UTC)", Unit: "usd", Used: d.Daily},
			{ID: "spend_weekly", Label: "Spent this week (UTC)", Unit: "usd", Used: d.Weekly},
			{ID: "spend_monthly", Label: "Spent this month (UTC)", Unit: "usd", Used: d.Monthly},
		}
	} else {
		if d.Credits == nil || d.Usage == nil || *d.Credits < 0 || *d.Usage < 0 {
			return report, invalid
		}
		remaining := *d.Credits - *d.Usage
		report.Balances = []AccountUsageBalance{{ID: "credits", Label: "Credits", Unit: "usd", Remaining: &remaining}}
	}
	return report, nil
}

// MiniMax publishes a percentage endpoint for both deployments. This is not the
// legacy count endpoint used by the pinned comparison reader.
func parseMiniMaxUsage(body []byte) (AccountUsage, error) {
	report := AccountUsage{Provider: "minimax", Status: "available", Windows: []AccountUsageWindow{}}
	var response struct {
		Base *struct {
			Code *int `json:"status_code"`
		} `json:"base_resp"`
		Models []struct {
			Name           string `json:"model_name"`
			IntervalUsed   string `json:"current_interval_used_percent"`
			IntervalTotal  string `json:"current_interval_total_percent"`
			IntervalStatus int    `json:"current_interval_status"`
			IntervalEnd    *int64 `json:"end_time"`
			WeeklyUsed     string `json:"current_weekly_used_percent"`
			WeeklyTotal    string `json:"current_weekly_total_percent"`
			WeeklyStatus   int    `json:"current_weekly_status"`
			WeeklyEnd      *int64 `json:"weekly_end_time"`
		} `json:"model_remains"`
	}
	invalid := errors.New("MiniMax returned an invalid quota report; missing percentages are not zero.")
	if json.Unmarshal(body, &response) != nil || response.Base == nil || response.Base.Code == nil {
		return report, invalid
	}
	if *response.Base.Code != 0 {
		report.Status = "unavailable"
		if *response.Base.Code == 1016 || *response.Base.Code == 1003 {
			report.Error = stringPointerExternal("MiniMax rejected this integration's M Plan key or account scope.")
		} else {
			report.Error = stringPointerExternal("MiniMax did not provide quota for this integration.")
		}
		return report, nil
	}
	seen := make(map[string]bool)
	for _, model := range response.Models {
		if model.Name != "general" || seen[model.Name] {
			return report, invalid
		}
		seen[model.Name] = true
		for _, window := range []struct {
			id, label, used, total string
			status                 int
			end                    *int64
			duration               float64
		}{
			{"interval_general", "general · Interval", model.IntervalUsed, model.IntervalTotal, model.IntervalStatus, model.IntervalEnd, 18000},
			{"weekly_general", "general · Weekly", model.WeeklyUsed, model.WeeklyTotal, model.WeeklyStatus, model.WeeklyEnd, 604800},
		} {
			if window.status == 3 {
				report.Details = append(report.Details, AccountUsageDetail{ID: window.id, Label: window.label, Value: "No limit"})
				continue
			}
			if window.status != 1 && window.status != 2 {
				return report, invalid
			}
			used, err := externalPercent(window.used)
			if err != nil {
				return report, invalid
			}
			total, err := externalPercent(window.total)
			if err != nil || total <= 0 || used > total {
				return report, invalid
			}
			pct := used / total * 100
			w := AccountUsageWindow{ID: window.id, Label: window.label, UsedPct: &pct, DurationSeconds: &window.duration}
			if window.end != nil && *window.end > 0 {
				date := time.UnixMilli(*window.end).UTC()
				if date.Year() > 9999 {
					return report, invalid
				}
				text := date.Format(time.RFC3339Nano)
				w.ResetsAt = &text
			}
			report.Windows = append(report.Windows, w)
		}
	}
	if len(report.Windows) == 0 && len(report.Details) == 0 {
		report.Status = "unavailable"
		report.Error = stringPointerExternal("MiniMax returned no active quota windows.")
	}
	return report, nil
}
func externalPercent(value string) (float64, error) {
	if !strings.HasSuffix(value, "%") {
		return 0, errors.New("missing percent unit")
	}
	number, err := strconv.ParseFloat(strings.TrimSuffix(value, "%"), 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
		return 0, errors.New("invalid percent")
	}
	return number, nil
}
func stringPointerExternal(value string) *string { return &value }
