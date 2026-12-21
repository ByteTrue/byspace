package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"github.com/ByteTrue/byspace/internal/server"
)

// A Pi RPC fixture writes its agent ID relative to the provider process's actual
// working directory. A correct workspace ID alone cannot prove placement.
func runPlacementProvider() int {
	in := json.NewDecoder(os.Stdin)
	for {
		var req struct{ ID, Type, Message, Value string }
		if err := in.Decode(&req); err != nil {
			return 0
		}
		if id, delegate := strings.CutPrefix(req.Message, "delegate "); req.Type == "prompt" && delegate {
			// Use the daemon-supplied agent identity and address for this CLI call.
			var receipt bytes.Buffer
			Main("test", []string{"run", "-d", "--json", "--provider", "pi", "--workspace", id, "write artifact"}, &receipt, &receipt)
			if err := os.WriteFile(filepath.Join(os.Getenv("BYSPACE_HOME"), "receipt.json"), receipt.Bytes(), 0600); err != nil {
				return 1
			}
		}
		if args, ok := strings.CutPrefix(req.Message, "cli "); req.Type == "prompt" && ok {
			var output bytes.Buffer
			code := Main("test", strings.Fields(args), &output, &output)
			result, _ := json.Marshal(struct {
				Code   int
				Output string
			}{code, output.String()})
			if err := os.WriteFile(filepath.Join(os.Getenv("BYSPACE_HOME"), "cli-result.json"), result, 0600); err != nil {
				return 1
			}
		}
		if req.Type == "prompt" && req.Message == "write artifact" {
			if err := os.WriteFile("worker.txt", []byte(os.Getenv("BYSPACE_AGENT_ID")), 0600); err != nil {
				return 1
			}
		}
		fmt.Printf(`{"type":"response","id":%q,"command":%q,"success":true,"data":{}}`+"\n", req.ID, req.Type)
		if req.Type == "prompt" {
			fmt.Println(`{"type":"agent_start"}
{"type":"turn_start"}`)
			if sdk.IsSystemInjectedEnvelope(req.Message) {
				// The test drives the next parent turn only after this notification has settled.
				body, _ := json.Marshal("Received: " + strings.TrimPrefix(req.Message, sdk.SystemEnvelopeOpen+"\n"))
				fmt.Printf(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":%s}]}}`+"\n", body)
			}
			switch req.Message {
			case "implement limit":
				if err := os.WriteFile("limit.go", []byte("package limits\n\nfunc allowed(n int) bool { return n < 10 }\n"), 0600); err != nil {
					return 1
				}
			case "review limit":
				fmt.Println(`{"type":"extension_ui_request","method":"input","title":"Is the limit inclusive?","id":"limit"}`)
				continue
			case "confirm release":
				fmt.Println(`{"type":"extension_ui_request","method":"confirm","title":"Release?","id":"release"}`)
				continue
			}
		}
		if req.Type == "extension_ui_response" && req.ID == "limit" && req.Value == "inclusive-per-spec" {
			code, err := os.ReadFile("limit.go")
			if err == nil && bytes.Contains(code, []byte("n < 10")) {
				fmt.Println(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"limit.go: n < 10 excludes 10"}]}}`)
			}
		}
		if req.Type == "prompt" || req.Type == "extension_ui_response" {
			fmt.Println(`{"type":"turn_end"}
{"type":"agent_end","willRetry":false}
{"type":"agent_settled"}`)
		}
	}
}

func placementCLI(t *testing.T, args ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := Main("test", args, &out, &stderr); code != 0 {
		t.Fatalf("byspace %v exited %d, stdout=%q stderr=%q", args, code, out.String(), stderr.String())
	}
	return strings.TrimSpace(out.String())
}

func placementGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v: %s", args, dir, err, output)
	}
	return strings.TrimSpace(string(output))
}

func placementRepo(t *testing.T) string {
	t.Helper()
	// Server startup probes providers on PATH. On Windows an OpenCode probe can
	// keep writing to the temporary home after Close. Pi uses an absolute path.
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(git))
	tmp := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "PI_CODING_AGENT_DIR"} {
		t.Setenv(key, tmp)
	}
	home := filepath.Join(tmp, "home")
	t.Setenv("BYSPACE_HOME", home)
	t.Setenv("BYSPACE_AGENT_ID", "")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_E2E", "1")
	t.Setenv("BYSPACE_PROVIDER_HELPER", "placement")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(tmp, "gitconfig"))
	repo := filepath.Join(tmp, "repo")
	placementGit(t, tmp, "init", "-q", "-b", "main", repo)
	commit := func(message string) {
		placementGit(t, repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-q", "--allow-empty", "-m", message)
	}
	commit("seed")
	placementGit(t, repo, "switch", "-q", "-c", "other")
	commit("other tip")

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test", PiCommand: exe}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	host := httptest.NewServer(srv)
	t.Cleanup(host.Close)
	t.Setenv("BYSPACE_HOST", strings.TrimPrefix(host.URL, "http://"))
	return repo
}

type placementReceipt struct {
	AgentID, WorkspaceID, Cwd string
}

func TestCLIPlacementDirectWorktree(t *testing.T) {
	repo := placementRepo(t)
	parent := placementCLI(t, "run", "--cwd", repo, "--provider", "pi", "-d", "coordinate")
	t.Setenv("BYSPACE_AGENT_ID", parent)
	out := placementCLI(t, "run", "--provider", "pi", "-d", "--json", "--cwd", repo, "--new-workspace", "worktree", "--new-branch", "fix/direct", "--worktree-slug", "direct-dir", "--base", "main", "write artifact")
	var receipt placementReceipt
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || receipt.AgentID == "" || receipt.WorkspaceID == "" || receipt.Cwd == "" {
		t.Fatalf("incomplete launch receipt: %s (%v)", out, err)
	}
	checkPlacement(t, repo, "fix/direct", parent, receipt)
	if filepath.Base(receipt.Cwd) != "direct-dir" {
		t.Fatalf("worktree slug ignored: %s", receipt.Cwd)
	}
}

func TestCLIPlacementWorktreeShorthand(t *testing.T) {
	repo := placementRepo(t)
	out := placementCLI(t, "run", "-d", "--json", "--provider", "pi", "--cwd", repo, "--new-workspace", "worktree", "write artifact")
	var receipt placementReceipt
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || receipt.AgentID == "" || receipt.WorkspaceID == "" || receipt.Cwd == "" || receipt.Cwd == repo {
		t.Fatalf("expected a new worktree: %s (%v)", out, err)
	}
	branch := placementGit(t, receipt.Cwd, "branch", "--show-current")
	if branch == "" || branch == "other" || placementGit(t, receipt.Cwd, "rev-parse", "HEAD") != placementGit(t, repo, "rev-parse", "other") {
		t.Fatalf("expected a new branch from the source HEAD, got %q", branch)
	}
	placementCLI(t, "wait", "--timeout", "5000", receipt.AgentID)
}

func TestCLIPlacementSelectedWorktree(t *testing.T) {
	repo := placementRepo(t)
	out := placementCLI(t, "worktree", "create", "--cwd", repo, "--mode", "branch-off", "--new-branch", "selected", "--base", "main", "selected")
	id, dir, ok := strings.Cut(out, "\t")
	if !ok || id == "" || dir == "" {
		t.Fatalf("missing workspace ID and path: %q", out)
	}
	parent := placementCLI(t, "run", "--cwd", repo, "--provider", "pi", "-d", "delegate "+id)
	placementCLI(t, "wait", parent)
	data, err := os.ReadFile(filepath.Join(os.Getenv("BYSPACE_HOME"), "receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	var receipt placementReceipt
	if err := json.Unmarshal(data, &receipt); err != nil || receipt.WorkspaceID != id || receipt.Cwd != dir {
		t.Fatalf("expected %q in %q, got %s (%v)", id, dir, data, err)
	}
	checkPlacement(t, repo, "selected", parent, receipt)
}

func TestCLIPlacementCheckoutBranch(t *testing.T) {
	repo := placementRepo(t)
	out := placementCLI(t, "run", "--provider", "pi", "-d", "--json", "--cwd", repo, "--worktree-mode", "checkout-branch", "--branch", "main", "write artifact")
	var receipt placementReceipt
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || placementGit(t, receipt.Cwd, "branch", "--show-current") != "main" {
		t.Fatalf("expected main in an isolated checkout: %s (%v)", out, err)
	}
}

func TestCLIPlacementDiscoveryAndExplicitCwd(t *testing.T) {
	repo := placementRepo(t)
	placementCLI(t, "project", "create", repo)
	var projects []struct{ ProjectID, ProjectRootPath string }
	if err := json.Unmarshal([]byte(placementCLI(t, "project", "ls", "--json")), &projects); err != nil || len(projects) != 1 || projects[0].ProjectRootPath != repo || projects[0].ProjectID == "" {
		t.Fatalf("projects = %+v, %v", projects, err)
	}
	placementCLI(t, "workspace", "create", "--project", projects[0].ProjectID, "--path", repo)
	var spaces []struct{ ID, ProjectID, WorkspaceDirectory string }
	if err := json.Unmarshal([]byte(placementCLI(t, "workspace", "ls", "--json")), &spaces); err != nil || len(spaces) != 1 || spaces[0].ProjectID != projects[0].ProjectID || spaces[0].WorkspaceDirectory != repo || spaces[0].ID == "" {
		t.Fatalf("workspaces = %+v, %v", spaces, err)
	}
	dir := filepath.Join(repo, "pkg")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	out := placementCLI(t, "run", "--provider", "pi", "-d", "--json", "--workspace", spaces[0].ID, "--cwd", dir, "write artifact")
	var receipt placementReceipt
	if err := json.Unmarshal([]byte(out), &receipt); err != nil || receipt.WorkspaceID != spaces[0].ID || receipt.Cwd != dir {
		t.Fatalf("expected %q in %s, got %s (%v)", spaces[0].ID, dir, out, err)
	}
}

func TestCLIPlacementInvalidTargets(t *testing.T) {
	repo := placementRepo(t)
	var archived struct{ ID string }
	if err := json.Unmarshal([]byte(placementCLI(t, "workspace", "create", repo)), &archived); err != nil || archived.ID == "" {
		t.Fatalf("workspace create: %+v %v", archived, err)
	}
	placementCLI(t, "workspace", "archive", archived.ID)
	before := placementGit(t, repo, "worktree", "list", "--porcelain")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"project", "create", filepath.Join(repo, "absent")}, "Directory not found"},
		{[]string{"run", "--cwd", repo, "--workspace", "missing", "-d", "task"}, "unknown workspace"},
		{[]string{"run", "--cwd", repo, "--workspace", "missing", "--new-workspace", "worktree", "--new-branch", "unused", "-d", "task"}, "--workspace"},
		{[]string{"run", "--cwd", repo, "--new-branch", "unused", "--base", "main", "-d", "task"}, "--worktree-mode"},
		{[]string{"run", "--cwd", repo, "--workspace=", "-d", "task"}, "--workspace"},
		{[]string{"run", "--cwd", repo, "--new-workspace", "local", "--worktree-mode", "branch-off", "-d", "task"}, "--worktree-mode"},
		{[]string{"run", "--cwd", repo, "--new-workspace", "worktree", "--new-branch", "empty-base", "--base=", "-d", "task"}, "--base"},
		{[]string{"run", "--workspace", archived.ID, "-d", "task"}, "workspace"},
		{[]string{"run", "--cwd", repo, "--new-workspace", "worktree", "--new-branch", "fix", "--branch", "main", "-d", "task"}, "--branch"},
	} {
		var out, stderr bytes.Buffer
		if code := Main("test", tc.args, &out, &stderr); code == 0 || !strings.Contains(stderr.String(), tc.want) || out.Len() != 0 {
			t.Errorf("byspace %v: code %d, stdout %q, stderr %q", tc.args, code, out.String(), stderr.String())
		}
	}
	if ids := placementCLI(t, "ls", "-q"); ids != "" || placementGit(t, repo, "worktree", "list", "--porcelain") != before {
		t.Fatalf("invalid target left agents %q or extra worktrees", ids)
	}
}

func TestCLIPlacementHelp(t *testing.T) {
	help := placementCLI(t, "--help")
	for _, command := range []string{"project ls", "workspace ls", "byspace ls", "--workspace", "--new-workspace", "--new-branch", "--base", "-d --json"} {
		if !strings.Contains(help, command) {
			t.Errorf("help omits %q", command)
		}
	}
}

func checkPlacement(t *testing.T, repo, branch, parent string, child placementReceipt) {
	t.Helper()
	if placementGit(t, child.Cwd, "branch", "--show-current") != branch || placementGit(t, child.Cwd, "rev-parse", "HEAD") != placementGit(t, repo, "rev-parse", "main") {
		t.Fatalf("%s is not on %s based on main", child.Cwd, branch)
	}
	placementCLI(t, "wait", "--timeout", "5000", child.AgentID)
	artifact, err := os.ReadFile(filepath.Join(child.Cwd, "worker.txt"))
	if err != nil || string(artifact) != child.AgentID {
		t.Fatalf("worker artifact in %s = %q, %v", child.Cwd, artifact, err)
	}
	if placementGit(t, repo, "branch", "--show-current") != "other" || placementGit(t, repo, "status", "--porcelain") != "" {
		t.Fatal("source checkout changed")
	}
	var agents []struct {
		ID, WorkspaceID, Cwd, ParentAgentID string
		Labels                              map[string]string
	}
	if err := json.Unmarshal([]byte(placementCLI(t, "ls", "--json")), &agents); err != nil {
		t.Fatal(err)
	}
	for _, a := range agents {
		if a.ID == child.AgentID && a.WorkspaceID == child.WorkspaceID && a.Cwd == child.Cwd && a.ParentAgentID == parent && a.Labels["byspace.parent-agent-id"] == parent {
			return
		}
	}
	t.Fatalf("child %+v of %q missing from %+v", child, parent, agents)
}
