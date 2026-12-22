package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// This peer only reads the explicitly supplied fixture; it cannot invoke a provider.
func TestNativeQuotaPeer(t *testing.T) {
	if os.Getenv("BYSPACE_NATIVE_QUOTA_PEER") != "1" {
		return
	}
	if !reflect.DeepEqual(os.Args[1:], []string{"-test.run=^TestNativeQuotaPeer$", "--", "usage", "--json"}) {
		os.Exit(91)
	}
	raw, err := os.ReadFile(os.Getenv("BYSPACE_NATIVE_QUOTA_FILE"))
	if err != nil {
		os.Exit(92)
	}
	_, _ = os.Stdout.Write(raw)
	os.Exit(0)
}

func quotaFixtureLaunch(t *testing.T, raw string) LaunchConfig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "quota.json")
	if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{exe, file} {
		info, err := os.Stat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() {
			t.Fatalf("unverified fixture path %q: %v", path, err)
		}
	}
	argv := []any{exe, "-test.run=^TestNativeQuotaPeer$", "--"}
	for _, arg := range argv {
		if strings.TrimSpace(arg.(string)) == "" {
			t.Fatal("blank fixture argument")
		}
	}
	return LaunchConfig{Provider: "omp", Cwd: filepath.Dir(file), ProviderConfig: map[string]any{"command": argv}, Env: []string{"BYSPACE_NATIVE_QUOTA_PEER=1", "BYSPACE_NATIVE_QUOTA_FILE=" + file}}
}

func runClaudeQuotaPeer() {
	if reflect.DeepEqual(os.Args[1:], []string{"--version"}) {
		_, _ = os.Stdout.WriteString("2.1.283\n")
		return
	}
	want := []string{"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--permission-prompt-tool", "stdio", "--verbose", "--include-partial-messages", "--allow-dangerously-skip-permissions"}
	if !reflect.DeepEqual(os.Args[1:], want) {
		os.Exit(91)
	}
	encoder := json.NewEncoder(os.Stdout)
	_ = encoder.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "quota-peer"})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req["type"] != "user" {
			os.Exit(92)
		}
		raw, err := os.ReadFile(os.Getenv("BYSPACE_NATIVE_QUOTA_FILE"))
		if err != nil {
			os.Exit(93)
		}
		_, _ = os.Stdout.Write(append(raw, '\n'))
		_ = encoder.Encode(map[string]any{"type": "result", "session_id": "quota-peer", "result": "fixture"})
	}
}

