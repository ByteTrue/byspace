package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/providers"
	"github.com/ByteTrue/byspace/internal/store"
)

func TestCLIUsageSelectsReportsOnExplicitHost(t *testing.T) {
	local := agentCLIDaemon(t, nil)
	remote := agentCLIDaemon(t, nil)
	t.Setenv("BYSPACE_HOST", local.addr)

	remoteID := accessResult(t, remote.addr, 0, "status")["serverId"].(string)
	var reports []providers.AccountUsage
	usageJSON(t, 0, &reports, "--host", remote.addr, "usage", "ls", "--server-id", remoteID, "--json")
	var id string
	for _, report := range reports {
		if report.HostID != remoteID {
			t.Fatalf("report from wrong Host: %+v", report)
		}
		if report.SourceID == "openrouter-host" {
			id = report.ID
		}
	}
	if id == "" {
		t.Fatal("missing OpenRouter report ID")
	}

	var report providers.AccountUsage
	usageJSON(t, 0, &report, "usage", "inspect", id, "--addr", remote.addr, "--json")
	if report.ID != id || report.HostID != remoteID || report.Status != "missing" || len(report.Windows) != 0 {
		t.Fatalf("unconfigured quota must remain missing: %+v", report)
	}
}

func usageJSON(t *testing.T, want int, result any, args ...string) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Main("test", args, &out, &stderr)
	if code != want || stderr.Len() != 0 {
		t.Fatalf("%v: exit %d, stdout %q, stderr %q", args, code, out.String(), stderr.String())
	}
	if err := json.Unmarshal(out.Bytes(), result); err != nil {
		t.Fatalf("%v: %v, stdout %q", args, err, out.String())
	}
}

func TestCLIUsageRefusesSelectorsBeforeDialing(t *testing.T) {
	var requests atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected connection", http.StatusBadRequest)
	}))
	defer peer.Close()
	t.Setenv("BYSPACE_HOST", peer.URL)
	for _, args := range [][]string{
		{"--host", peer.URL, "usage", "ls", "--addr", peer.URL},
		{"usage", "--host", peer.URL, "inspect", "opaque", "--host", peer.URL},
		{"usage", "ls", "--addr", "--host", peer.URL},
		{"usage", "inspect", "opaque", "other"},
		{"usage", "--agent", "agent-A", "inspect", "opaque"},
		{"usage", "inspect", "opaque", "--agent", "agent-A"},
	} {
		var failure map[string]string
		usageJSON(t, 1, &failure, append(args, "--json")...)
		if failure["code"] != "invalid_input" || failure["error"] == "" {
			t.Fatalf("%v: %+v", args, failure)
		}
	}
	if got := requests.Load(); got != 0 || os.Getenv("BYSPACE_HOST") != peer.URL {
		t.Fatalf("conflicting selectors dialed %d times or changed BYSPACE_HOST", got)
	}
}

