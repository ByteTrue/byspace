package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type usageRoundTrip func(*http.Request) (*http.Response, error)

func (f usageRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUsageHTTPDestinations(t *testing.T) {
	hosts := map[string]string{
		"claude": "api.anthropic.com", "copilot": "api.github.com", "cursor": "api2.cursor.sh", "grok": "cli-chat-proxy.grok.com", "kimi": "api.kimi.com", "minimax": "api.minimax.io", "opencode-go": "opencode.ai", "openrouter-host": "openrouter.ai", "zai": "api.z.ai", "mistral-vibe": "api.mistral.ai",
	}
	t.Setenv("BYSPACE_USAGE_OPENROUTER_HOST_MANAGEMENT_TOKEN", "")
	for id, host := range hosts {
		t.Run(id, func(t *testing.T) {
			token := "synthetic-" + id
			t.Setenv("BYSPACE_USAGE_"+strings.ToUpper(strings.ReplaceAll(id, "-", "_"))+"_TOKEN", token)
			calls := 0
			rows := readUsageHTTP(context.Background(), id, id, usageRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				scheme, method := "Bearer ", "GET"
				if id == "copilot" {
					scheme = "token "
				}
				if id == "cursor" {
					method = "POST"
				}
				if r.Method != method || r.URL.Scheme != "https" || r.URL.Host != host || r.Header.Get("Authorization") != scheme+token {
					t.Fatal("usage source mismatch")
				}
				return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
			}))
			if calls != 1 || len(rows) != 1 || object(object(rows[0]["report"])["problem"])["kind"] != "rejected" {
				t.Fatal("authorization failure was not reported")
			}
		})
	}
}

func TestUsageHTTP(t *testing.T) {
	const marker = "synthetic-test-only"
	calls := 0
	status := 200
	transport := usageRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Scheme != "https" || r.URL.Host != "api.kimi.com" || r.URL.Path != "/coding/v1/usages" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+marker {
			t.Fatal("incorrect request")
		}
		if status == 0 {
			return nil, errors.New(marker)
		}
		header := make(http.Header)
		header.Set("Location", "https://example.invalid")
		return &http.Response{Header: header, StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"usage":{"limit":"200","remaining":"114"},"private":"synthetic-test-only"}`))}, nil
	})
	get := func(id, want string) {
		t.Helper()
		rows := readUsageHTTP(context.Background(), "kimi", id, transport)
		raw, _ := json.Marshal(rows)
		if len(rows) != 1 || object(rows[0]["report"])["status"] != want || strings.Contains(string(raw), marker) {
			t.Fatal("incorrect or unsanitized usage response", status)
		}
	}
	t.Setenv("BYSPACE_USAGE_KIMI_TOKEN", marker)
	get("kimi", "available")
	status = 403
	get("kimi", "unavailable")
	status = 302
	get("kimi", "error")
	status = 0
	get("kimi", "error")
	get("copy", "unavailable")
	t.Setenv("BYSPACE_USAGE_KIMI_TOKEN", "")
	get("kimi", "unavailable")
	if calls != 4 {
		t.Fatal("unexpected requests", calls)
	}
}

func TestUsageHTTPMeters(t *testing.T) {
	t.Setenv("BYSPACE_USAGE_OPENROUTER_HOST_TOKEN", "synthetic-key")
	t.Setenv("BYSPACE_USAGE_OPENROUTER_HOST_MANAGEMENT_TOKEN", "synthetic-management")
	rows := readUsageHTTP(context.Background(), "openrouter-host", "openrouter-host", usageRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "openrouter.ai" {
			t.Fatal("incorrect host")
		}
		if r.URL.Path == "/api/v1/key" && r.Header.Get("Authorization") == "Bearer synthetic-key" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"usage_daily":0,"usage_weekly":1,"usage_monthly":3}}`))}, nil
		}
		if r.URL.Path != "/api/v1/credits" || r.Header.Get("Authorization") != "Bearer synthetic-management" {
			t.Fatal("meter mismatch")
		}
		return &http.Response{StatusCode: 500, Body: http.NoBody}, nil
	}))
	if len(rows) != 2 || rows[0]["id"] == rows[1]["id"] || object(rows[0]["report"])["status"] != "available" || object(rows[1]["report"])["status"] != "error" {
		t.Fatal("meters not independent")
	}
	previous := []result{usageRow("openrouter-host", "credits", "", result{"status": "available"}), usageRow("openrouter-host", "key", "", result{"status": "available"})}
	previous[0]["fetchedAt"] = "2031-01-01T01:00:00Z"
	previous[1]["fetchedAt"] = "2031-01-01T02:00:00Z"
	retainUsageSnapshots(rows, previous)
	if rows[0]["lastSuccessful"] != nil || object(rows[1]["lastSuccessful"])["fetchedAt"] != previous[0]["fetchedAt"] {
		t.Fatal("lost partial snapshot")
	}
}