func TestClaudeNativeQuotaObservation(t *testing.T) {
	cfg := quotaFixtureLaunch(t, `{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"five_hour","utilization":0.25,"resetsAt":1700018000,"unifiedWindows":{"seven_day":{"utilization":0.7,"resetsAt":1700604800},"unknown":{"utilization":0.99}}}}`)
	file := filepath.Join(cfg.Cwd, "quota.json")
	exe := cfg.ProviderConfig["command"].([]any)[0].(string)
	cfg.Provider = "claude"
	cfg.ProviderConfig = map[string]any{"command": []any{exe}, "env": map[string]any{"BYSPACE_CLAUDE_QUOTA_PEER": "1", "BYSPACE_NATIVE_QUOTA_FILE": file}}
	cfg.Env = []string{"BYSPACE_CLAUDE_QUOTA_PEER=1", "BYSPACE_NATIVE_QUOTA_FILE=" + file, "CLAUDE_CONFIG_DIR=" + cfg.Cwd}
	for _, arg := range claudeLaunchArgs(cfg) {
		if strings.TrimSpace(arg) == "" {
			t.Fatal("blank Claude fixture arg")
		}
	}
	s, err := StartClaudeSession(cfg, exe)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	observer := any(s).(AccountUsageObserver)
	publish := func(raw string) {
		t.Helper()
		if raw != "" {
			if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Prompt(t.Context(), "fixture", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.WaitForFinish(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	publish("")
	report := observer.AccountUsage()
	if report.Status != "available" || len(report.Windows) != 2 || report.Windows[0].ID != "five_hour" || *report.Windows[0].UsedPct != 25 || report.Windows[1].ID != "weekly" || *report.Windows[1].UsedPct != 70 {
		t.Fatalf("native quota=%+v", report)
	}
	publish(`{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"five_hour","utilization":0.4}}`)
	if report = observer.AccountUsage(); len(report.Windows) != 2 || *report.Windows[0].UsedPct != 40 || *report.Windows[1].UsedPct != 70 {
		t.Fatalf("lost other observation=%+v", report)
	}
	publish(`{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"five_hour","utilization":"invalid"}}`)
	if report = observer.AccountUsage(); report.Status != "unavailable" || report.LastSuccessful == nil || *report.LastSuccessful.Windows[0].UsedPct != 40 {
		t.Fatalf("lost last good=%+v", report)
	}
}

func TestAttachedMuseQuotaPeer(t *testing.T) {
	if os.Getenv("BYSPACE_MUSE_QUOTA_PEER") != "1" {
		return
	}
	attachedArgs := []string{"-test.run=^TestAttachedMuseQuotaPeer$", "--", "--disable-sandbox", "--trust-workspace", "serve"}
	standaloneArgs := []string{"-test.run=^TestAttachedMuseQuotaPeer$", "--", "serve"}
	if !reflect.DeepEqual(os.Args[1:], attachedArgs) && !reflect.DeepEqual(os.Args[1:], standaloneArgs) {
		os.Exit(91)
	}
	log, err := os.OpenFile(os.Getenv("BYSPACE_NATIVE_QUOTA_LOG"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(92)
	}
	defer log.Close()
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(93)
		}
		_, _ = log.WriteString(request.Method + "\n")
		var result any
		switch request.Method {
		case "initialized":
			continue
		case "initialize":
			result = map[string]any{"schema": map[string]any{"fingerprint": "test"}}
		case "session/start":
			result = map[string]any{"session": map[string]any{"sessionId": "quota-session"}, "viewCursor": "cursor", "history": map[string]any{"items": []any{}}}
		case "view/page":
			result = map[string]any{"items": []any{}, "nextCursor": "cursor", "hasMore": false}
		case "session/list":
			result = map[string]any{"sessions": []any{}}
		case "session/close":
			result = map[string]any{}
		case "usage/read":
			raw, err := os.ReadFile(os.Getenv("BYSPACE_NATIVE_QUOTA_FILE"))
			if err != nil {
				os.Exit(94)
			}
			if string(raw) == `{"fixtureNativeError":true}` {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32001, "message": "private-account token fixture-secret C:/private/account.json"}})
				continue
			}
			result = json.RawMessage(raw)
		default:
			os.Exit(95)
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}) != nil {
			os.Exit(96)
		}
	}
	os.Exit(0)
}

