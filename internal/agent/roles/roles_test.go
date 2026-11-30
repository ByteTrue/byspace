package agentroles

import (
	"strings"
	"testing"
)

func TestStripReservedRemovesRoleAndDaemonLabels(t *testing.T) {
	got := StripReserved(map[string]string{
		RoleLabel:                        "chief",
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
		RoleLabel,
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

func TestChiefHasAPrompt(t *testing.T) {
	prompt := SystemPrompt("chief")
	if prompt == "" {
		t.Fatal("chief has no system prompt; the agent is created with no idea what it is")
	}
	for _, want := range []string{
		"You are Chief",
		"## Working model",
		"## Collaboration",
		"Never answer by naming the feature or workspace they should go find",
		"$BYSPACE_HOME/chief",
		"byspace chief cron",
		"byspace chief heartbeat",
		"byspace chief dream",
		"byspace chief memory sync",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt lost %q", want)
		}
	}
}

func TestGetIsCaseInsensitiveAndForgiving(t *testing.T) {
	for _, name := range []string{"chief", "Chief", " CHIEF "} {
		if Get(name) == nil {
			t.Fatalf("%q did not resolve", name)
		}
	}
	if Get("no-such-role") != nil || Get("") != nil || Get("   ") != nil {
		t.Fatal("unknown names must resolve to nil")
	}
	if SystemPrompt("no-such-role") != "" {
		t.Fatal("an unknown role contributes no prompt")
	}
}

func TestNamesListsEveryRole(t *testing.T) {
	names := Names()
	if len(names) != 1 || names[0] != "chief" {
		t.Fatalf("names = %v", names)
	}
}

func TestComposeSystemPromptParts(t *testing.T) {
	if got := ComposeSystemPromptParts(); got != "" {
		t.Fatalf("no parts → %q", got)
	}
	if got := ComposeSystemPromptParts("", "   ", ""); got != "" {
		t.Fatalf("only blanks → %q", got)
	}
	if got := ComposeSystemPromptParts("a", "", "b"); got != "a\n\nb" {
		t.Fatalf("got %q", got)
	}
}
