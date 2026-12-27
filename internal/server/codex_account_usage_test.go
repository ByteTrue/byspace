package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/providers"
)

type observedQuotaSession struct {
	*idleStubSession
	report providers.AccountUsage
}

func (s *observedQuotaSession) AccountUsage() providers.AccountUsage { return s.report }

func TestCodexAccountUsageSettingsContractKeepsNativeSessionsSeparate(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	forbidProviderLaunch(t, srv)
	if reports := srv.providerAccountUsage(t.Context(), "codex", false); len(reports) != 1 || reports[0].Provider != "codex" || reports[0].Status != "missing" || len(reports[0].Windows) != 0 {
		t.Fatalf("unobserved Codex = %+v", reports)
	}
	for _, id := range []string{"agent_account_a", "agent_account_b"} {
		rec := coldAgent(t, srv, id, "codex")
		srv.agents[id] = &managedAgent{record: rec, session: &observedQuotaSession{idleStubSession: &idleStubSession{}, report: providers.AccountUsage{Provider: "codex", Status: "available", Windows: []providers.AccountUsageWindow{{ID: id, Label: id}}}}}
	}
	reports := srv.providerAccountUsage(t.Context(), "codex", false)
	if len(reports) != 2 {
		t.Fatalf("reports = %+v", reports)
	}
	for _, report := range reports {
		if report.AgentID == "" || len(report.Windows) != 1 || report.Windows[0].ID != report.AgentID {
			t.Fatalf("joined accounts: %+v", report)
		}
	}
	sink := &recordingSink{}
	srv.handleSessionMessage(t.Context(), sink, request(t, map[string]any{"type": "provider.usage.list.request", "sourceId": "codex", "requestId": "quota"}))
	payload := responsePayload(t, sink)
	wireReports, ok := payload["providers"].([]any)
	if !ok || len(wireReports) != 2 || payload["requestId"] != "quota" {
		t.Fatalf("settings response = %+v", payload)
	}
	for _, raw := range wireReports {
		report := raw.(map[string]any)
		if report["sourceLabel"] != report["agentId"] || report["providerId"] != "codex" {
			t.Fatalf("lost source identity: %+v", report)
		}
	}
}
