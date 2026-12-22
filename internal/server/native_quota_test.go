package server

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestMain(m *testing.M) {
	if os.Getenv("BYSPACE_HOST_CLAUDE_QUOTA") == "1" {
		runHostClaudeQuotaPeer()
		return
	}
	os.Exit(m.Run())
}

func runHostClaudeQuotaPeer() {
	if reflect.DeepEqual(os.Args[1:], []string{"--version"}) {
		_, _ = os.Stdout.WriteString("2.1.283\n")
		return
	}
	if !reflect.DeepEqual(os.Args[1:], []string{"-p", "--output-format", "stream-json", "--input-format", "stream-json", "--permission-prompt-tool", "stdio", "--verbose", "--include-partial-messages", "--allow-dangerously-skip-permissions"}) {
		os.Exit(98)
	}
	encoder := json.NewEncoder(os.Stdout)
	_ = encoder.Encode(map[string]any{"type": "system", "subtype": "init", "session_id": "host-quota"})
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req["type"] != "user" {
			os.Exit(99)
		}
		raw, err := os.ReadFile(os.Getenv("BYSPACE_QUOTA_FILE"))
		if err != nil {
			os.Exit(100)
		}
		_, _ = os.Stdout.Write(append(raw, '\n'))
		_ = encoder.Encode(map[string]any{"type": "result", "session_id": "host-quota", "result": "fixture"})
	}
}

func TestHostNativeQuotaPeer(t *testing.T) {
	if os.Getenv("BYSPACE_HOST_NATIVE_QUOTA") != "1" {
		return
	}
	log, err := os.OpenFile(os.Getenv("BYSPACE_QUOTA_LOG"), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(91)
	}
	defer log.Close()
	args := os.Args[1:]
	if reflect.DeepEqual(args, []string{"-test.run=^TestHostNativeQuotaPeer$", "--", "usage", "--json"}) {
		raw, err := os.ReadFile(os.Getenv("BYSPACE_QUOTA_FILE"))
		if err != nil {
			os.Exit(92)
		}
		_, _ = log.WriteString("usage\n")
		_, _ = os.Stdout.Write(raw)
		os.Exit(0)
	}
	if !reflect.DeepEqual(args, []string{"-test.run=^TestHostNativeQuotaPeer$", "--", "--disable-sandbox", "--trust-workspace", "serve"}) {
		os.Exit(93)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(94)
		}
		_, _ = log.WriteString(req.Method + "\n")
		var result any
		switch req.Method {
		case "initialized":
			continue
		case "initialize":
			result = map[string]any{"schema": map[string]any{"fingerprint": "test"}}
		case "session/start":
			result = map[string]any{"session": map[string]any{"sessionId": "attached"}, "viewCursor": "cursor", "history": map[string]any{"items": []any{}}}
		case "view/page":
			result = map[string]any{"items": []any{}, "nextCursor": "cursor", "hasMore": false}
		case "session/list":
			result = map[string]any{"sessions": []any{}}
		case "session/close":
			result = map[string]any{}
		case "usage/read":
			if gate := os.Getenv("BYSPACE_QUOTA_GATE"); gate != "" {
				for {
					value, err := os.ReadFile(gate)
					if err != nil {
						os.Exit(101)
					}
					if string(value) == "release" {
						break
					}
					time.Sleep(time.Millisecond)
				}
			}
			raw, err := os.ReadFile(os.Getenv("BYSPACE_QUOTA_FILE"))
			if err != nil {
				os.Exit(95)
			}
			result = json.RawMessage(raw)
		default:
			os.Exit(96)
		}
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
			os.Exit(97)
		}
	}
	os.Exit(0)
}

func hostQuotaFixture(t *testing.T, raw string) (map[string]any, string, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file, log := filepath.Join(dir, "report.json"), filepath.Join(dir, "calls.log")
	for path, data := range map[string]string{file: raw, log: ""} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{exe, file, log} {
		info, err := os.Stat(path)
		if !filepath.IsAbs(path) || err != nil || !info.Mode().IsRegular() {
			t.Fatalf("unverified fixture path %q: %v", path, err)
		}
	}
	argv := []any{exe, "-test.run=^TestHostNativeQuotaPeer$", "--"}
	for _, arg := range argv {
		if strings.TrimSpace(arg.(string)) == "" {
			t.Fatal("blank fixture argv")
		}
	}
	return map[string]any{"command": argv, "env": map[string]any{"BYSPACE_HOST_NATIVE_QUOTA": "1", "BYSPACE_QUOTA_FILE": file, "BYSPACE_QUOTA_LOG": log, "XDG_CONFIG_HOME": dir, "HOME": dir, "USERPROFILE": dir, "CLAUDE_CONFIG_DIR": dir, "CODEX_HOME": dir}}, file, log
}

