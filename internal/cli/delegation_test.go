package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/store"
)

func TestOrdinaryAgentImplementsAndDelegatesReview(t *testing.T) {
	repo := placementRepo(t)
	if _, err := store.New(os.Getenv("BYSPACE_HOME")).SaveDaemonConfigChecked(map[string]any{
		"agentProfiles": []any{map[string]any{"id": "review", "name": "Reviewer", "provider": "pi"}},
	}); err != nil {
		t.Fatal(err)
	}
	var author placementReceipt
	out := placementCLI(t, "run", "-d", "--json", "--provider", "pi", "--cwd", repo,
		"--new-workspace", "worktree", "--new-branch", "limits", "--base", "main", "implement limit")
	if err := json.Unmarshal([]byte(out), &author); err != nil || author.AgentID == "" || author.WorkspaceID == "" || author.Cwd == "" {
		t.Fatalf("launch: %s (%v)", out, err)
	}
	placementCLI(t, "wait", "--timeout", "5000", author.AgentID)
	if placementGit(t, author.Cwd, "rev-parse", "HEAD") != placementGit(t, repo, "rev-parse", "main") || placementGit(t, author.Cwd, "branch", "--show-current") != "limits" {
		t.Fatalf("wrong branch or base in %s", author.Cwd)
	}
	code, err := os.ReadFile(filepath.Join(author.Cwd, "limit.go"))
	if err != nil || !strings.Contains(string(code), "n < 10") {
		t.Fatalf("author change: %q (%v)", code, err)
	}

	c := workerCLI{agentCLI: agentCLI{addr: os.Getenv("BYSPACE_HOST")}, parent: author.AgentID}
	var profiles []struct{ ID, Name string }
	out = c.asParent(t, 0, "agent profile ls --json")
	if err := json.Unmarshal([]byte(out), &profiles); err != nil || len(profiles) != 1 || profiles[0].Name != "Reviewer" {
		t.Fatalf("profiles: %s (%v)", out, err)
	}
	var profile struct{ ID, Provider string }
	out = c.asParent(t, 0, "agent profile show --json "+profiles[0].ID)
	if err := json.Unmarshal([]byte(out), &profile); err != nil || profile.ID != "review" || profile.Provider != "pi" {
		t.Fatalf("review profile: %s (%v)", out, err)
	}
	var reviewer placementReceipt
	out = c.asParent(t, 0, "run -d --json --workspace "+author.WorkspaceID+" --profile "+profile.ID+" review limit")
	if err := json.Unmarshal([]byte(out), &reviewer); err != nil || reviewer.AgentID == "" || reviewer.WorkspaceID != author.WorkspaceID || reviewer.Cwd != author.Cwd {
		t.Fatalf("review placement: %s (%v)", out, err)
	}
	c.id = reviewer.AgentID
	if state := c.json(t, 1, "wait", "--timeout", "5000")["state"]; state != "waiting_input" {
		t.Fatalf("expected a technical question, got %v", state)
	}
	var info struct {
		Labels             map[string]string
		PendingPermissions []struct{ ID string }
	}
	out = c.asParent(t, 0, "inspect --json "+c.id)
	if err := json.Unmarshal([]byte(out), &info); err != nil || info.Labels["byspace.parent-agent-id"] != author.AgentID || len(info.PendingPermissions) != 1 {
		t.Fatalf("review question: %s (%v)", out, err)
	}
	c.asParent(t, 0, "permit allow "+c.id+" "+info.PendingPermissions[0].ID+" inclusive-per-spec")
	c.waitForParentNotification(t, 1)
	c.asParent(t, 0, "wait --json --timeout 5000 "+c.id)
	logs := c.asParent(t, 0, "logs --json --tail 20 "+c.id)
	if !json.Valid([]byte(logs)) || !strings.Contains(logs, "excludes 10") {
		t.Fatalf("review feedback missing: %s", logs)
	}
}
