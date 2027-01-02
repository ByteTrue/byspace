package daemon

import "testing"

func TestCatalogDistinguishesEmptyFromUnknown(t *testing.T) {
	if catalogModels("pi", nil, nil) != nil {
		t.Fatal("unprobed provider appeared complete")
	}
	if catalogModels("pi", nil, []result{}) == nil || catalogModels("pi", result{"models": []any{}}, nil) == nil {
		t.Fatal("selector cannot distinguish completed empty catalogs")
	}
}

func TestEmptyCatalogUpdate(t *testing.T) {
	for _, empty := range []result{
		{"models": result{"availableModels": []any{}}},
		{"configOptions": []any{result{"category": "model", "type": "select", "options": []any{}}}},
	} {
		a := new(access)
		a.rememberCatalog("copilot", "", result{"models": result{"availableModels": []any{result{"modelId": "previous"}}}})
		a.rememberCatalog("copilot", "", result{"modes": result{"availableModes": []any{result{"id": "plan"}}}})
		if len(a.sessions.catalogs["copilot"].models) != 1 {
			t.Fatal("mode-only response cleared models")
		}
		a.rememberCatalog("copilot", "", empty)
		got := a.sessions.catalogs["copilot"]
		if len(got.models) != 0 || len(got.modes) != 1 {
			t.Fatal("empty list did not replace models independently", got)
		}
	}
}

func TestOpenCodeCatalogSources(t *testing.T) {
	provider := func(id, source string) result {
		return result{"id": id, "source": source, "models": result{"flash": result{"name": "Flash"}}}
	}
	got, err := openCodeCatalog(result{"all": []any{provider("local", "config"), provider("console", "api"), provider("absent", "config")}, "connected": []any{"local"}}, toolCatalog{})
	if err != nil || got.failure != "" || len(got.models) != 2 || got.models[0]["id"] != "local/flash" || got.models[1]["id"] != "console/flash" {
		t.Fatal(got, err)
	}
	empty, err := openCodeCatalog(result{"all": []any{provider("absent", "config")}, "connected": []any{}}, toolCatalog{})
	if err != nil || empty.failure == "" || len(empty.models) != 0 {
		t.Fatal(empty, err)
	}
	if _, err = openCodeCatalog(result{}, toolCatalog{}); err == nil {
		t.Fatal("missing catalog must not replace the last snapshot")
	}
}

func TestCodexDisplayQuota(t *testing.T) {
	primary := result{"usedPercent": 42.0, "windowDurationMins": 300.0, "resetsAt": 1924992000.0}
	for _, v := range []any{"12.5", 12.5} {
		report := codexQuota(result{"rateLimits": result{"primary": primary, "credits": result{"balance": v}, "individualLimit": result{"remainingPercent": 67.0}},
			"rateLimitsByLimitId": result{"codex": result{"limitId": "codex", "primary": primary}, "review": result{"limitId": "review", "primary": primary}}})
		credits := report["balances"].([]result)
		w := report["windows"].([]result)
		if len(credits) != 1 || credits[0]["remaining"] != 12.5 || credits[0]["unit"] != "credits" || len(w) != 3 ||
			w[0]["durationSeconds"] != 18000 || w[0]["resetsAt"] != "2031-01-01T00:00:00Z" || w[1]["usedPct"] != 33.0 ||
			w[2]["id"] != "limit:review:five_hour" || w[2]["summary"] != false {
			t.Fatal(report)
		}
	}
	if out := codexQuota(result{"rateLimits": result{"primary": result{}}}); out["status"] != "error" {
		t.Fatal(out)
	}
}

func TestUsageSpendUnits(t *testing.T) {
	for _, tc := range []struct {
		id, body    string
		used, limit float64
	}{
		{"claude", `{"extra_usage":{"used_credits":500,"monthly_limit":2000,"currency":"USD","is_enabled":true}}`, 5, 20},
		{"cursor", `{"planUsage":{"totalSpend":125,"limit":1000,"remaining":875}}`, 1.25, 10},
	} {
		got := DecodeUsageResponse(tc.id, 200, []byte(tc.body))
		balances, _ := got["balances"].([]result)
		if len(balances) != 1 || balances[0]["unit"] != "usd" || balances[0]["used"] != tc.used || balances[0]["limit"] != tc.limit || balances[0]["remaining"] != tc.limit-tc.used {
			t.Fatal(tc.id, got)
		}
	}
}
