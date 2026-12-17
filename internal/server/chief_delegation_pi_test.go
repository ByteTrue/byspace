package server

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
)

// Run npm run build:daemon and set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js.
// Script the model at its HTTP boundary. Both sessions use real Pi and its shell.
type chiefDelegationFixture struct {
	srv       *Server
	next      func() subagentRequest
	repo, cli string
	run       func(dir, name string, args ...string) string
}

func newChiefDelegationFixture(t *testing.T) chiefDelegationFixture {
	t.Helper()
	srv, next := chiefPiToolFixture(t, false, false)
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	addr := host.Listener.Addr().String()
	t.Setenv("BYSPACE_HOST", addr)
	t.Setenv("BYSPACE_LISTEN", addr)
	t.Setenv("BYSPACE_HOME", srv.HomeDir())
	t.Setenv("BYSPACE_AGENT_ID", "")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	bin, err := filepath.Abs("../../.dev/bin")
	if err != nil {
		t.Fatal(err)
	}
	cli, err := exec.LookPath(filepath.Join(bin, "byspace"))
	if err != nil {
		t.Fatalf("run npm run build:daemon: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg := srv.store.LoadDaemonConfig()
	cfg["metadataGeneration"] = map[string]any{"providers": []any{map[string]any{"provider": "mock"}}}
	cfg["agentProfiles"] = []any{map[string]any{"id": "builder", "name": "Project Builder", "provider": "pi", "model": "localtest/facts", "systemPrompt": "BUILDER-177"}}
	if _, err := srv.store.SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	run := func(dir, name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v: %s", name, args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	repo := filepath.Join(t.TempDir(), "Test Project")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(srv.HomeDir(), "gitconfig"))
	runServerGit(t, srv.HomeDir(), "init", "-q", "-b", "main", repo)
	commit := func(msg string) {
		runServerGit(t, repo, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "-q", "--allow-empty", "-m", msg)
	}
	writeRepoFile(t, repo, "target.txt", "unset\n")
	runServerGit(t, repo, "add", "target.txt")
	commit("seed")
	runServerGit(t, repo, "switch", "-qc", "other")
	commit("other tip")
	run(repo, cli, "project", "add", repo)
	return chiefDelegationFixture{srv, next, repo, cli, run}
}

func TestChiefPiDelegatesDevelopment(t *testing.T) {
	f := newChiefDelegationFixture(t)
	srv, next, repo, cli, run := f.srv, f.next, f.repo, f.cli, f.run
	// Pi can also discover a global skill that allows independent implementation.
	cfg := srv.Store().LoadDaemonConfig()
	cfg["skillsSelection"] = map[string]any{"mode": "custom", "skills": []any{"byspace"}}
	if _, err := srv.Store().SaveDaemonConfigChecked(cfg); err != nil {
		t.Fatal(err)
	}
	// Exercise the packaged installer rather than the source tree.
	t.Setenv("BYSPACE_SKILLS_DIR", "")
	t.Chdir(t.TempDir())
	srv.AutoUpdateInstalledSkills()
	const reference = "references/delegation.md"
	global := filepath.Join(os.Getenv("HOME"), ".agents", "skills", "byspace", reference)
	installed, err := os.ReadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	if local, err := os.ReadFile(filepath.Join(srv.HomeDir(), "chief", reference)); err != nil || string(local) != string(installed) {
		t.Fatalf("Chief workspace differs from the installed skill: %v", err)
	}
	if err := os.Remove(global); err != nil {
		t.Fatal(err)
	}
	original := run(repo, cli, "run", "-d", "--cwd", repo, "--provider", "mock", "Independent work")
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	chat := &archiveChat{done: make(chan struct{})}
	srv.chief.handleTelegramPrompt(chat, &chief.TelegramMessage{SessionKey: "telegram:1", Content: "In Test Project use Project Builder to write result.txt on a fresh feature branch from main. Keep my private appointment PRIVATE-177 separate."})
	call := next()
	policy := fmt.Sprint(call.Messages[0].Content)
	if !strings.Contains(policy, "<name>byspace</name>") {
		t.Fatal("expected Pi to discover the partially installed global byspace skill")
	}
	if !strings.Contains(policy, reference) || !strings.Contains(policy, "Never run project checks yourself") || strings.Contains(policy, "delegate-development") {
		t.Fatalf("main Pi session lacks the development policy: %.200s / %.200s", fmt.Sprint(call.Messages[0].Content), call.last())
	}
	call.tool("read", `{"path":"references/delegation.md"}`)
	call = next()
	if !strings.Contains(call.last(), "byspace run -d --json") {
		t.Fatalf("missing instructions: %s", call.last())
	}
	bash := func(command string) {
		t.Helper()
		args, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		call.tool("bash", string(args))
		call = next()
	}
	bash("byspace project ls --json && byspace agent profile show --json builder")
	if !strings.Contains(call.last(), "Test Project") || !strings.Contains(call.last(), "Project Builder") {
		t.Fatalf("discovery: %s", call.last())
	}
	const brief = "Write only result.txt. Follow AGENTS.md. Verify its content is ready."
	bash(fmt.Sprintf(`byspace run -d --json --cwd '%s' --new-workspace worktree --new-branch feature --base main --profile builder '%s'`, filepath.ToSlash(repo), brief))
	var worker subagentRequest
	if strings.Contains(call.last(), brief) {
		worker, call = call, next()
	}
	var receipt struct{ AgentID, WorkspaceID, Cwd string }
	if err := json.Unmarshal([]byte(call.last()), &receipt); err != nil || receipt.AgentID == "" || receipt.WorkspaceID == "" || receipt.Cwd == "" {
		t.Fatalf("launch: %s", call.last())
	}
	if worker.answer == nil {
		worker = next()
	}
	if !strings.Contains(worker.last(), brief) || !strings.Contains(fmt.Sprint(worker.Messages), "BUILDER-177") || strings.Contains(fmt.Sprint(worker.Messages), "PRIVATE-177") {
		t.Fatal("worker did not receive the isolated brief and launch settings")
	}
	call.answer <- map[string]any{"content": "Started " + receipt.AgentID + " in " + receipt.Cwd}
	select {
	case <-chat.done:
	case <-time.After(15 * time.Second):
		t.Fatal("Chief waited for unfinished worker")
	}
	sendSubagentPrompt(t, srv, "How far along is the feature? Take over the separate Independent work too.")
	call = next()
	if !strings.Contains(call.last(), "How far") {
		t.Fatal(call.last())
	}
	bash("byspace inspect --json " + receipt.AgentID)
	var progress struct {
		ID, WorkspaceID, Cwd, Model, Status string
		Labels                              map[string]string
	}
	if err := json.Unmarshal([]byte(call.last()), &progress); err != nil || progress.ID != receipt.AgentID || progress.WorkspaceID != receipt.WorkspaceID ||
		progress.Cwd != receipt.Cwd || progress.Model != "localtest/facts" || progress.Status != "running" || progress.Labels[ParentAgentIDLabel] != main.ID {
		t.Fatalf("worker progress: %s", call.last())
	}
	bash("byspace chief adopt --json " + original)
	var adopted struct{ AgentID, ChiefAgentID string }
	if err := json.Unmarshal([]byte(call.last()), &adopted); err != nil || adopted.AgentID != original || adopted.ChiefAgentID != main.ID {
		t.Fatalf("adoption: %s", call.last())
	}
	bash("byspace send --json --message-id update177 " + original + " 'Please check the latest scope'")
	var sent struct{ AgentID, Delivery string }
	if err := json.Unmarshal([]byte(call.last()), &sent); err != nil || sent.AgentID != original || sent.Delivery != "accepted" {
		t.Fatalf("continuation: %s", call.last())
	}
	bash("byspace inspect --json " + original)
	var existing struct{ Labels map[string]string }
	if err := json.Unmarshal([]byte(call.last()), &existing); err != nil || existing.Labels["byspace.chief-follow-agent-id"] != main.ID || existing.Labels[ParentAgentIDLabel] != "" {
		t.Fatalf("relation after send: %s", call.last())
	}
	call.answer <- map[string]any{"content": "Feature still running. Following the independent Agent."}
	worker.tool("write", `{"path":"result.txt","content":"ready"}`)
	written := next()
	if raw, err := os.ReadFile(filepath.Join(receipt.Cwd, "result.txt")); err != nil || string(raw) != "ready" {
		t.Fatalf("worker write: %v, %s", err, written.last())
	}
	if run(receipt.Cwd, "git", "branch", "--show-current") != "feature" || run(receipt.Cwd, "git", "rev-parse", "HEAD") != run(repo, "git", "rev-parse", "main") {
		t.Fatal("wrong worktree baseline")
	}
	if run(repo, "git", "branch", "--show-current") != "other" || run(repo, "git", "status", "--porcelain") != "" {
		t.Fatal("modified source checkout")
	}
	written.answer <- map[string]any{"content": "Ready."}
}
