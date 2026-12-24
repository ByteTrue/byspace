package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

type checkDetailsCaptureSink struct {
	frames []string
}

func (s *checkDetailsCaptureSink) SendText(_ context.Context, text string) error {
	s.frames = append(s.frames, text)
	return nil
}

func (s *checkDetailsCaptureSink) SendBinary(context.Context, []byte) error { return nil }

func (s *checkDetailsCaptureSink) Close(websocket.StatusCode, string) error { return nil }

type handlerStubRule struct {
	Args   string
	Mode   string
	Stdout string
	Stderr string
	Exit   int
}

func stubHandlerForgeCLI(t *testing.T, name string, rules []handlerStubRule) {
	t.Helper()
	dir := t.TempDir()
	sourceDir := filepath.Join(dir, "src")
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(sourceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "go.mod"), []byte("module handlerstub\n\ngo 1.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	const program = `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type Rule struct {
	Args   string
	Mode   string
	Stdout string
	Stderr string
	Exit   int
}

func main() {
	raw, err := os.ReadFile(os.Getenv("BYSPACE_TEST_FORGE_FIXTURE"))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	var rules []Rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	args := strings.Join(os.Args[1:], " ")
	for _, rule := range rules {
		matched := false
		switch rule.Mode {
		case "prefix":
			matched = strings.HasPrefix(args, rule.Args)
		case "contains":
			matched = strings.Contains(args, rule.Args)
		default:
			matched = args == rule.Args
		}
		if !matched {
			continue
		}
		if rule.Stdout != "" {
			io.WriteString(os.Stdout, rule.Stdout)
		}
		if rule.Stderr != "" {
			io.WriteString(os.Stderr, rule.Stderr)
		}
		os.Exit(rule.Exit)
	}
	fmt.Fprintf(os.Stderr, "unexpected args: %s\n", args)
	os.Exit(1)
}
`
	if err := os.WriteFile(filepath.Join(sourceDir, "main.go"), []byte(program), 0o644); err != nil {
		t.Fatal(err)
	}
	fixture, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	fixturePath := filepath.Join(dir, "fixture.json")
	if err := os.WriteFile(fixturePath, fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	exeName := name
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	exePath := filepath.Join(binDir, exeName)
	cmd := exec.Command("go", "build", "-o", exePath, ".")
	cmd.Dir = sourceDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build forge stub %s: %v\n%s", name, err, out)
	}
	t.Setenv("BYSPACE_TEST_FORGE_FIXTURE", fixturePath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCheckDetailsHandlerConsumesWorkflowRunAndChangeRequestNumber(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "feature"},
		{"remote", "add", "origin", "https://gitea.example.com/acme/app.git"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	stubHandlerForgeCLI(t, "tea", []handlerStubRule{
		{Args: "pr 8 -o json", Stdout: `{"index":8,"url":"https://gitea.example.com/acme/app/pulls/8","headSha":"pr-head-sha","state":"closed"}`},
		{Args: "api repos/acme/app/commits/pr-head-sha/status", Stdout: `{"state":"success","statuses":[],"total_count":0}`},
		{Args: "api repos/acme/app/actions/tasks?", Mode: "prefix", Stdout: `{"total_count":1,"workflow_runs":[{"id":7001,"name":"e2e","head_sha":"pr-head-sha","run_number":3,"status":"failure","workflow_id":"e2e.yml","url":"https://gitea.example.com/acme/app/actions/runs/7001"}]}`},
	})

	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &checkDetailsCaptureSink{}
	raw := json.RawMessage(`{"type":"checkout.forge.get_check_details.request","cwd":` + quoteJSON(repo) + `,"repoOwner":"acme","repoName":"app","workflowRunId":7001,"changeRequestNumber":8,"requestId":"req-check-details"}`)
	srv.handleForgeParityOps(context.Background(), sink, "checkout.forge.get_check_details.request", raw)

	if len(sink.frames) != 1 {
		t.Fatalf("frames = %d, want 1: %v", len(sink.frames), sink.frames)
	}
	var frame struct {
		Type    string `json:"type"`
		Message struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.frames[0]), &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Message.Type != "checkout.forge.get_check_details.response" {
		t.Fatalf("message type = %q", frame.Message.Type)
	}
	payload := frame.Message.Payload
	if payload["success"] != true || payload["requestId"] != "req-check-details" || payload["error"] != nil {
		t.Fatalf("payload: %#v", payload)
	}
	details, ok := payload["details"].(map[string]any)
	if !ok {
		t.Fatalf("details: %#v", payload["details"])
	}
	if details["checkRunId"] != float64(7001) || details["workflowRunId"] != float64(7001) || details["name"] != "e2e" {
		t.Fatalf("details: %#v", details)
	}
}

func quoteJSON(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestCheckDetailsHandlerRejectsConflictingIDs(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "feature"},
		{"remote", "add", "origin", "https://gitea.example.com/acme/app.git"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &checkDetailsCaptureSink{}
	raw := json.RawMessage(`{"type":"checkout.forge.get_check_details.request","cwd":` + quoteJSON(repo) + `,"repoOwner":"acme","repoName":"app","checkRunId":1,"workflowRunId":2,"changeRequestNumber":8,"requestId":"req-conflict"}`)
	srv.handleForgeParityOps(context.Background(), sink, "checkout.forge.get_check_details.request", raw)
	if len(sink.frames) != 1 {
		t.Fatalf("frames = %d, want 1", len(sink.frames))
	}
	var frame struct {
		Message struct {
			Payload map[string]any `json:"payload"`
		} `json:"message"`
	}
	if err := json.Unmarshal([]byte(sink.frames[0]), &frame); err != nil {
		t.Fatal(err)
	}
	payload := frame.Message.Payload
	if payload["success"] != false {
		t.Fatalf("success = %v", payload["success"])
	}
	errObj, ok := payload["error"].(map[string]any)
	if !ok {
		t.Fatalf("error: %#v", payload["error"])
	}
	if message, _ := errObj["message"].(string); !strings.Contains(message, "does not match") {
		t.Fatalf("error message = %q", message)
	}
}
