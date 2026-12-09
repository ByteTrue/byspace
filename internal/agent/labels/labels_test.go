package agentlabels

import "testing"

// The Dream marker is daemon-owned like the other Chief markers: a client must not be able to
// put its own session under the Dream write policy by labelling it.
func TestDreamSessionLabelIsReserved(t *testing.T) {
	if !IsReservedLabel(ChiefDreamSessionLabel) {
		t.Fatal("the Dream session marker is not reserved")
	}
	if !IsReservedLabel(" BYSPACE.CHIEF-DREAM ") {
		t.Fatal("the Dream session marker is not reserved when a client spells it differently")
	}
	if _, present := StripReserved(map[string]string{ChiefDreamSessionLabel: "true"})[ChiefDreamSessionLabel]; present {
		t.Fatal("a client could label its own session as a Dream run")
	}
}

// Every Chief session is recognised by its own marker, and nothing else is: a prompt the daemon
// layers on top of a Chief session would be an instruction the workspace files do not carry.
func TestIsChiefSessionCoversEveryChiefMarker(t *testing.T) {
	chief := []map[string]string{
		{ChiefMainSessionLabel: "true"},
		{ChiefMainSessionLabel: "1"},
		{ChiefSessionKeyLabel: "tg:1"},
		{ChiefEphemeralSessionLabel: "true"},
		{ChiefNoToolsLabel: "true"},
		{ChiefDreamSessionLabel: "true"},
		{ChiefDreamSessionLabel: " TRUE "},
	}
	for _, labels := range chief {
		if !IsChiefSession(labels) {
			t.Fatalf("a Chief session was not recognised: %+v", labels)
		}
	}
	ordinary := []map[string]string{
		nil,
		{},
		{"team": "infra"},
		{ChiefMainSessionLabel: "false"},
		{ChiefEphemeralSessionLabel: "false"},
		{ChiefSessionKeyLabel: "  "},
		{"byspace.chief-main-session": "true"}, // a look-alike key is not the reserved one
	}
	for _, labels := range ordinary {
		if IsChiefSession(labels) {
			t.Fatalf("an ordinary agent was taken for a Chief session: %+v", labels)
		}
	}
}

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
