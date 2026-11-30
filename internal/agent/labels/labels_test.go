package agentlabels

import "testing"

func TestStripReservedRemovesDaemonLabels(t *testing.T) {
	got := StripReserved(map[string]string{
		AutoArchiveLabel:                 "true",
		ChiefMainSessionLabel:            "true",
		ChiefSessionKeyLabel:             "telegram:123",
		"byspace.schedule-id":            "sch_1",
		"byspace.schedule-run":           "run_1",
		"byspace.parent-agent-id":        "agt_parent",
		"byspace.open-agent-tab.client1": "true",
		"team":                           "infra",
	})
	for _, forbidden := range []string{
		AutoArchiveLabel,
		ChiefMainSessionLabel,
		ChiefSessionKeyLabel,
		"byspace.schedule-id",
		"byspace.schedule-run",
	} {
		if _, present := got[forbidden]; present {
			t.Fatalf("reserved label %q survived StripReserved: %+v", forbidden, got)
		}
	}
	if got["byspace.parent-agent-id"] != "agt_parent" {
		t.Fatalf("parent-agent-id was dropped: %+v", got)
	}
	if got["byspace.open-agent-tab.client1"] != "true" {
		t.Fatalf("open-agent-tab label was dropped: %+v", got)
	}
	if got["team"] != "infra" {
		t.Fatalf("an ordinary label was dropped: %+v", got)
	}
	if got := StripReserved(nil); got == nil || len(got) != 0 {
		t.Fatalf("nil labels → %v", got)
	}
}
