package home

import (
	"slices"
	"strings"
	"testing"
)

// A terminal or agent must never inherit the supervisor's identity markers: the Pi
// terminal-activity extension reads the owner-pid marker and, seeing a foreign pid, concludes
// it is an inherited child and registers no handlers at all — the terminal then never reports
// running/idle.
func TestExternalProcessEnvStripsRuntimeControls(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"HOME=/Users/x",
		"BYSPACE_SUPERVISED=1",
		PiTerminalHookOwnerPIDEnvKey + "=1234",
		"ELECTRON_RUN_AS_NODE=1",
	}
	got := ExternalProcessEnv(base)
	joined := strings.Join(got, "\n")

	for _, banned := range []string{"BYSPACE_SUPERVISED", PiTerminalHookOwnerPIDEnvKey, "ELECTRON_RUN_AS_NODE"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("%s leaked into the child environment:\n%s", banned, joined)
		}
	}
	if !strings.Contains(joined, "PATH=/usr/bin") || !strings.Contains(joined, "HOME=/Users/x") {
		t.Fatalf("ordinary variables were dropped:\n%s", joined)
	}
}

// Stripping runs after overlays, so a call site cannot reintroduce a key by passing it in.
func TestExternalProcessEnvStripsAfterOverlays(t *testing.T) {
	got := ExternalProcessEnv(
		[]string{"PATH=/usr/bin"},
		map[string]string{PiTerminalHookOwnerPIDEnvKey: "999"},
		map[string]string{"CUSTOM": "x"},
	)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, PiTerminalHookOwnerPIDEnvKey) {
		t.Fatalf("overlay reintroduced a runtime key:\n%s", joined)
	}
	if !strings.Contains(joined, "CUSTOM=x") {
		t.Fatalf("overlay value lost:\n%s", joined)
	}
}

// Overlays win over the base, so a caller can still set ordinary variables.
func TestExternalProcessEnvOverlayPrecedence(t *testing.T) {
	got := ExternalProcessEnv([]string{"PORT=1"}, map[string]string{"PORT": "2"})
	if strings.Join(got, ",") != "PORT=2" {
		t.Fatalf("got %v", got)
	}
}

func TestDevModeFlagIsRuntimeLocal(t *testing.T) {
	t.Setenv("BYSPACE_DEV_MODE", "1")
	if !DevMode() {
		t.Fatal("BYSPACE_DEV_MODE=1 must report development mode")
	}
	t.Setenv("BYSPACE_DEV_MODE", "")
	if DevMode() {
		t.Fatal("an unset development flag must report normal mode")
	}
	joined := strings.Join(ExternalProcessEnv([]string{"PATH=/bin", "BYSPACE_DEV_MODE=1"}), "\n")
	if strings.Contains(joined, "BYSPACE_DEV_MODE") {
		t.Fatalf("BYSPACE_DEV_MODE leaked into a child environment:\n%s", joined)
	}
}

func TestIsRuntimeControlEnvKey(t *testing.T) {
	if !IsRuntimeControlEnvKey(PiTerminalHookOwnerPIDEnvKey) {
		t.Fatal("the hook owner marker is runtime state")
	}
	if IsRuntimeControlEnvKey("PATH") {
		t.Fatal("PATH is not runtime state")
	}
}

// A daemon launched from inside a pi agent inherits that agent's session identity. A child pi
// that keeps it appends to the parent's transcript instead of opening a new session, and the
// new agent produces no visible turn at all — the failure looks like "the agent never replies"
// with no error anywhere.
func TestExternalProcessEnvStripsPiSessionIdentity(t *testing.T) {
	base := []string{
		"PATH=/usr/bin",
		"PI_SESSION_FILE=/Users/x/.pi/agent/sessions/-tmp-/abc.jsonl",
		"PI_SESSION_ID=01a15306",
		"PI_MODEL=deepseek-flash",
		"PI_PROVIDER=bytetrueapi",
		"PI_CODING_AGENT=true",
	}
	joined := strings.Join(ExternalProcessEnv(base), "\n")
	for _, banned := range []string{"PI_SESSION_FILE", "PI_SESSION_ID", "PI_MODEL", "PI_PROVIDER", "PI_CODING_AGENT"} {
		if strings.Contains(joined, banned) {
			t.Fatalf("%s leaked into a child pi:\n%s", banned, joined)
		}
	}
	if !strings.Contains(joined, "PATH=/usr/bin") {
		t.Fatal("ordinary variables must survive")
	}
}

