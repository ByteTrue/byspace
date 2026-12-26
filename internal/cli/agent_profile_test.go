package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

func agentProfileDaemon(t *testing.T, profiles any) string {
	t.Helper()
	home := isolatedDaemonHome(t)
	t.Setenv("BYSPACE_AGENT_ID", "")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	t.Setenv("PI_CODING_AGENT_DIR", home)
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"agentProfiles": profiles, "appendSystemPrompt": "unrelated host setting"}); err != nil {
		t.Fatal(err)
	}
	// Keep explicit Pi fixtures while excluding all other host providers.
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return strings.TrimPrefix(ts.URL, "http://")
}

func profileCLI(t *testing.T, args ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := Main("test", args, &out, &stderr); code != 0 {
		t.Fatalf("byspace %v exited %d, stdout=%q stderr=%q", args, code, out.String(), stderr.String())
	}
	return strings.TrimSpace(out.String())
}

// Use only the credential issued by this disposable daemon to its single mock caller.
func bindProfileCaller(t *testing.T, addr string) string {
	t.Helper()
	id := profileCLI(t, "run", "--addr", addr, "--cwd", t.TempDir(), "--provider", "mock", "-d", "delegate")
	digest := sha256.Sum256([]byte(id))
	path := filepath.Join(os.Getenv("BYSPACE_HOME"), "agent-credentials", hex.EncodeToString(digest[:])+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		AgentID   string `json:"agentId"`
		TokenHash string `json:"tokenHash"`
	}
	if json.Unmarshal(raw, &stored) != nil || stored.AgentID != id || len(stored.TokenHash) != 64 {
		t.Fatal("missing test caller identity")
	}
	credential := "agent-profile-test-credential-" + strings.ReplaceAll(id, "_", "-")
	tokenHash := sha256.Sum256([]byte(credential))
	record, err := json.Marshal(map[string]string{
		"agentId":   id,
		"tokenHash": hex.EncodeToString(tokenHash[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, record, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BYSPACE_AGENT_ID", id)
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", credential)
	return id
}

func profileCLIError(t *testing.T, want string, args ...string) {
	t.Helper()
	var out, stderr bytes.Buffer
	if code := Main("test", args, &out, &stderr); code == 0 || out.Len() != 0 || !strings.Contains(stderr.String(), want) {
		t.Fatalf("%v exited %d, stdout=%q stderr=%q, want error containing %q", args, code, out.String(), stderr.String(), want)
	}
}

func checkCLIJSONError(t *testing.T, want string, args ...string) {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Main("test", args, &out, &stderr)
	var result struct{ Error string }
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || code == 0 || stderr.Len() != 0 || !strings.Contains(result.Error, want) {
		t.Fatalf("%v exited %d, stdout=%q stderr=%q, want one JSON error containing %q", args, code, out.String(), stderr.String(), want)
	}
}

func TestRunJSONError(t *testing.T) {
	addr := agentProfileDaemon(t, []any{})
	checkCLIJSONError(t, "not found", "run", "--addr", addr, "-d", "--json", "--profile", "missing", "review")
	checkCLIJSONError(t, `unsupported model "missing" for provider "mock"`, "agent", "create", "--addr", addr, "-d", "--json", "--provider", "mock/missing", "review")
	checkCLIJSONError(t, "--provider", "agent", "create", "-d", "--json", "--provider=", "review")
	profileCLIError(t, "--profile", "run", "-d", "--profile", "p1", "--provider", "mock", "--", "--json")
	checkCLIJSONError(t, "--profile", "run", "-d", "--json", "--profile", "p1", "--provider", "mock", "review")
}

func TestAgentProfileJSONError(t *testing.T) {
	checkCLIJSONError(t, "usage", "agent", "profile", "missing", "--json")
	checkCLIJSONError(t, "usage", "agent", "profile", "--json")
	checkCLIJSONError(t, "usage", "agent", "profile", "ls", "--json", "extra")
	checkCLIJSONError(t, "usage", "agent", "profile", "show", "--json")
}

func TestAgentProfileShow(t *testing.T) {
	addr := agentProfileDaemon(t, []any{map[string]any{"id": "p1", "name": "UI Work", "provider": "mock", "modeId": "approval-test", "thinkingOptionId": "high", "systemPrompt": "creation only"}, map[string]any{"id": "other", "name": "p1", "provider": "pi"}})
	out := profileCLI(t, "agent", "profile", "show", "--addr", addr, "--json", "UI Work")
	var p struct {
		ID, ModeID, ThinkingOptionID string
		HasSystemPrompt              bool
	}
	if err := json.Unmarshal([]byte(out), &p); err != nil || p.ID != "p1" || p.ModeID != "approval-test" || p.ThinkingOptionID != "high" || !p.HasSystemPrompt || strings.Contains(out, "creation only") {
		t.Fatalf("show = %s (%v)", out, err)
	}
	for target, want := range map[string]string{"p1": "ambiguous", "UI": "not found"} {
		profileCLIError(t, want, "agent", "profile", "show", "--addr", addr, target)
		checkCLIJSONError(t, want, "agent", "profile", "show", "--addr", addr, "--json", target)
	}

}

func TestAgentProfileLaunch(t *testing.T) {
	addr := agentProfileDaemon(t, []any{map[string]any{"id": "p1", "name": "UI Work", "provider": "mock", "model": " ten-second-stream ", "modeId": " approval-test ", "thinkingOptionId": "high", "featureValues": map[string]any{"mockAssistantResponse": "profile applied"}, "systemPrompt": "creation only"}})
	caller := bindProfileCaller(t, addr)
	id := profileCLI(t, "run", "--addr", addr, "-d", "--profile", "p1", "review")
	out := profileCLI(t, "agent", "inspect", "--addr", addr, id)
	var agent struct {
		ID, Provider, Model, CurrentModeID, ThinkingOptionID string
		Labels                                               map[string]string
	}
	if err := json.Unmarshal([]byte(out), &agent); err != nil || agent.ID != id || agent.Provider != "mock" || agent.Model != "ten-second-stream" || agent.CurrentModeID != "approval-test" || agent.ThinkingOptionID != "high" || agent.Labels["byspace.parent-agent-id"] != caller {
		t.Fatalf("inspect = %s (%v)", out, err)
	}
	if reply := profileCLI(t, "agent", "create", "--addr", addr, "--profile", "UI Work", "review"); reply != "profile applied" {
		t.Fatalf("feature response = %q", reply)
	}

}

func TestAgentProfileDirect(t *testing.T) {
	addr := agentProfileDaemon(t, []any{})
	bindProfileCaller(t, addr)
	for _, flags := range [][]string{{"--provider", "mock/ten-second-stream"}, {"--provider", "mock", "--model", "ten-second-stream"}} {
		args := append([]string{"run", "--addr", addr, "-d"}, flags...)
		id := profileCLI(t, append(args, "review")...)
		out := profileCLI(t, "agent", "inspect", "--addr", addr, id)
		var agent struct{ Provider, Model string }
		if err := json.Unmarshal([]byte(out), &agent); err != nil || agent.Provider != "mock" || agent.Model != "ten-second-stream" {
			t.Fatalf("%v = %s (%v)", flags, out, err)
		}
	}
	profileCLIError(t, "--model", "run", "--addr", addr, "--provider", "mock/ten-second-stream", "--model", "one-minute-stream", "review")
}

func TestAgentProfileDirectCustomModel(t *testing.T) {
	addr := agentProfileDaemon(t, nil)
	model := map[string]any{"id": "vendor/model", "thinkingOptions": []any{map[string]any{"id": "deep"}}}
	providers := map[string]any{"mock": map[string]any{"models": []any{model}}}
	if _, err := store.New(os.Getenv("BYSPACE_HOME")).SaveDaemonConfigChecked(map[string]any{"providers": providers}); err != nil {
		t.Fatal(err)
	}
	id := profileCLI(t, "run", "--addr", addr, "-d", "--provider", "mock/vendor/model", "--thinking", "deep", "review")
	out := profileCLI(t, "agent", "inspect", "--addr", addr, id)
	var agent struct{ Provider, Model, ThinkingOptionID string }
	if err := json.Unmarshal([]byte(out), &agent); err != nil || agent.Provider != "mock" || agent.Model != "vendor/model" || agent.ThinkingOptionID != "deep" {
		t.Fatalf("inspect = %s (%v)", out, err)
	}
	checkCLIJSONError(t, `unsupported model "ten-second-stream" for provider "mock"`, "run", "--addr", addr, "-d", "--json", "--provider", "mock/ten-second-stream", "review")
}

func TestAgentProfileRejectsConflicts(t *testing.T) {
	addr := agentProfileDaemon(t, []any{map[string]any{"id": "p1", "name": "UI Work", "provider": "mock"}})
	for _, flag := range []string{"--provider=mock", "--model=one-minute-stream", "--mode=load-test", "--thinking=low", "--features={}", "--profile=other"} {
		profileCLIError(t, "--profile", "run", "--addr", addr, "--cwd", t.TempDir(), "-d", "--profile", "p1", flag, "review")
	}
	for _, flag := range []string{"--profile=", "--provider=", "--model=", "--features=null"} {
		profileCLIError(t, strings.Split(flag, "=")[0], "run", "--addr", addr, "-d", flag, "review")
	}
	if got := profileCLI(t, "ls", "--home", os.Getenv("BYSPACE_HOME"), "-q"); got != "" {
		t.Fatalf("conflict created %s", got)
	}

}

func TestAgentProfileRejectsUnsupported(t *testing.T) {
	addr := agentProfileDaemon(t, []any{map[string]any{"id": "bad", "name": "Broken", "provider": "mock", "model": "missing"}, map[string]any{"id": "other", "name": "bad", "provider": "mock"}, map[string]any{"id": "empty", "name": "Empty"}})
	cwd := t.TempDir()
	for _, tc := range []struct {
		want  string
		flags []string
	}{
		{"model", []string{"--provider", "mock/missing"}},
		{"model", []string{"--provider", "mock/e2e-fast-stream"}},
		{"model", []string{"--profile", "Broken"}},
		{"ambiguous", []string{"--profile", "bad"}},
		{"not found", []string{"--profile", "missing"}},
		{"provider", []string{"--profile", "empty"}},
		{"provider", []string{"--provider", "unknown"}},
		{"mode", []string{"--provider", "mock", "--mode", "typo"}},
		{"thinking", []string{"--provider", "mock/one-minute-stream", "--thinking", "high"}},
		{"feature", []string{"--provider", "mock", "--features", `{"typo":true}`}},
	} {
		args := append([]string{"run", "--addr", addr, "-d", "--cwd", cwd, "--new-workspace", "worktree"}, tc.flags...)
		profileCLIError(t, tc.want, append(args, "review")...)
	}
	if got := profileCLI(t, "ls", "--home", os.Getenv("BYSPACE_HOME"), "-q"); got != "" {
		t.Fatalf("invalid launch created %s", got)
	}

}

func TestAgentProfileHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"run", "--help"}, {"agent", "profile", "--help"}} {
		text := profileCLI(t, args...)
		for _, want := range []string{"agent profile", "--profile", "--provider", "--model"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%v missing %q", args, want)
			}
		}
	}
}

func TestAgentProfileList(t *testing.T) {
	addr := agentProfileDaemon(t, []any{map[string]any{"id": "p1", "name": "UI Work", "notes": "Design reviews", "provider": "mock", "model": "ten-second-stream", "systemPrompt": "creation only"}})
	bindProfileCaller(t, addr)
	out := profileCLI(t, "agent", "profile", "ls", "--addr", addr, "--json")
	var list []struct{ ID, Name, Notes, Provider, Model string }
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) != 1 || list[0].ID != "p1" || list[0].Name != "UI Work" || list[0].Notes != "Design reviews" || list[0].Provider != "mock" || list[0].Model != "ten-second-stream" || strings.Contains(out, "creation only") || strings.Contains(out, "unrelated host setting") {
		t.Fatalf("agent profile ls = %s (%v)", out, err)
	}
	if text := profileCLI(t, "agent", "profile", "list", "--addr", addr); !strings.Contains(text, "Design reviews") {
		t.Fatalf("missing selection notes: %s", text)
	}
}
