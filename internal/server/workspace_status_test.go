package server

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func strPtr(value string) *string { return &value }

func TestMergeLabelPatchKeepsUnmentionedKeys(t *testing.T) {
	current := map[string]string{
		ParentAgentIDLabel:              "agt_parent",
		"byspace.open-agent-tab.client": "true",
		"team":                          "infra",
	}
	got := mergeLabelPatch(current, map[string]string{"team": "platform"})
	if got[ParentAgentIDLabel] != "agt_parent" {
		t.Fatalf("the parent link was dropped: %+v", got)
	}
	if got["byspace.open-agent-tab.client"] != "true" {
		t.Fatalf("the open-tab marker was dropped: %+v", got)
	}
	if got["team"] != "platform" {
		t.Fatalf("the patch did not win: %+v", got)
	}
	if len(current) != 3 || current["team"] != "infra" {
		t.Fatalf("the source map was mutated: %+v", current)
	}
}

func TestMergeLabelPatchDeletesWithEmptyValue(t *testing.T) {
	got := mergeLabelPatch(
		map[string]string{ParentAgentIDLabel: "agt_parent", "team": "infra"},
		map[string]string{ParentAgentIDLabel: ""},
	)
	if _, present := got[ParentAgentIDLabel]; present {
		t.Fatalf("an empty value did not delete the key: %+v", got)
	}
	if got["team"] != "infra" {
		t.Fatalf("an unrelated key was dropped: %+v", got)
	}
}

func TestDeriveAgentStateBucketFollowsPriority(t *testing.T) {
	cases := []struct {
		name    string
		record  store.AgentRecord
		pending int
		want    string
	}{
		{"running", store.AgentRecord{LastStatus: "running"}, 0, bucketRunning},
		{"permission wins over running", store.AgentRecord{LastStatus: "running"}, 1, bucketNeedsInput},
		{"permission reason", store.AgentRecord{LastStatus: "idle", AttentionReason: strPtr("permission")}, 0, bucketNeedsInput},
		{"error", store.AgentRecord{LastStatus: "error"}, 0, bucketFailed},
		{"error reason", store.AgentRecord{LastStatus: "idle", AttentionReason: strPtr("error")}, 0, bucketFailed},
		{"attention", store.AgentRecord{LastStatus: "idle", RequiresAttention: true, AttentionReason: strPtr("finished")}, 0, bucketAttention},
		{"idle", store.AgentRecord{LastStatus: "idle"}, 0, bucketDone},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := deriveAgentStateBucket(testCase.record, testCase.pending); got != testCase.want {
				t.Fatalf("bucket = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestWorkspaceStateBucketPriorityOrdersAsTheSidebarDoes(t *testing.T) {
	order := []string{bucketNeedsInput, bucketFailed, bucketRunning, bucketAttention, bucketDone}
	for i := 1; i < len(order); i++ {
		if workspaceStateBucketPriority(order[i-1]) >= workspaceStateBucketPriority(order[i]) {
			t.Fatalf("%q is not prioritised over %q", order[i-1], order[i])
		}
	}
	if got := workspaceStateBucketPriority("nonsense"); got != workspaceStateBucketPriority(bucketDone) {
		t.Fatalf("an unknown bucket ranked %d; it must sit with done", got)
	}
}

func TestPendingInitialAgentSurvivesIdleBroadcast(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	const workspaceID = "wks_pending_init"

	srv.markPendingInitialAgent(workspaceID)
	if got := srv.workspaceStatus(workspaceID); got != bucketRunning {
		t.Fatalf("status while awaiting initial agent = %q, want %q", got, bucketRunning)
	}

	// Intermediate idle agent broadcasts (e.g. provisional title before turn start) must keep the
	// pending guard armed so the workspace does not flash under Done before the first turn begins.
	srv.broadcastAgentUpdate(store.AgentRecord{
		ID:          "agt_pending_init",
		WorkspaceID: workspaceID,
		LastStatus:  "idle",
	})
	if got := srv.workspaceStatus(workspaceID); got != bucketRunning {
		t.Fatalf("status after idle agent broadcast = %q, want %q", got, bucketRunning)
	}

	// Once the initial agent actively starts (or raises attention/archives), clear the pending guard.
	srv.broadcastAgentUpdate(store.AgentRecord{
		ID:          "agt_pending_init",
		WorkspaceID: workspaceID,
		LastStatus:  "running",
	})
	srv.mu.Lock()
	_, stillPending := srv.pendingInitialAgentDeadlines[workspaceID]
	srv.mu.Unlock()
	if stillPending {
		t.Fatalf("pending initial-agent guard remained armed after running agent broadcast")
	}
}

func TestWorkspaceStatusMetadataIncludesActivityAndTransitionTime(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	prj, ws, err := srv.store.EnsureWorkspaceForCwd(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const activityTs = "2026-06-15T10:30:00Z"
	if err := srv.store.UpsertAgent(store.AgentRecord{
		ID:             "agt_meta_1",
		Provider:       "mock",
		Cwd:            ws.Cwd,
		WorkspaceID:    ws.WorkspaceID,
		CreatedAt:      activityTs,
		UpdatedAt:      activityTs,
		LastActivityAt: activityTs,
		LastStatus:     "idle",
	}); err != nil {
		t.Fatal(err)
	}
	srv.refreshWorkspaceStatusBuckets()

	desc := srv.workspaceDescriptor(ws, prj)
	if desc["status"] != bucketDone {
		t.Fatalf("status = %v, want %q", desc["status"], bucketDone)
	}
	if desc["activityAt"] != activityTs {
		t.Fatalf("activityAt = %v, want %q", desc["activityAt"], activityTs)
	}
	if desc["statusEnteredAt"] == nil || desc["statusEnteredAt"] == "" {
		t.Fatalf("statusEnteredAt should be populated after agent state computation, got %v", desc["statusEnteredAt"])
	}
}