func TestMuseQuotaReadsOnlyMatchingAttachedSession(t *testing.T) {
	cfg := quotaFixtureLaunch(t, `{"usage":{"tier":"Pro","observedAtMs":1700000000000,"window":{"usedPercent":25,"resetsAtMs":1700018000000,"windowDurationMins":300},"weekly":{"usedPercent":40,"resetsAtMs":1700604800000}}}`)
	log := filepath.Join(cfg.Cwd, "requests.log")
	if err := os.WriteFile(log, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(log); !filepath.IsAbs(log) || err != nil || !info.Mode().IsRegular() {
		t.Fatal("unverified log fixture")
	}
	cfg.Provider = "muse"
	cfg.ProviderConfig["command"] = []any{cfg.ProviderConfig["command"].([]any)[0], "-test.run=^TestAttachedMuseQuotaPeer$", "--"}
	cfg.Env = []string{"BYSPACE_MUSE_QUOTA_PEER=1", "BYSPACE_NATIVE_QUOTA_FILE=" + filepath.Join(cfg.Cwd, "quota.json"), "BYSPACE_NATIVE_QUOTA_LOG=" + log, "XDG_CONFIG_HOME=" + cfg.Cwd}
	session, err := StartProviderSession(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	reader := session.(interface {
		ReadAccountUsage(context.Context, LaunchConfig) (AccountUsage, bool, error)
	})
	wrong := cfg
	wrong.Env = append(append([]string(nil), cfg.Env...), "OTHER_ACCOUNT=1")
	if _, matched, err := reader.ReadAccountUsage(t.Context(), wrong); err != nil || matched {
		t.Fatalf("cross-account match: %t %v", matched, err)
	}
	report, matched, err := reader.ReadAccountUsage(t.Context(), cfg)
	if err != nil || !matched || report.Status != "available" || len(report.Windows) != 2 || *report.Windows[0].UsedPct != 25 {
		t.Fatalf("report=%+v matched=%t error=%v", report, matched, err)
	}
	for _, invalid := range []string{`{}`, `{"usage":{}}`, `{"usage":{"window":{"usedPercent":0},"weekly":{}}}`, `{"usage":{"window":{"usedPercent":"25"},"weekly":{"usedPercent":40}}}`} {
		if err := os.WriteFile(filepath.Join(cfg.Cwd, "quota.json"), []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		got, matched, err := reader.ReadAccountUsage(t.Context(), cfg)
		if !matched || err == nil || got.Status == "available" {
			t.Fatalf("invented usage for %s: %+v %v", invalid, got, err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg.Cwd, "quota.json"), []byte(`{"fixtureNativeError":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	_, matched, err = reader.ReadAccountUsage(t.Context(), cfg)
	if !matched || err == nil || err.Error() != museUsageFailureMessage {
		t.Fatalf("attached native error leaked: %v", err)
	}
	if _, err := FetchAccountUsageReports(t.Context(), cfg); err == nil || err.Error() != museUsageFailureMessage {
		t.Fatalf("standalone native error leaked: %v", err)
	}
	if session.Status() != "idle" || len(session.Timeline()) != 0 {
		t.Fatalf("quota woke agent: %s %+v", session.Status(), session.Timeline())
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	if _, matched, err := reader.ReadAccountUsage(t.Context(), cfg); err != nil || matched {
		t.Fatalf("closed match: %t %v", matched, err)
	}
	requests, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if string(requests) != "initialize\ninitialized\nsession/start\nview/page\nsession/list\nusage/read\nusage/read\nusage/read\nusage/read\nusage/read\nusage/read\ninitialize\ninitialized\nusage/read\nsession/close\n" {
		t.Fatalf("unexpected native calls: %s", requests)
	}
}

func TestNativeOMPAccountsWithoutUsage(t *testing.T) {
	cfg := quotaFixtureLaunch(t, `{"generatedAt":1700000000000,"reports":[],"accountsWithoutUsage":[{"provider":"openai-codex","type":"oauth","accountId":"synthetic-a","email":"a@example.test","usageAuthRejected":401},{"provider":"openai-codex","type":"oauth","accountId":"synthetic-b","expires":1699999999999},{"provider":"openai-codex","type":"api_key","accountId":"ignored"}]}`)
	reports, err := FetchAccountUsageReports(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(reports) != 2 || reports[0].Status != "unavailable" || reports[1].Status != "unavailable" || reports[0].Error == nil || *reports[0].Error != "OMP account authorization rejected (401); sign in with OMP, then retry." || reports[1].Error == nil || *reports[1].Error != "OMP account authorization expired; sign in with OMP, then retry." || reports[0].AccountID == reports[1].AccountID || reports[0].AccountLabel != "openai-codex · a@example.test" {
		t.Fatalf("unreported accounts = %+v", reports)
	}
	goodCfg := quotaFixtureLaunch(t, `{"reports":[{"provider":"openai-codex","metadata":{"accountId":"synthetic-a","email":"a@example.test"},"limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]}]}`)
	good, err := FetchAccountUsageReports(context.Background(), goodCfg)
	if err != nil || good[0].AccountID != reports[0].AccountID {
		t.Fatalf("identity changed on error: good=%+v error=%v", good, err)
	}
}

func TestNativeOMPReportVariants(t *testing.T) {
	for _, test := range []struct {
		name, raw, plan   string
		windows, balances int
		used              float64
	}{
		{"remaining fraction", `{"reports":[{"provider":"native","metadata":{"planType":"Business"},"limits":[{"id":"remaining","amount":{"remainingFraction":0.6}}]}]}`, "Business", 1, 0, 40},
		{"balance only", `{"reports":[{"provider":"native","metadata":{"plan":"Prepaid"},"limits":[{"id":"credit","amount":{"remaining":0,"unit":"credits"}}]}]}`, "Prepaid", 0, 1, 0},
		{"amount-only ratio", `{"reports":[{"provider":"native","limits":[{"id":"requests","scope":{"tier":"Team"},"amount":{"used":20,"limit":80,"unit":"requests"}}]}]}`, "Team", 1, 1, 25},
		{"balance not duplicate window", `{"reports":[{"provider":"native","metadata":{"subscriptionPlan":"Pro","planType":"Ignored"},"limits":[{"id":"weekly","window":{},"amount":{"usedFraction":0.5}},{"id":"credit","amount":{"used":10,"limit":100,"unit":"usd"}}]}]}`, "Pro", 1, 1, 50},
	} {
		t.Run(test.name, func(t *testing.T) {
			reports, err := FetchAccountUsageReports(t.Context(), quotaFixtureLaunch(t, test.raw))
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 1 || reports[0].Status != "available" || reports[0].PlanLabel == nil || *reports[0].PlanLabel != test.plan || len(reports[0].Windows) != test.windows || len(reports[0].Balances) != test.balances {
				t.Fatalf("variant report=%+v", reports)
			}
			if test.windows > 0 && (reports[0].Windows[0].UsedPct == nil || *reports[0].Windows[0].UsedPct != test.used) {
				t.Fatalf("variant windows=%+v", reports[0].Windows)
			}
		})
	}
}

func TestNativeOMPAmountsAndPlan(t *testing.T) {
	cfg := quotaFixtureLaunch(t, `{"generatedAt":1700000000000,"reports":[{"provider":"openai-codex","fetchedAt":1700000001000,"metadata":{"accountId":"synthetic-a","subscriptionPlan":"Team"},"limits":[{"id":"requests","label":"Requests","window":{"durationMs":18000000,"resetsAt":1700018000000},"amount":{"used":20,"limit":80,"unit":"requests"}},{"id":"balance","label":"Balance","amount":{"remaining":12.5,"unit":"usd"}},{"id":"percent","amount":{"used":30,"unit":"percent"}}]}]}`)
	reports, err := FetchAccountUsageReports(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(reports)
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	wantBalances := []any{
		map[string]any{"id": "requests", "label": "Requests", "used": 20.0, "limit": 80.0, "remaining": 60.0, "unit": "requests", "resetsAt": "2023-11-15T03:13:20Z"},
		map[string]any{"id": "balance", "label": "Balance", "remaining": 12.5, "unit": "usd"},
	}
	if len(wire) != 1 || wire[0]["status"] != "available" || wire[0]["planLabel"] != "Team" || wire[0]["fetchedAt"] != "2023-11-14T22:13:21Z" || !reflect.DeepEqual(wire[0]["balances"], wantBalances) {
		t.Fatalf("native amount report = %s", raw)
	}
	if len(reports[0].Windows) != 2 || *reports[0].Windows[0].UsedPct != 25 || *reports[0].Windows[1].UsedPct != 30 {
		t.Fatalf("native amount windows = %s", raw)
	}
}
