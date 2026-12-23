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

func TestCapabilitiesRejectUnknownProtocolAndMalformedCommands(t *testing.T) {
	if got := capabilitiesForProtocol("future-native-protocol"); got != (sdk.AgentCapabilities{}) {
		t.Fatalf("unknown protocol promised capabilities: %#v", got)
	}
	for _, command := range []any{[]any{}, []any{"not-launched", ""}, []any{"not-launched", nil}, 42} {
		got := CapabilitiesForConfig("claude", map[string]any{"command": command}, nil)
		if got != (sdk.AgentCapabilities{}) {
			t.Fatalf("malformed command promised native capabilities: %#v", got)
		}
	}
}

func TestOMPCapabilitiesDoNotOfferLaunchOnlyModeControl(t *testing.T) {
	session := &OMPManagedSession{}
	if err := session.SetMode(t.Context(), "ask"); err == nil {
		t.Fatal("OMP unexpectedly accepted a live approval mode change")
	}
	if caps := session.Capabilities(); caps.SupportsDynamicModes {
		t.Fatalf("launch-only modes were exposed as live controls: %#v", caps)
	}
}

func TestModeMetadataDoesNotOverrideExplicitUnattendedDenial(t *testing.T) {
	definitions := []ModeDefinition{{ID: "same", Label: "Inherited", ColorTier: "dangerous", IsUnattended: true}}
	observed := []ModeDefinition{{ID: "same", Label: "Native", IsUnattended: false, UnattendedExplicit: true}}
	modes := DecorateModes(observed, definitions)
	if len(modes) != 1 || modes[0].IsUnattended || modes[0].Label != "Native" || modes[0].ColorTier != "dangerous" {
		t.Fatalf("explicit native denial or inherited presentation lost: %#v", modes)
	}
}

type modeReportSession struct {
	ManagedSession
	modes []ModeDefinition
}

func (s *modeReportSession) AvailableModes() []ModeDefinition { return s.modes }

func TestModesForUnifiesConfiguredNativeUnknownAndExplicitEmpty(t *testing.T) {
	if modes := ModesFor("claude", nil); len(modes) == 0 {
		t.Fatal("static provider lost its configured modes")
	}
	reported := &modeReportSession{modes: []ModeDefinition{{ID: "native", Label: "Native"}}}
	if modes := ModesForConfig("derived", map[string]any{"extends": "acp"}, reported); len(modes) != 1 || modes[0].ID != "native" {
		t.Fatalf("configured native modes = %#v", modes)
	}
	empty := &modeReportSession{modes: []ModeDefinition{}}
	if modes := ModesForConfig("derived", map[string]any{"extends": "acp"}, empty); modes == nil || len(modes) != 0 {
		t.Fatalf("explicit empty modes became unknown: %#v", modes)
	}
	if modes := ModesForConfig("derived", map[string]any{"extends": "acp"}, nil); modes != nil {
		t.Fatalf("unknown dynamic modes invented an inventory: %#v", modes)
	}
	if modes := ModesForConfig("derived", map[string]any{"extends": "acp", "command": []any{"bad", ""}}, reported); modes != nil {
		t.Fatalf("malformed command returned modes: %#v", modes)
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