func hostQuotaCalls(t *testing.T, log string) string {
	t.Helper()
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestHostMuseQuotaRejectsReplacedInFlightRuntime(t *testing.T) {
	entry, file, log := hostQuotaFixture(t, `{"usage":{"tier":"Pro","observedAtMs":1700000000000,"window":{"usedPercent":25,"resetsAtMs":1700018000000,"windowDurationMins":300},"weekly":{"usedPercent":40,"resetsAtMs":1700604800000}}}`)
	gate := filepath.Join(filepath.Dir(file), "gate")
	if err := os.WriteFile(gate, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(gate); err != nil || !filepath.IsAbs(gate) || !info.Mode().IsRegular() {
		t.Fatal("unverified gate")
	}
	defer os.WriteFile(gate, []byte("release"), 0600)
	entry["env"].(map[string]any)["BYSPACE_QUOTA_GATE"] = gate
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"muse": entry}}); err != nil {
		t.Fatal(err)
	}
	record := store.AgentRecord{ID: "muse", Provider: "muse", Cwd: srv.homeDir}
	launch := providers.LaunchConfig{Provider: "muse", ProviderConfig: entry, Cwd: record.Cwd, Env: srv.agentEnv(record)}
	old, err := providers.StartProviderSession(launch)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	srv.mu.Lock()
	srv.agents[record.ID] = &managedPi{record: record, session: old}
	srv.mu.Unlock()
	result := make(chan []providers.AccountUsage, 1)
	go func() { result <- srv.providerAccountUsage(t.Context(), "muse", true) }()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !strings.Contains(hostQuotaCalls(t, log), "usage/read\n") {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatal("controlled peer did not receive quota read")
		}
	}
	replacement, err := providers.StartProviderSession(launch)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	srv.mu.Lock()
	srv.agents[record.ID] = &managedPi{record: record, session: replacement}
	srv.mu.Unlock()
	if err := os.WriteFile(gate, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	reports := <-result
	if len(reports) != 1 || reports[0].Status != "unavailable" || reports[0].LastSuccessful != nil || len(reports[0].Windows) != 0 {
		t.Fatalf("stale runtime escaped: %+v", reports)
	}
	fresh := srv.providerAccountUsage(t.Context(), "muse", true)
	if len(fresh) != 1 || fresh[0].Status != "available" || *fresh[0].Windows[0].UsedPct != 25 {
		t.Fatalf("replacement quota missing: %+v", fresh)
	}
}

func TestHostNativeQuotaEffectiveEnvironmentInvalidatesCache(t *testing.T) {
	entry, _, log := hostQuotaFixture(t, `{"reports":[{"provider":"native","metadata":{"accountId":"synthetic"},"limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]}]}`)
	t.Setenv("BYSPACE_SYNTHETIC_QUOTA_SCOPE", "first")
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
		t.Fatal(err)
	}
	first := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(first) != 1 || first[0].Status != "available" {
		t.Fatalf("initial=%+v", first)
	}
	t.Setenv("BYSPACE_SYNTHETIC_QUOTA_SCOPE", "replacement")
	next := srv.providerAccountUsage(t.Context(), "omp", false)
	if len(next) != 1 || next[0].Status != "not_fetched" || next[0].LastSuccessful != nil || next[0].AccountID != "" || hostQuotaCalls(t, log) != "usage\n" {
		t.Fatalf("effective env inherited cached account: %+v", next)
	}
}

func TestHostNativeQuotaRefreshAuthorization(t *testing.T) {
	omp, _, ompLog := hostQuotaFixture(t, `{"reports":[{"provider":"native","metadata":{"accountId":"synthetic"},"limits":[{"id":"weekly","amount":{"usedFraction":0.25}}]}]}`)
	muse, _, museLog := hostQuotaFixture(t, `{}`)
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": omp, "muse": muse}}); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{"omp", "muse"} {
		sink := &recordingSink{}
		srv.SetSinkPermissions(sink, []string{"daemon.read"})
		srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": source, "refresh": true, "requestId": "denied"}))
		payload := responsePayload(t, sink)
		message, _ := payload["error"].(string)
		if payload["requestId"] != "denied" || payload["status"] != "error" || !strings.Contains(message, "Permission denied") {
			t.Fatalf("unauthorized response=%+v", payload)
		}
	}
	if hostQuotaCalls(t, ompLog) != "" || hostQuotaCalls(t, museLog) != "" {
		t.Fatal("unauthorized refresh reached a peer")
	}
	sink := &recordingSink{}
	srv.SetSinkPermissions(sink, []string{"daemon.read", "daemon.manage"})
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "omp", "refresh": true, "requestId": "selected"}))
	payload := responsePayload(t, sink)
	reports := payload["providers"].([]any)
	if len(reports) != 1 || reports[0].(map[string]any)["status"] != "available" || hostQuotaCalls(t, ompLog) != "usage\n" || hostQuotaCalls(t, museLog) != "" {
		t.Fatalf("refresh escaped its selected source: %+v", payload)
	}
	sink = &recordingSink{}
	srv.SetSinkPermissions(sink, []string{"daemon.read"})
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "requestId": "list"}))
	if hostQuotaCalls(t, ompLog) != "usage\n" || hostQuotaCalls(t, museLog) != "" {
		t.Fatal("list launched a peer")
	}
}

