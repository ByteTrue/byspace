package daemon_test

import (
	"encoding/json"
	"testing"

	"github.com/ByteTrue/byspace/internal/daemon"
)

// Synthetic vendor response bodies, using the field names and units from
// plugins/*/server/usage.ts. No login, account store, executable or transport.
func TestUsageResponse(t *testing.T) {
	cases := []struct {
		source, body, part, id, field string
		want                          any
	}{
		{"claude", `{"five_hour":{"utilization":73,"resets_at":"2031-01-01T00:00:00Z"},"seven_day":{"utilization":11}}`, "windows", "five_hour", "durationSeconds", 18000.0},
		{"copilot", `{"quota_snapshots":{"premium_interactions":{"entitlement":300,"percent_remaining":34},"chat":{"unlimited":true}}}`, "windows", "premium_interactions", "usedPct", 66.0},
		{"cursor", `{"planUsage":{"totalPercentUsed":42},"billingCycleEnd":1924992000000}`, "windows", "plan_usage", "resetsAt", "2031-01-01T00:00:00Z"},
		{"grok", `{"config":{"creditUsagePercent":27,"currentPeriod":{"type":"USAGE_PERIOD_TYPE_WEEKLY"}}}`, "windows", "weekly", "usedPct", 27.0},
		{"kimi", `{"usage":{"limit":"200","remaining":"114"}}`, "windows", "coding_usage", "usedPct", 43.0},
		{"minimax", `{"model_remains":[{"model_name":"M","current_weekly_remaining_percent":48,"weekly_end_time":1924992000000}]}`, "windows", "weekly_M", "usedPct", 52.0},
		{"opencode-go", `{"usage":{"rolling":{"percent":12,"status":"ok","resetsAt":"2031-01-01T00:00:00Z"},"weekly":{"percent":21,"status":"ok","resetsAt":"2031-01-01T00:00:00Z"},"monthly":{"percent":49,"status":"ok","resetsAt":"2031-01-01T00:00:00Z"}}}`, "windows", "monthly", "usedPct", 49.0},
		{"openrouter-host", `{"data":{"total_credits":20,"total_usage":7.5}}`, "balances", "credits", "remaining", 12.5},
		{"zai", `{"data":[{"productName":"Coding","status":"active"}]}`, "details", "status", "value", "active"},
		{"mistral-vibe", `{"vibe_budget":{"usage_percentage":57},"api_budget":{"usage_percentage":12,"payg_enabled":true}}`, "windows", "api_monthly", "usedPct", 12.0},
	}
	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			missing := daemon.DecodeUsageResponse(tc.source, 0, nil)
			if missing["status"] != "unavailable" || missing["windows"] != nil || missing["problem"].(map[string]any)["detail"] == "" {
				t.Fatal(missing)
			}
			report := daemon.DecodeUsageResponse(tc.source, 200, []byte(tc.body))
			b, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			var wire map[string]any
			if json.Unmarshal(b, &wire) != nil || wire["status"] != "available" {
				t.Fatal(string(b))
			}
			found := false
			for _, item := range wire[tc.part].([]any) {
				obj := item.(map[string]any)
				if obj["id"] == tc.id && obj[tc.field] == tc.want {
					found = true
				}
			}
			if !found {
				t.Fatal(string(b))
			}
			for _, status := range []int{401, 403} {
				denied := daemon.DecodeUsageResponse(tc.source, status, []byte(tc.body))
				if denied["status"] != "unavailable" || denied["problem"].(map[string]any)["kind"] != "rejected" {
					t.Fatal(denied)
				}
			}
			if failed := daemon.DecodeUsageResponse(tc.source, 500, nil); failed["status"] != "error" {
				t.Fatal(failed)
			}
			if bad := daemon.DecodeUsageResponse(tc.source, 200, []byte("{")); bad["status"] != "error" {
				t.Fatal(bad)
			}
		})
	}
}

func TestUsageRateEvents(t *testing.T) {
	for _, tc := range []struct {
		source, body, id string
		pct              float64
	}{
		{"claude", `{"rate_limit_info":{"rateLimitType":"five_hour","utilization":0.95,"unifiedWindows":{"five_hour":{"utilization":0.1267,"resetsAt":1924992000}}}}`, "five_hour", 12.67},
		{"codex", `{"rateLimits":{"limitId":"review","primary":{"usedPercent":27,"windowDurationMins":300,"resetsAt":1924992000}}}`, "limit:review:five_hour", 27},
	} {
		var payload map[string]any
		if err := json.Unmarshal([]byte(tc.body), &payload); err != nil {
			t.Fatal(err)
		}
		got := daemon.DecodeUsageObservation(tc.source, payload)
		windows := got["windows"].([]map[string]any)
		if len(windows) != 1 || windows[0]["id"] != tc.id || windows[0]["usedPct"] != tc.pct || windows[0]["resetsAt"] != "2031-01-01T00:00:00Z" {
			t.Fatal(got)
		}
	}
}
