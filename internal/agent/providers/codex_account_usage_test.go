package providers

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCodexObservedQuotaPreservesOtherPublishedBuckets(t *testing.T) {
	c := newCodexTurnScript(t)
	notify := func(payload string) {
		t.Helper()
		if err := c.replies.Encode(json.RawMessage(payload)); err != nil {
			t.Fatal(err)
		}
		_, reply := c.call("test/barrier", func() error { _, err := c.rpcCall(c.ctx, "test/barrier", map[string]any{}); return err })
		reply(map[string]any{})
	}
	notify(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"planType":"plus","primary":{"usedPercent":25},"credits":{"balance":"12.5"}}}}`)
	notify(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"code_review","limitName":"Code review","primary":{"usedPercent":70}}}}`)
	report := c.AccountUsage()
	if report.Status != "available" || len(report.Windows) != 2 || report.Windows[0].ID != "primary" || report.Windows[1].ID != "limit:code_review:primary" || report.PlanLabel == nil || *report.PlanLabel != "plus" || len(report.Balances) != 1 || *report.Balances[0].Remaining != 12.5 {
		t.Fatalf("lost observed limits: %+v", report)
	}
	notify(`{"method":"account/updated","params":{"planType":"plus"}}`)
	report = c.AccountUsage()
	if report.Status != "unavailable" || report.LastSuccessful != nil || len(report.Windows) != 0 || len(report.Balances) != 0 {
		t.Fatalf("account change retained quota: %+v", report)
	}
}

func TestCodexAccountUsageNativeNotifications(t *testing.T) {
	var events []map[string]any
	s := newCodexStreamTestSession(&events)
	s.readLoop(strings.NewReader(`{"method":"account/rateLimits/updated","params":{"rateLimits":{"planType":"plus","primary":{"usedPercent":37,"windowDurationMins":300,"resetsAt":1893456000},"secondary":{"usedPercent":61,"windowDurationMins":10080},"individualLimit":{"remainingPercent":80},"credits":{"balance":"12.50"}}}}
`))
	report := s.AccountUsage()
	if report.Status != "unavailable" || report.LastSuccessful == nil {
		t.Fatalf("closed report = %+v", report)
	}
	good := report.LastSuccessful
	if good.PlanLabel == nil || *good.PlanLabel != "plus" || len(good.Windows) != 3 || len(good.Balances) != 1 || *good.Balances[0].Remaining != 12.5 {
		t.Fatalf("observation = %+v", good)
	}
	if *good.Windows[0].UsedPct != 37 || *good.Windows[0].DurationSeconds != 18000 || *good.Windows[0].ResetsAt != "2030-01-01T00:00:00Z" || *good.Windows[2].UsedPct != 20 {
		t.Fatalf("windows = %+v", good.Windows)
	}
	if good.Windows[1].UsedPct == nil || *good.Windows[1].UsedPct != 61 || *good.Windows[1].DurationSeconds != 604800 || good.Windows[2].DurationSeconds != nil {
		t.Fatalf("reported windows = %+v", good.Windows)
	}
	if s.Usage(t.Context()) != nil {
		t.Fatal("account quota leaked into session token usage")
	}
}

func TestCodexAccountUsageInvalidationAndIsolation(t *testing.T) {
	good := `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":10}}}}` + "\n"
	for _, test := range []struct {
		name, next string
		wantGood   bool
		windows    int
		wantID     string
	}{
		{"empty retains last good", `{"method":"account/rateLimits/updated","params":{"rateLimits":{}}}`, true, 1, "primary"},
		{"invalid retains last good", `{"method":"account/rateLimits/updated","params":{"rateLimits":{"primary":{"usedPercent":"invalid"}}}}`, true, 1, "primary"},
		{"account change clears all observations", `{"method":"account/updated","params":{"planType":"plus"}}`, false, 0, ""},
		{"distinct named bucket preserves previous windows", `{"method":"account/rateLimits/updated","params":{"rateLimits":{"limitId":"review","limitName":"Reviews","secondary":{"usedPercent":72}}}}`, true, 2, "primary"},
		{"credits alone is an observation", `{"method":"account/rateLimits/updated","params":{"rateLimits":{"credits":{"balance":0}}}}`, true, 0, ""},
		{"plan alone is not usage", `{"method":"account/rateLimits/updated","params":{"rateLimits":{"planType":"pro"}}}`, true, 1, "primary"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var events []map[string]any
			s := newCodexStreamTestSession(&events)
			s.readLoop(strings.NewReader(good + test.next + "\n"))
			report := s.AccountUsage()
			if (report.LastSuccessful != nil) != test.wantGood {
				t.Fatalf("report = %+v", report)
			}
			if report.LastSuccessful != nil {
				if len(report.LastSuccessful.Windows) != test.windows {
					t.Fatalf("invented or inherited windows: %+v", report.LastSuccessful)
				}
				if test.windows > 0 && report.LastSuccessful.Windows[0].DurationSeconds != nil {
					t.Fatalf("invented duration: %+v", report.LastSuccessful)
				}
				if test.windows > 0 && report.LastSuccessful.Windows[0].ID != test.wantID {
					t.Fatalf("scope = %+v", report.LastSuccessful)
				}
			}
			other := &CodexSession{}
			if got := other.AccountUsage(); got.LastSuccessful != nil || len(got.Windows) != 0 {
				t.Fatalf("cross-session observation: %+v", got)
			}
		})
	}
}

func TestCodexAccountUsageRecoversWithoutChangingSessionTokens(t *testing.T) {
	c := newCodexTurnScript(t)
	notify := func(method string, params map[string]any) {
		t.Helper()
		if err := c.replies.Encode(map[string]any{"method": method, "params": params}); err != nil {
			t.Fatal(err)
		}
		// Ordered native RPC response is a barrier after the notification on the same stream.
		_, reply := c.call("test/barrier", func() error { _, err := c.rpcCall(c.ctx, "test/barrier", map[string]any{}); return err })
		reply(map[string]any{})
	}
	payload := func(percent float64) map[string]any {
		var params map[string]any
		if err := json.Unmarshal([]byte(`{"rateLimits":{"primary":{"usedPercent":25}}}`), &params); err != nil {
			t.Fatal(err)
		}
		params["rateLimits"].(map[string]any)["primary"].(map[string]any)["usedPercent"] = percent
		return params
	}
	notify("thread/tokenUsage/updated", map[string]any{"tokenUsage": map[string]any{"last": map[string]any{"inputTokens": float64(500), "totalTokens": float64(550)}, "modelContextWindow": float64(200000)}})
	notify("account/rateLimits/updated", payload(25))
	if got := c.AccountUsage(); got.Status != "available" || *got.Windows[0].UsedPct != 25 {
		t.Fatalf("initial: %+v", got)
	}
	notify("account/rateLimits/updated", map[string]any{"rateLimits": nil})
	if got := c.AccountUsage(); got.Status != "unavailable" || got.LastSuccessful == nil {
		t.Fatalf("missing last good: %+v", got)
	}
	notify("account/rateLimits/updated", payload(40))
	if got := c.AccountUsage(); got.Status != "available" || got.LastSuccessful != nil || *got.Windows[0].UsedPct != 40 {
		t.Fatalf("recovery: %+v", got)
	}
	if got := c.Usage(t.Context()); got == nil || got.InputTokens != 500 || *got.ContextWindowUsedTokens != 550 {
		t.Fatalf("quota overwrote tokens: %+v", got)
	}
}