func TestHostObservedQuotaKeepsConfiguredSourcesAndReplacementsSeparate(t *testing.T) {
	entry, _, _ := hostQuotaFixture(t, `{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"five_hour","utilization":0.25}}`)
	exe := entry["command"].([]any)[0].(string)
	entry["command"] = []any{exe}
	entry["extends"] = "claude"
	entry["env"].(map[string]any)["BYSPACE_HOST_CLAUDE_QUOTA"] = "1"
	second, file, _ := hostQuotaFixture(t, `{"type":"rate_limit_event","rate_limit_info":{"rateLimitType":"five_hour","utilization":0.75}}`)
	second["command"] = []any{exe}
	second["extends"] = "claude"
	second["env"].(map[string]any)["BYSPACE_HOST_CLAUDE_QUOTA"] = "1"
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"claude": entry, "work-claude": second}}); err != nil {
		t.Fatal(err)
	}
	attach := func(id, provider string, cfg map[string]any) providers.ManagedSession {
		t.Helper()
		rec := store.AgentRecord{ID: id, Provider: provider, Cwd: srv.homeDir}
		session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: provider, ProviderConfig: cfg, Cwd: rec.Cwd, Env: srv.agentEnv(rec)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		srv.mu.Lock()
		srv.agents[id] = &managedPi{record: rec, session: session}
		srv.mu.Unlock()
		return session
	}
	first := attach("base-agent", "claude", entry)
	work := attach("work-agent", "work-claude", second)
	for _, session := range []providers.ManagedSession{first, work} {
		if err := session.Prompt(t.Context(), "fixture", nil); err != nil {
			t.Fatal(err)
		}
		if err := session.WaitForFinish(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	base := srv.providerAccountUsage(t.Context(), "claude", false)
	alias := srv.providerAccountUsage(t.Context(), "work-claude", true)
	if len(base) != 1 || base[0].AgentID != "base-agent" || base[0].Refresh != "observed" || *base[0].Windows[0].UsedPct != 25 || len(alias) != 1 || alias[0].AgentID != "work-agent" || alias[0].Refresh != "observed" || *alias[0].Windows[0].UsedPct != 75 {
		t.Fatalf("cross-source observation: base=%+v alias=%+v", base, alias)
	}
	if err := work.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	attach("work-agent", "work-claude", second)
	replaced := srv.providerAccountUsage(t.Context(), "work-claude", false)
	if len(replaced) != 1 || replaced[0].Status != "unavailable" || replaced[0].LastSuccessful != nil || len(replaced[0].Windows) != 0 {
		t.Fatalf("replacement inherited prior quota: %+v", replaced)
	}
}

func TestHostOMPReportedFailuresKeepOnlyMatchingLastGood(t *testing.T) {
	entry, file, _ := hostQuotaFixture(t, `{"reports":[{"provider":"openai-codex","metadata":{"accountId":"a"},"limits":[{"id":"requests","amount":{"used":20,"limit":80,"unit":"requests"}}]},{"provider":"openai-codex","metadata":{"accountId":"b"},"limits":[{"id":"weekly","amount":{"usedFraction":0.7}}]}]}`)
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"omp": entry}}); err != nil {
		t.Fatal(err)
	}
	good := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(good) != 2 || len(good[0].Balances) != 1 || *good[0].Balances[0].Remaining != 60 {
		t.Fatalf("amount reports=%+v", good)
	}
	if err := os.WriteFile(file, []byte(`{"generatedAt":1700000000000,"reports":[],"accountsWithoutUsage":[{"provider":"openai-codex","type":"oauth","accountId":"b","usageAuthRejected":403},{"provider":"openai-codex","type":"oauth","accountId":"c","expires":1699999999999},{"provider":"openai-codex","type":"oauth","accountId":"a","usageAuthRejected":401}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	failed := srv.providerAccountUsage(t.Context(), "omp", true)
	if len(failed) != 3 || failed[0].AccountID != good[1].AccountID || failed[0].LastSuccessful == nil || *failed[0].LastSuccessful.Windows[0].UsedPct != 70 || failed[1].LastSuccessful != nil || failed[2].AccountID != good[0].AccountID || failed[2].LastSuccessful == nil || len(failed[2].LastSuccessful.Balances) != 1 {
		t.Fatalf("cross-account or lost history=%+v", failed)
	}
	cached := srv.providerAccountUsage(t.Context(), "omp", false)
	if !reflect.DeepEqual(failed, cached) {
		t.Fatalf("error state not retained: %+v", cached)
	}
}

func TestHostMuseQuotaRequiresAttachedOwner(t *testing.T) {
	entry, file, log := hostQuotaFixture(t, `{"usage":{"tier":"Pro","observedAtMs":1700000000000,"window":{"usedPercent":25,"resetsAtMs":1700018000000,"windowDurationMins":300},"weekly":{"usedPercent":40,"resetsAtMs":1700604800000}}}`)
	srv := newIsolatedTestServer(t, t.TempDir())
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"muse": entry}}); err != nil {
		t.Fatal(err)
	}
	// No attached owner: neither listing nor explicit refresh starts a process.
	if reports := srv.providerAccountUsage(t.Context(), "muse", false); len(reports) != 1 || reports[0].Status != "not_fetched" {
		t.Fatalf("initial reports=%+v", reports)
	}
	srv.providerAccountUsage(t.Context(), "muse", true)
	if calls := hostQuotaCalls(t, log); calls != "" {
		t.Fatalf("unattached refresh launched Muse: %s", calls)
	}
	rec := store.AgentRecord{ID: "muse-a", Provider: "muse", Cwd: srv.homeDir}
	session, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "muse", ProviderConfig: entry, Cwd: rec.Cwd, Env: srv.agentEnv(rec)})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	srv.mu.Lock()
	srv.agents[rec.ID] = &managedPi{record: rec, session: session}
	srv.mu.Unlock()
	secondRecord := store.AgentRecord{ID: "muse-b", Provider: "muse", Cwd: srv.homeDir}
	secondSession, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "muse", ProviderConfig: entry, Cwd: secondRecord.Cwd, Env: srv.agentEnv(secondRecord)})
	if err != nil {
		t.Fatal(err)
	}
	defer secondSession.Close()
	srv.mu.Lock()
	srv.agents[secondRecord.ID] = &managedPi{record: secondRecord, session: secondSession}
	srv.agents["cold-muse"] = &managedPi{record: store.AgentRecord{ID: "cold-muse", Provider: "muse", Cwd: srv.homeDir}}
	srv.mu.Unlock()
	before := hostQuotaCalls(t, log)
	srv.providerAccountUsage(t.Context(), "muse", false)
	if hostQuotaCalls(t, log) != before {
		t.Fatal("list read the native peer")
	}
	reports := srv.providerAccountUsage(t.Context(), "muse", true)
	if len(reports) != 2 || reports[0].Status != "available" || reports[0].AgentID != rec.ID || *reports[0].Windows[0].UsedPct != 25 || reports[1].AgentID != secondRecord.ID || reports[0].AccountID == reports[1].AccountID {
		t.Fatalf("attached quota=%+v", reports)
	}
	if session.Status() != "idle" || len(session.Timeline()) != 0 {
		t.Fatal("quota woke agent")
	}
	if err := os.WriteFile(file, []byte(`{"usage":null}`), 0600); err != nil {
		t.Fatal(err)
	}
	failed := srv.providerAccountUsage(t.Context(), "muse", true)
	if len(failed) != 2 || failed[0].Status != "error" || failed[0].LastSuccessful == nil || failed[0].AccountID != reports[0].AccountID || failed[1].LastSuccessful == nil || failed[1].AccountID != reports[1].AccountID {
		t.Fatalf("lost attached last good: %+v", failed)
	}
	if err := secondSession.Close(); err != nil {
		t.Fatal(err)
	}
	replacement, err := providers.StartProviderSession(providers.LaunchConfig{Provider: "muse", ProviderConfig: entry, Cwd: secondRecord.Cwd, Env: srv.agentEnv(secondRecord)})
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	srv.mu.Lock()
	srv.agents[secondRecord.ID] = &managedPi{record: secondRecord, session: replacement}
	srv.mu.Unlock()
	restarted := srv.providerAccountUsage(t.Context(), "muse", true)
	if len(restarted) != 2 || restarted[0].LastSuccessful == nil || restarted[1].LastSuccessful != nil || restarted[1].AccountID == reports[1].AccountID {
		t.Fatalf("replacement inherited old process quota: %+v", restarted)
	}
	entry["env"].(map[string]any)["XDG_CONFIG_HOME"] = filepath.Dir(file) + "-changed"
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"muse": entry}}); err != nil {
		t.Fatal(err)
	}
	before = hostQuotaCalls(t, log)
	stale := srv.providerAccountUsage(t.Context(), "muse", true)
	if len(stale) != 1 || stale[0].Status == "available" || stale[0].LastSuccessful != nil || hostQuotaCalls(t, log) != before {
		t.Fatalf("cross-account read: %+v", stale)
	}
}
