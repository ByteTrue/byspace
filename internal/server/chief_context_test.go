package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/store"
)

const (
	chiefContextStart = "<!-- BYCHIEF:CONTEXT:START -->"
	chiefContextEnd   = "<!-- BYCHIEF:CONTEXT:END -->"
)

func chiefTriggerMessage(t *testing.T, srv *Server, action string) string {
	t.Helper()
	sink := &recordingSink{}
	raw, err := json.Marshal(map[string]any{"requestId": "req_" + action, "action": action})
	if err != nil {
		t.Fatal(err)
	}
	srv.handleChiefTrigger(context.Background(), sink, raw)
	for _, frame := range decodeRecordedMessages(t, sink) {
		msg, _ := frame["message"].(map[string]any)
		if msg["type"] != "chief.trigger.response" {
			continue
		}
		payload, _ := msg["payload"].(map[string]any)
		if accepted, _ := payload["accepted"].(bool); !accepted {
			t.Fatalf("%s was rejected: %v", action, payload["error"])
		}
		text, _ := payload["message"].(string)
		return text
	}
	t.Fatalf("no chief.trigger.response for %s", action)
	return ""
}

func readChiefContextRegion(t *testing.T, wsDir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(wsDir, "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	agents := string(raw)
	start := strings.Index(agents, chiefContextStart)
	end := strings.Index(agents, chiefContextEnd)
	if start < 0 || end < start {
		t.Fatalf("AGENTS.md has no context region:\n%s", agents)
	}
	return agents[start:end]
}

func TestChiefWorkspaceContextRegionThroughTheDaemon(t *testing.T) {
	srv := newTestServer(t, t.TempDir())
	srv.chief = newChiefBridge(srv)
	srv.chief.Start()
	defer srv.chief.Close()

	wsDir := filepath.Join(srv.homeDir, "chief")
	region := readChiefContextRegion(t, wsDir)

	ordered := []string{"## Runtime", "## SOUL.md", "# Tool Usage Notes", "# Skills"}
	last := -1
	for _, needle := range ordered {
		idx := strings.Index(region, needle)
		if idx < 0 {
			t.Fatalf("fresh region is missing %q:\n%s", needle, region)
		}
		if idx <= last {
			t.Fatalf("%q is out of order in the fresh region:\n%s", needle, region)
		}
		last = idx
	}
	if strings.Contains(region, "## USER.md") {
		t.Errorf("the bundled user profile must stay out of the fresh region:\n%s", region)
	}
	if strings.Contains(region, "# Long-term Memory") {
		t.Errorf("the bundled long-term memory must stay out of the fresh region:\n%s", region)
	}

	if msg := chiefTriggerMessage(t, srv, "sync_context"); !strings.Contains(msg, "already up to date") {
		t.Fatalf("a sync of unchanged files must report no change, got %q", msg)
	}

	if err := os.WriteFile(filepath.Join(wsDir, "USER.md"), []byte("# User Profile\n\nThe user lives in Berlin.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg := chiefTriggerMessage(t, srv, "sync_context"); !strings.Contains(msg, "synced into AGENTS.md") {
		t.Fatalf("a sync after a profile edit must report a change, got %q", msg)
	}
	if updated := readChiefContextRegion(t, wsDir); !strings.Contains(updated, "## USER.md") || !strings.Contains(updated, "The user lives in Berlin.") {
		t.Errorf("the customised profile is missing from the region:\n%s", updated)
	}

	// The region is the only channel: the agent gets no system prompt on top of it, not even the
	// daemon-wide one that every other agent receives.
	srv.store.SaveDaemonConfig(map[string]any{"appendSystemPrompt": "Answer in one word."})
	mainRec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatalf("EnsureMainAgent failed: %v", err)
	}
	chiefRecords := map[string]store.AgentRecord{
		"main session":       *mainRec,
		"side session":       {ID: "agt_side", Labels: map[string]string{agentlabels.ChiefSessionKeyLabel: "tg:1"}},
		"throwaway session":  {ID: "agt_ephemeral", Labels: map[string]string{agentlabels.ChiefEphemeralSessionLabel: "true"}},
		"archiver session":   {ID: "agt_archiver", Labels: map[string]string{agentlabels.ChiefNoToolsLabel: "true"}},
		"dream session":      {ID: "agt_dream", Labels: map[string]string{agentlabels.ChiefDreamSessionLabel: "true"}},
		"main session again": {ID: "agt_main", Labels: map[string]string{agentlabels.ChiefMainSessionLabel: "true"}},
	}
	for name, rec := range chiefRecords {
		if prompt := srv.systemPromptFor(rec); prompt != "" {
			t.Errorf("the %s must not receive a system prompt: %q", name, prompt)
		}
	}
	if prompt := srv.systemPromptFor(store.AgentRecord{ID: "agt_plain", Labels: map[string]string{"team": "infra"}}); prompt != "Answer in one word." {
		t.Fatalf("an ordinary agent must still receive the daemon-wide prompt, got %q", prompt)
	}
}
