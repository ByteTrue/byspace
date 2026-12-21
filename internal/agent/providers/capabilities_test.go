package providers

import (
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

type capabilityTestSession struct {
	ManagedSession
	capabilities sdk.AgentCapabilities
}

func (s capabilityTestSession) Capabilities() sdk.AgentCapabilities { return s.capabilities }

func TestCapabilitiesForPrefersNegotiatedRuntime(t *testing.T) {
	want := sdk.AgentCapabilities{SupportsStreaming: true, SupportsDynamicModes: true, CanCancel: true}
	got := CapabilitiesFor("acp", capabilityTestSession{capabilities: want})
	if got != want {
		t.Fatalf("capabilities = %#v, want %#v", got, want)
	}
}

func TestCapabilitiesForUsesAdapterDefaultsWithoutSession(t *testing.T) {
	got := CapabilitiesFor("claude", nil)
	if !got.SupportsStreaming || !got.SupportsToolInvocations || !got.CanCancel {
		t.Fatalf("missing default capabilities: %#v", got)
	}
	if !got.SupportsHistoryImport || !got.SupportsNativeSubagents || !got.SupportsDynamicModes {
		t.Fatalf("Claude's implemented controls must survive unload: %#v", got)
	}
}

func TestCapabilitiesFollowConfiguredAdapter(t *testing.T) {
	for _, provider := range []string{"claude", "codex", "opencode", "omp", "muse", "pi"} {
		t.Run(provider, func(t *testing.T) {
			native := CapabilitiesFor(provider, nil)
			derived := CapabilitiesForConfig("fixture-"+provider, map[string]any{"extends": provider}, nil)
			if derived != native {
				t.Fatalf("derived adapter = %#v, native = %#v", derived, native)
			}
			acp := CapabilitiesForConfig(provider, map[string]any{"extends": "acp"}, nil)
			if acp.SupportsNativeSubagents || acp.SupportsHistoryImport || acp.SupportsDynamicModes || acp.CanSelectModel || acp.CanSelectThinking || acp.SupportsImages || acp.SupportsSessionPersistence {
				t.Fatalf("unnegotiated ACP inherited native promises: %#v", acp)
			}
		})
	}
}
