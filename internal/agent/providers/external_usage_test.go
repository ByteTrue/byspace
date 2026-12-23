package providers_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

type usageTransport struct {
	t        *testing.T
	calls    int
	body     string
	status   int
	endpoint string
	header   http.Header
	err      error
}

func (p *usageTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	p.t.Helper()
	p.calls++
	if r.URL.String() != p.endpoint || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture-dedicated-key" || r.Header.Get("Accept") != "application/json" {
		p.t.Fatal("unexpected scoped usage request")
	}
	if p.err != nil {
		return nil, p.err
	}
	return &http.Response{StatusCode: p.status, Body: io.NopCloser(strings.NewReader(p.body)), Header: p.header, Request: r}, nil
}
func usageIntegration(t *testing.T) providers.UsageIntegration {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dedicated-usage-key")
	if err := os.WriteFile(path, []byte("fixture-dedicated-key\n"), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() {
		t.Fatal("invalid fixture authorization file")
	}
	return providers.UsageIntegration{Source: "openrouter-host", Meter: "key", Region: "global", CredentialFile: path, Revision: "fixture-1", Label: "Work key", Enabled: true}
}
func TestExternalUsageCanceledBeforeKeyAccess(t *testing.T) {
	c := usageIntegration(t)
	if err := os.Remove(c.CredentialFile); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	transport := &usageTransport{t: t}
	_, err := providers.NewExternalUsageReader(transport).Read(ctx, c)
	if !errors.Is(err, context.Canceled) || transport.calls != 0 {
		t.Fatalf("canceled Read must stop before key access and transport; got %v, calls %d", err, transport.calls)
	}
}

func TestExternalUsageMiniMaxRegionalWindows(t *testing.T) {
	for _, region := range []string{"global", "cn"} {
		t.Run(region, func(t *testing.T) {
			integration := usageIntegration(t)
			integration.Source = "minimax"
			integration.Meter = "quota"
			integration.Region = region
			host := "api.minimax.io"
			if region == "cn" {
				host = "api.minimax.cn"
			}
			transport := &usageTransport{t: t, status: 200, endpoint: "https://" + host + "/backend/account/token_plan/remains_percent", body: `{"model_remains":[{"model_name":"general","current_interval_used_percent":"8%","current_interval_total_percent":"100%","current_interval_status":1,"end_time":1796731215319,"current_weekly_used_percent":"19%","current_weekly_total_percent":"100%","current_weekly_status":1,"weekly_end_time":1797274352477}],"base_resp":{"status_code":0}}`}
			report, err := providers.NewExternalUsageReader(transport).Read(t.Context(), integration)
			if err != nil {
				t.Fatal(err)
			}
			if report.Status != "available" || len(report.Windows) != 2 || *report.Windows[0].UsedPct != 8 || *report.Windows[1].UsedPct != 19 || *report.Windows[0].DurationSeconds != 18000 || *report.Windows[0].ResetsAt != "2026-12-08T12:00:15.319Z" || len(report.Balances) != 0 {
				t.Fatalf("regional quota: %+v", report)
			}
		})
	}
}

func TestExternalUsageOpenRouterKeySpend(t *testing.T) {
	integration := usageIntegration(t)
	transport := &usageTransport{t: t, status: 200, endpoint: "https://openrouter.ai/api/v1/key", body: `{"data":{"usage_daily":0,"usage_weekly":1.25,"usage_monthly":5.5,"label":"must-not-be-exported"}}`}
	report, err := providers.NewExternalUsageReader(transport).Read(context.Background(), integration)
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "available" || len(report.Windows) != 0 || len(report.Balances) != 3 {
		t.Fatalf("spend must be money, not quota: %+v", report)
	}
	if *report.Balances[0].Used != 0 || *report.Balances[1].Used != 1.25 || *report.Balances[2].Used != 5.5 || report.Balances[0].Unit != "usd" || report.Balances[0].ID != "spend_daily" {
		t.Fatalf("incorrect spend: %+v", report.Balances)
	}
	if transport.calls != 1 || report.AccountLabel != "" || report.PlanLabel != nil {
		t.Fatal("reader guessed account identity or repeated request")
	}
}

func TestExternalUsageFailureBoundary(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		wantStatus string
		wantError  bool
	}{
		{"missing", 200, `{"data":{}}`, "", true},
		{"null", 200, `{"data":{"usage_daily":null,"usage_weekly":0,"usage_monthly":0}}`, "", true},
		{"negative", 200, `{"data":{"usage_daily":-1,"usage_weekly":0,"usage_monthly":0}}`, "", true},
		{"overflow", 200, `{"data":{"usage_daily":1e999,"usage_weekly":0,"usage_monthly":0}}`, "", true},
		{"unauthorized", 401, `private-server-message`, "unavailable", false},
		{"forbidden", 403, `private-server-message`, "unavailable", false},
		{"rate limited", 429, `private-server-message`, "", true},
		{"redirect", 302, `private-server-message`, "", true},
		{"html", 200, `private-server-message`, "", true},
		{"oversized", 200, strings.Repeat("x", (1<<20)+1), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := &usageTransport{t: t, status: tc.status, body: tc.body, endpoint: "https://openrouter.ai/api/v1/key", header: http.Header{"Location": []string{"https://never-contact.invalid/private"}}}
			report, err := providers.NewExternalUsageReader(transport).Read(t.Context(), usageIntegration(t))
			if (err != nil) != tc.wantError || tc.wantStatus != "" && report.Status != tc.wantStatus || transport.calls != 1 {
				t.Fatalf("failure boundary: status=%s error=%v calls=%d", report.Status, err, transport.calls)
			}
			encoded, _ := json.Marshal(report)
			if strings.Contains(string(encoded), "private-server-message") || err != nil && strings.Contains(err.Error(), "private-server-message") {
				t.Fatal("server body leaked")
			}
		})
	}
}