// A provider process is the agent itself, not a child of it: it must know which agent it runs for,
// or `byspace` inside it cannot name the caller and every delegated agent looks top-level.
func TestProviderProcessEnvKeepsTheAgentIdentity(t *testing.T) {
	env := ProviderProcessEnv([]string{
		"PATH=/bin",
		"BYSPACE_AGENT_ID=agt_1",
		"BYSPACE_NODE_ENV=development",
	})
	if !slices.Contains(env, "BYSPACE_AGENT_ID=agt_1") {
		t.Fatalf("identity missing: %v", env)
	}
	// Everything else is still a child's environment.
	if slices.Contains(env, "BYSPACE_NODE_ENV=development") {
		t.Fatalf("runtime control leaked: %v", env)
	}
}

func TestProviderProcessEnvStripsParentClaudeSession(t *testing.T) {
	env := ProviderProcessEnv([]string{
		"PATH=/fixture/bin",
		"BYSPACE_AGENT_ID=fixture-agent",
		"CLAUDECODE=fixture-parent",
		"CLAUDE_CODE_ENTRYPOINT=fixture-entrypoint",
		"CLAUDE_CODE_SSE_PORT=12345",
		"CLAUDE_AGENT_SDK_VERSION=fixture-version",
		"CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true",
	})
	for _, key := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_CODE_SSE_PORT", "CLAUDE_AGENT_SDK_VERSION"} {
		for _, entry := range env {
			name, _, _ := strings.Cut(entry, "=")
			if name == key {
				t.Errorf("parent session key %s reached provider", key)
			}
		}
	}
	for _, wanted := range []string{"PATH=/fixture/bin", "BYSPACE_AGENT_ID=fixture-agent", "CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true"} {
		if !slices.Contains(env, wanted) {
			t.Errorf("missing provider setting %s", wanted)
		}
	}
}

func TestProviderProcessEnvKeepsHostProxyPolicies(t *testing.T) {
	for _, tc := range []struct {
		name string
		base []string
		want string
	}{
		{name: "unset", want: "127.0.0.1,localhost,::1"},
		{name: "preserve rules", base: []string{"NO_PROXY=service.invalid,.example.invalid"}, want: "service.invalid,.example.invalid,127.0.0.1,localhost,::1"},
		{name: "deduplicate loopback", base: []string{"NO_PROXY= service.invalid, LOCALHOST, [::1] "}, want: "service.invalid,LOCALHOST,[::1],127.0.0.1"},
		{name: "wildcard", base: []string{"NO_PROXY=service.invalid, * "}, want: "service.invalid,*"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := append([]string{"HTTP_PROXY=http://127.0.0.1:12345", "HTTPS_PROXY=http://127.0.0.1:12346", "ALL_PROXY=socks5://127.0.0.1:12347"}, tc.base...)
			env := ProviderProcessEnv(base)
			for _, want := range append(base[:3:3], "NO_PROXY="+tc.want) {
				if !slices.Contains(env, want) {
					t.Errorf("missing %q in %v", want, env)
				}
			}
			if again := ProviderProcessEnv(env); !slices.Equal(env, again) {
				t.Errorf("reapplying provider policy changed %v to %v", env, again)
			}
		})
	}
}

// ProviderProcessEnv takes no overlays, so the identity can only come from the base environment:
// exactly one copy, the one the daemon set for this agent.
func TestProviderProcessEnvKeepsExactlyOneIdentity(t *testing.T) {
	env := ProviderProcessEnv([]string{"PATH=/bin", "BYSPACE_AGENT_ID=agt_1"})
	found := 0
	for _, entry := range env {
		if entry == "BYSPACE_AGENT_ID=agt_1" {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("identity entries = %d in %v", found, env)
	}
}
