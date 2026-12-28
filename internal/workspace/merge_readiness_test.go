package workspace

import (
	"encoding/json"
	"testing"
)

const readyPR = `{"id":"PR_7","number":7,"state":"OPEN","isDraft":false,"headRefName":"feature","baseRefName":"main","headRefOid":"abc","headRepositoryOwner":{"login":"acme"},"mergeable":"MERGEABLE","isInMergeQueue":false,"isMergeQueueEnabled":false,"autoMergeRequest":null,"mergeStateStatus":"CLEAN","viewerCanEnableAutoMerge":true,"viewerCanDisableAutoMerge":true}`

func TestCheckMergeReadiness(t *testing.T) {
	yes, no := true, false
	status := func(state string) *string { return &state }
	scheduled := json.RawMessage(`{"enabledAt":"2026-01-01T00:00:00Z"}`)
	for _, tc := range []struct {
		name   string
		action prAction
		method string
		change func(*mutationPR)
		want   bool
	}{
		{"merge", mergeNow, "merge", nil, true},
		{"hooks", mergeNow, "rebase", func(p *mutationPR) { p.MergeStateStatus = status("HAS_HOOKS") }, true},
		{"squash", mergeNow, "squash", nil, true},
		{"draft", mergeNow, "merge", func(p *mutationPR) { p.IsDraft = &yes }, false},
		{"conflict", mergeNow, "merge", func(p *mutationPR) { p.Mergeable = "CONFLICTING" }, false},
		{"unknown", mergeNow, "merge", func(p *mutationPR) { p.MergeStateStatus = nil }, false},
		{"behind", mergeNow, "merge", func(p *mutationPR) { p.MergeStateStatus = status("BEHIND") }, false},
		{"blocked", mergeNow, "merge", func(p *mutationPR) { p.MergeStateStatus = status("BLOCKED") }, false},
		{"queued", mergeNow, "merge", func(p *mutationPR) { p.IsInMergeQueue = &yes }, false},
		{"queue enabled", mergeNow, "merge", func(p *mutationPR) { p.IsMergeQueueEnabled = &yes }, false},
		{"queue unknown", mergeNow, "merge", func(p *mutationPR) { p.IsInMergeQueue = nil }, false},
		{"auto active", mergeNow, "merge", func(p *mutationPR) { p.AutoMergeRequest = scheduled }, false},
		{"auto missing", mergeNow, "merge", func(p *mutationPR) { p.AutoMergeRequest = nil }, false},
		{"disabled", mergeNow, "squash", func(p *mutationPR) { p.policy.SquashMergeAllowed = &no }, false},
		{"invalid", mergeNow, "unknown", nil, false},
		{"enable", scheduleMerge, "rebase", func(p *mutationPR) { p.MergeStateStatus = status("BLOCKED") }, true},
		{"ready cannot schedule", scheduleMerge, "merge", nil, false},
		{"viewer denied", scheduleMerge, "merge", func(p *mutationPR) { p.MergeStateStatus = status("BLOCKED"); p.ViewerCanEnableAutoMerge = &no }, false},
		{"policy denied", scheduleMerge, "merge", func(p *mutationPR) { p.MergeStateStatus = status("BLOCKED"); p.policy.AutoMergeAllowed = &no }, false},
		{"cancel", cancelMerge, "", func(p *mutationPR) { p.AutoMergeRequest = scheduled }, true},
		{"cancel inactive", cancelMerge, "", nil, false},
		{"cancel denied", cancelMerge, "", func(p *mutationPR) { p.AutoMergeRequest = scheduled; p.ViewerCanDisableAutoMerge = &no }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pr mutationPR
			if err := json.Unmarshal([]byte(readyPR), &pr); err != nil {
				t.Fatal(err)
			}
			pr.policy = gitHubMergePolicy{MergeCommitAllowed: &yes, RebaseMergeAllowed: &yes, SquashMergeAllowed: &yes, AutoMergeAllowed: &yes}
			if tc.change != nil {
				tc.change(&pr)
			}
			if err := pr.check(tc.action, tc.method); (err == nil) != tc.want {
				t.Errorf("want ready=%v, got %v", tc.want, err)
			}
		})
	}
}