func TestExternalUsageValidatesBeforeReadingOrDispatch(t *testing.T) {
	for _, change := range []func(*providers.UsageIntegration){
		func(c *providers.UsageIntegration) { c.Enabled = false },
		func(c *providers.UsageIntegration) { c.Region = "https://arbitrary.invalid" },
		func(c *providers.UsageIntegration) { c.Source = "grok" },
		func(c *providers.UsageIntegration) { c.Meter = "unknown" },
		func(c *providers.UsageIntegration) { c.CredentialFile = "relative-key" },
		func(c *providers.UsageIntegration) { c.Revision = " " },
	} {
		c := usageIntegration(t)
		change(&c)
		transport := &usageTransport{t: t}
		if _, err := providers.NewExternalUsageReader(transport).Read(t.Context(), c); err == nil || transport.calls != 0 {
			t.Fatal("invalid config dispatched")
		}
	}
	c := usageIntegration(t)
	if err := os.WriteFile(c.CredentialFile, []byte(`{"access_token":"not-a-dedicated-key"}`), 0600); err != nil {
		t.Fatal(err)
	}
	transport := &usageTransport{t: t}
	if _, err := providers.NewExternalUsageReader(transport).Read(t.Context(), c); err == nil || transport.calls != 0 {
		t.Fatal("login store accepted as dedicated key")
	}
}

func TestExternalUsageRejectsNetworkKeyPath(t *testing.T) {
	c := usageIntegration(t)
	c.CredentialFile = `\\network-host\share\key`
	if err := c.Validate(); err == nil {
		t.Fatal("network key path accepted")
	}
}

func TestExternalUsageTransportErrorsAreRedacted(t *testing.T) {
	transport := &usageTransport{t: t, endpoint: "https://openrouter.ai/api/v1/key", err: errors.New("fixture-dedicated-key private diagnostic")}
	_, err := providers.NewExternalUsageReader(transport).Read(t.Context(), usageIntegration(t))
	if err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "fixture-dedicated-key") {
		t.Fatal("transport error escaped")
	}
}

func TestExternalUsageCreditsRemainMoney(t *testing.T) {
	c := usageIntegration(t)
	c.Meter = "credits"
	transport := &usageTransport{t: t, status: 200, endpoint: "https://openrouter.ai/api/v1/credits", body: `{"data":{"total_credits":100.5,"total_usage":25.75}}`}
	report, err := providers.NewExternalUsageReader(transport).Read(t.Context(), c)
	if err != nil || report.Status != "available" || len(report.Balances) != 1 || *report.Balances[0].Remaining != 74.75 || len(report.Windows) != 0 || report.PlanLabel != nil {
		t.Fatalf("credit balance: %+v, %v", report, err)
	}
}

func TestExternalUsageMiniMaxNoLimitAndMissing(t *testing.T) {
	c := usageIntegration(t)
	c.Source = "minimax"
	c.Meter = "quota"
	for _, tc := range []struct {
		body    string
		status  string
		windows int
		details int
		invalid bool
	}{
		{`{"base_resp":{"status_code":0},"model_remains":[{"model_name":"general","current_interval_status":3,"current_weekly_status":3}]}`, "available", 0, 2, false},
		{`{"base_resp":{"status_code":0},"model_remains":[]}`, "unavailable", 0, 0, false},
		{`{"base_resp":{"status_code":1016,"status_msg":"private error"}}`, "unavailable", 0, 0, false},
		{`{"base_resp":{"status_code":1003}}`, "unavailable", 0, 0, false},
		{`{"base_resp":{"status_code":2062}}`, "unavailable", 0, 0, false},
		{`{"base_resp":{"status_code":0},"model_remains":[{"model_name":"general","current_interval_status":1}]}`, "", 0, 0, true},
		{`{}`, "", 0, 0, true},
	} {
		transport := &usageTransport{t: t, status: 200, endpoint: "https://api.minimax.io/backend/account/token_plan/remains_percent", body: tc.body}
		report, err := providers.NewExternalUsageReader(transport).Read(t.Context(), c)
		if (err != nil) != tc.invalid || !tc.invalid && (report.Status != tc.status || len(report.Windows) != tc.windows || len(report.Details) != tc.details) {
			t.Fatalf("missing/disabled quota: %+v, %v", report, err)
		}
	}
}
