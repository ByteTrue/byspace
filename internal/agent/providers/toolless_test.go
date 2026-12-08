package providers

import (
	"strings"
	"testing"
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

// The launch flag reaches the pi extension that carries the guard.
func TestPiExtensionOptionsCarryDisableTools(t *testing.T) {
	if opts := piExtensionOptionsFor(LaunchConfig{DisableTools: true}); !opts.DisableTools {
		t.Fatal("DisableTools did not reach the pi extension options")
	}
	if opts := piExtensionOptionsFor(LaunchConfig{}); opts.DisableTools {
		t.Fatal("an ordinary launch disabled tools")
	}
}
