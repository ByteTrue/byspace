package providers

import (
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/pi"
)

// Only pi can enforce a session with no tools. Every other protocol must be refused before
// anything is spawned, so a tool-less request can never run on a provider that cannot enforce it.
func TestStartProviderSessionRefusesToollessNonPiProvider(t *testing.T) {
	for _, provider := range []string{"opencode", "claude", "codex", "mock", "acp"} {
		sess, err := StartProviderSession(LaunchConfig{Provider: provider, DisableTools: true, Cwd: t.TempDir()})
		if err == nil {
			if sess != nil {
				sess.Close()
			}
			t.Fatalf("provider %q started a session with every tool disabled", provider)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "tool") {
			t.Fatalf("provider %q refused with an unrelated error: %v", provider, err)
		}
	}
}

// A tool policy is enforced the way a tool-less session is: only pi can carry the guard, so every
// other protocol is refused before anything is spawned instead of being asked in words.
func TestStartProviderSessionRefusesAToolPolicyOnANonPiProvider(t *testing.T) {
	for _, provider := range []string{"opencode", "claude", "codex", "mock", "acp"} {
		sess, err := StartProviderSession(LaunchConfig{Provider: provider, Cwd: t.TempDir(), ToolPolicy: &pi.ToolPolicy{
			Tools:         []string{"read", "write", "edit"},
			WritableFiles: []string{"SOUL.md"},
			Root:          t.TempDir(),
		}})
		if err == nil {
			if sess != nil {
				sess.Close()
			}
			t.Fatalf("provider %q started a session under a tool policy it cannot enforce", provider)
		}
		if !strings.Contains(strings.ToLower(err.Error()), "tool policy") {
			t.Fatalf("provider %q refused with an unrelated error: %v", provider, err)
		}
	}
}

// The launch policy reaches the pi extension that carries the guard.
func TestPiExtensionOptionsCarryTheToolPolicy(t *testing.T) {
	policy := &pi.ToolPolicy{Tools: []string{"read"}, Root: "/ws"}
	if opts := piExtensionOptionsFor(LaunchConfig{ToolPolicy: policy}); opts.ToolPolicy != policy {
		t.Fatal("the tool policy did not reach the pi extension options")
	}
	if opts := piExtensionOptionsFor(LaunchConfig{}); opts.ToolPolicy != nil {
		t.Fatal("an ordinary launch carried a tool policy")
	}
}
func TestPiExtensionOptionsCarryDisableTools(t *testing.T) {
	if opts := piExtensionOptionsFor(LaunchConfig{DisableTools: true}); !opts.DisableTools {
		t.Fatal("DisableTools did not reach the pi extension options")
	}
	if opts := piExtensionOptionsFor(LaunchConfig{}); opts.DisableTools {
		t.Fatal("an ordinary launch disabled tools")
	}
}
