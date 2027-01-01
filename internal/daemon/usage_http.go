package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// URLs and methods are fixed by the built-in source, never supplied by the
// workspace or a connected client. Tokens are opt-in for usage only.
var usageURLs = map[string]string{
	"claude":          "https://api.anthropic.com/api/oauth/usage",
	"copilot":         "https://api.github.com/copilot_internal/user",
	"cursor":          "https://api2.cursor.sh/aiserver.v1.DashboardService/GetCurrentPeriodUsage",
	"grok":            "https://cli-chat-proxy.grok.com/v1/billing?format=credits",
	"kimi":            "https://api.kimi.com/coding/v1/usages",
	"minimax":         "https://api.minimax.io/v1/token_plan/remains",
	"opencode-go":     "https://opencode.ai/zen/go/v1/usage",
	"openrouter-host": "https://openrouter.ai/api/v1/key",
	"zai":             "https://api.z.ai/api/biz/subscription/list",
	"mistral-vibe":    "https://api.mistral.ai/v1/billing/budget",
}

var usageTransport = &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 64 << 10}

func readUsageHTTP(ctx context.Context, id, instance string, transport http.RoundTripper) []result {
	endpoint := usageURLs[id]
	if endpoint == "" || id != instance {
		return []result{usageRow(id, "", "", DecodeUsageResponse(id, 0, nil))}
	}
	prefix := "BYSPACE_USAGE_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
	client := http.Client{Timeout: 4 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	rows := []result{}
	read := func(url, key, label, suffix string) {
		token := strings.TrimSpace(os.Getenv(prefix + suffix))
		if token == "" {
			return
		}
		report := fetchUsageMeter(ctx, &client, id, url, token)
		rows = append(rows, usageRow(id, key, label, report))
	}
	if id == "openrouter-host" {
		// Leave time for the other meter even if the first times out.
		client.Timeout = 2 * time.Second
		read(endpoint, "key", "API key spend", "_TOKEN")
		read("https://openrouter.ai/api/v1/credits", "credits", "Account credits", "_MANAGEMENT_TOKEN")
	} else {
		read(endpoint, "", "", "_TOKEN")
	}
	if len(rows) == 0 {
		return []result{usageRow(id, "", "", noQuota("No usage authorization configured. Set "+prefix+"_TOKEN on the host and restart."))}
	}
	return rows
}

func fetchUsageMeter(ctx context.Context, client *http.Client, id, endpoint, token string) result {
	method := http.MethodGet
	var body io.Reader
	if id == "cursor" {
		method = http.MethodPost
		body = strings.NewReader("{}")
	}
	failed := result{"status": "error", "error": "Unable to query " + usageLabels[id] + " usage"}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return failed
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	switch id {
	case "cursor":
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
	case "claude":
		req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	case "copilot":
		req.Header.Set("Authorization", "token "+token)
		req.Header.Set("X-Github-Api-Version", "2025-04-01")
	case "grok":
		req.Header.Set("X-XAI-Token-Auth", "xai-grok-cli")
	}
	resp, err := client.Do(req)
	if err != nil {
		return failed
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return DecodeUsageResponse(id, resp.StatusCode, nil)
	}
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return failed
	}
	report := DecodeUsageResponse(id, resp.StatusCode, data)
	// Even fields selected for display must not echo authorization material.
	raw, err := json.Marshal(report)
	quoted, _ := json.Marshal(token)
	if err != nil || strings.Contains(string(raw), string(quoted[1:len(quoted)-1])) {
		return failed
	}
	return report
}