func TestCLIUsageDistinguishesZeroUnknownUnavailableAndDenied(t *testing.T) {
	fixture := filepath.Join(t.TempDir(), "quota.json")
	writeFixture := func(content string) {
		t.Helper()
		if err := os.WriteFile(fixture, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const account = `{"provider":"openai-codex","metadata":{"accountId":"work-account","email":"work@example.invalid"},"limits":[{"id":"weekly","amount":{"usedFraction":0}}]}`
	writeFixture(`{"reports":[` + account + `]}`)
	config := map[string]any{
		"command": []any{os.Args[0], "-test.run=^TestUsageQuotaProcess$", "--"},
		"env":     map[string]any{"BYSPACE_CLI_USAGE_FIXTURE": fixture},
	}
	target := agentCLIDaemon(t, map[string]any{
		"omp":         config,
		"another-omp": map[string]any{"extends": "omp", "command": config["command"], "env": config["env"]},
	})
	run := func(want int, result any, args ...string) {
		t.Helper()
		usageJSON(t, want, result, append([]string{"usage", "--addr", target.addr, "--json"}, args...)...)
	}
	refresh := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		ws, err := dialDaemonWS(ctx, target.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer ws.CloseNow()
		defer serverInfoByConn.Delete(ws)
		if err := sendSessionReq(ctx, ws, map[string]any{
			"type": "provider.usage.list.request", "sourceId": "omp", "refresh": true, "requestId": "refresh-one",
		}); err != nil {
			t.Fatal(err)
		}
		payload, err := waitSessionResp(ctx, ws, "provider.usage.list.response", "")
		if err != nil {
			t.Fatal(err)
		}
		reports, _ := payload["providers"].([]any)
		if payload["requestId"] != "refresh-one" || len(reports) != 1 {
			t.Fatalf("refresh returned another source: %+v", payload)
		}
		report := reports[0].(map[string]any)
		return report["id"].(string)
	}

	id := refresh()
	if !strings.HasPrefix(id, "omp:") || strings.Contains(id, "work-account") || strings.Contains(id, "example.invalid") {
		t.Fatalf("expected opaque report ID, got %q", id)
	}
	var report providers.AccountUsage
	run(0, &report, "inspect", id)
	if report.Status != "available" || len(report.Windows) != 1 || report.Windows[0].UsedPct == nil || *report.Windows[0].UsedPct != 0 {
		t.Fatalf("measured zero was lost: %+v", report)
	}
	if human := target.run(t, 0, "usage", "inspect", id); !strings.Contains(human, "0% used") || !strings.Contains(human, "Status available") {
		t.Fatalf("human output obscured the measured zero: %q", human)
	}
	var listed []providers.AccountUsage
	run(0, &listed, "list")
	var otherStatus string
	for _, item := range listed {
		if item.SourceID == "another-omp" {
			otherStatus = item.Status
		}
	}
	if otherStatus != "not_fetched" {
		t.Fatalf("unselected account refreshed: %q", otherStatus)
	}

	writeFixture(`{"accountsWithoutUsage":[{"provider":"openai-codex","type":"oauth","accountId":"work-account","email":"work@example.invalid","usageAuthRejected":401}]}`)
	if got := refresh(); got != id {
		t.Fatalf("failure changed report ID: %q -> %q", id, got)
	}
	report = providers.AccountUsage{}
	run(0, &report, "inspect", id)
	if report.Status != "unavailable" || report.Error == nil || !strings.Contains(*report.Error, "authorization rejected (401)") || len(report.Windows) != 0 || report.LastSuccessful == nil || len(report.LastSuccessful.Windows) != 1 || report.LastSuccessful.Windows[0].UsedPct == nil || *report.LastSuccessful.Windows[0].UsedPct != 0 {
		t.Fatalf("unavailable quota was confused with a current zero: %+v", report)
	}
	if human := target.run(t, 0, "usage", "ls"); !strings.Contains(human, "Last successful: weekly: 0% used") {
		t.Fatalf("human output obscured the stale zero: %q", human)
	}

	var failure map[string]string
	run(1, &failure, "inspect", id[:len(id)-1])
	if failure["code"] != "report_not_found" {
		t.Fatal(failure)
	}

	const agentID = "usage-fixture-agent"
	const credential = "usage-fixture-credential"
	home := os.Getenv("BYSPACE_HOME")
	if err := store.New(home).UpsertAgent(store.AgentRecord{ID: agentID, Cwd: t.TempDir(), Provider: "mock"}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "agent-credentials")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(agentID))))
	raw, err := json.Marshal(map[string]string{"agentId": agentID, "tokenHash": fmt.Sprintf("%x", sha256.Sum256([]byte(credential)))})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", credential)
	run(1, &failure, "inspect", id)
	if failure["code"] != "permission_denied" {
		t.Fatal(failure)
	}
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	writeFixture(`{"reports":[` + account + `]}`)
	if got := refresh(); got != id {
		t.Fatalf("recovery changed report ID: %q -> %q", id, got)
	}
	report = providers.AccountUsage{}
	run(0, &report, "inspect", id)
	if report.Status != "available" || report.Error != nil || len(report.Windows) != 1 || report.Windows[0].UsedPct == nil || *report.Windows[0].UsedPct != 0 {
		t.Fatalf("unavailable quota did not recover: %+v", report)
	}
}

func TestUsageQuotaProcess(t *testing.T) {
	if path := os.Getenv("BYSPACE_CLI_USAGE_FIXTURE"); path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(string(data))
		os.Exit(0)
	}
}
