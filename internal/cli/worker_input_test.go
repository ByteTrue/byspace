package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type workerCLI struct {
	agentCLI
	parent string
}

func newWorkerCLI(t *testing.T) workerCLI {
	t.Helper()
	t.Setenv("BYSPACE_NODE_ENV", "development")
	repo := placementRepo(t)
	parent := placementCLI(t, "run", "--cwd", repo, "--provider", "pi", "-d", "coordinate")
	placementCLI(t, "wait", parent)
	c := workerCLI{agentCLI: agentCLI{addr: os.Getenv("BYSPACE_HOST")}, parent: parent}
	c.id = strings.TrimSpace(c.asParent(t, 0, "run -d --provider mock --mode load-test --model ten-second-stream emit synthetic notification"))
	c.run(t, 0, "wait", c.id)
	c.waitForParentNotification(t, 1)
	return c
}

// Waiting for a child does not wait for the online parent's separate notification turn.
func (c workerCLI) waitForParentNotification(t *testing.T, count int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs := c.run(t, 0, "logs", "--json", "--tail", "20", c.parent)
		if strings.Count(logs, "Received: Agent "+c.id+" (") == count {
			c.run(t, 0, "wait", "--timeout", "5000", c.parent)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("parent did not receive completion for %s: %s", c.id, logs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Execute inside the Pi fixture so the CLI uses the daemon-issued Agent identity.
func (c workerCLI) asParent(t *testing.T, want int, command string) string {
	t.Helper()
	c.run(t, 0, "send", "--wait", c.parent, "cli "+command)
	data, err := os.ReadFile(filepath.Join(os.Getenv("BYSPACE_HOME"), "cli-result.json"))
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Code   int
		Output string
	}
	if err := json.Unmarshal(data, &result); err != nil || result.Code != want {
		t.Fatalf("parent %s: want exit %d, got %s (%v)", command, want, data, err)
	}
	return result.Output
}

func TestWorkerQuestionAnsweredByUser(t *testing.T) {
	c := newWorkerCLI(t)
	c.json(t, 1, "send", "--wait", "only macOS, emit synthetic question")
	info := c.json(t, 0, "inspect")
	id := info["pendingPermissions"].([]any)[0].(map[string]any)["id"].(string)
	placementCLI(t, "permit", "allow", c.id, id, "arm64")
	c.waitForParentNotification(t, 2)
	var got struct {
		Labels             map[string]string
		PendingPermissions []any
		RecentInputs       []struct {
			RequestID, Behavior, ActorAgentID, MessageID, Text string
			Answers                                            map[string]string
		}
	}
	raw := c.asParent(t, 0, "inspect --json "+c.id)
	if err := json.Unmarshal([]byte(raw), &got); err != nil || len(got.PendingPermissions) != 0 || got.Labels["byspace.parent-agent-id"] != c.parent || len(got.RecentInputs) != 2 {
		t.Fatalf("missing resolved input or parent: %v %s", err, raw)
	}
	message, answer := got.RecentInputs[0], got.RecentInputs[1]
	if message.Text != "only macOS, emit synthetic question" || message.ActorAgentID != "" || message.MessageID == "" {
		t.Fatalf("missing direct correction: %+v", message)
	}
	if answer.RequestID != id || answer.Behavior != "allow" || answer.Answers["Answer"] != "arm64" || answer.ActorAgentID != "" {
		t.Fatalf("user answer: %+v", answer)
	}
}

func TestWorkerMissingDetachFails(t *testing.T) {
	c := newAgentCLI(t)
	c.run(t, 1, "detach", "absent")
}

func TestWorkerDetachSurvivesNextTurn(t *testing.T) {
	c := newWorkerCLI(t)
	if got := c.json(t, 0, "detach"); got["detached"] != true || got["agentId"] != c.id {
		t.Fatal(got)
	}
	c.json(t, 0, "send", "--wait", "emit synthetic notification")
	got := c.json(t, 0, "inspect")
	if got["labels"].(map[string]any)["byspace.parent-agent-id"] != nil || got["state"] != "completed" {
		t.Fatalf("reattached after late work: %v", got["labels"])
	}
}

func TestWorkerPiConfirmationRequiresUser(t *testing.T) {
	c := newWorkerCLI(t)
	c.id = strings.TrimSpace(c.asParent(t, 0, "run -d --provider pi confirm release"))
	if got := c.json(t, 1, "wait", "--timeout", "3000"); got["state"] != "waiting_approval" {
		t.Fatalf("Pi confirmation: %v", got["state"])
	}
	pending := c.json(t, 0, "inspect")["pendingPermissions"].([]any)
	id := pending[0].(map[string]any)["id"].(string)
	if id == "" || id == "release" {
		t.Fatal("expected an opaque confirmation handle")
	}
	denied := c.asParent(t, 1, "permit allow "+c.id+" "+id+" Yes")
	if !strings.Contains(denied, "user") {
		t.Fatal("parent did not reach the user-only confirmation check")
	}
	placementCLI(t, "permit", "allow", c.id, id, "No")
	c.run(t, 0, "wait", "--timeout", "3000", c.id)
	info := c.json(t, 0, "inspect")
	inputs := info["recentInputs"].([]any)
	if len(inputs) != 1 || inputs[0].(map[string]any)["answers"].(map[string]any)["Answer"] != "No" {
		t.Fatalf("Pi confirmation should carry only the user's answer: %v", inputs)
	}
}

func TestWorkerTechnicalAnswer(t *testing.T) {
	c := newWorkerCLI(t)
	c.json(t, 1, "send", "--wait", "emit synthetic question")
	info := c.json(t, 0, "inspect")
	id := info["pendingPermissions"].([]any)[0].(map[string]any)["id"].(string)
	c.asParent(t, 0, "permit allow "+c.id+" "+id+" arm64-per-build-file")
	got := c.json(t, 0, "inspect")
	rows := got["recentInputs"].([]any)
	answer := rows[len(rows)-1].(map[string]any)
	if answer["actorAgentId"] != c.parent || answer["requestId"] != id || len(got["pendingPermissions"].([]any)) != 0 {
		t.Fatalf("technical answer: %v", got)
	}
}

func TestWorkerApprovalRequiresUser(t *testing.T) {
	c := newWorkerCLI(t)
	c.json(t, 1, "send", "--wait", "emit synthetic plan approval")
	info := c.json(t, 0, "inspect")
	pending := info["pendingPermissions"].([]any)
	id := pending[0].(map[string]any)["id"].(string)
	denied := c.asParent(t, 1, "permit allow "+c.id+" "+id)
	if !strings.Contains(denied, "user") || c.json(t, 0, "inspect")["state"] != "waiting_approval" {
		t.Fatalf("parent could decide for user: %s", denied)
	}
}
