package providers

import (
	"github.com/ByteTrue/byspace/internal/agent/sdk"
	"testing"
)

func TestRewindCapabilitiesForUnloadedAdapters(t *testing.T) {
	for _, protocol := range []sdk.Protocol{sdk.ProtocolPiRPC, sdk.ProtocolCodexRPC, sdk.ProtocolOMPRPC, sdk.ProtocolMockNative} {
		if got := CapabilitiesForProtocol(protocol).Rewind; got != (RewindCapabilities{Conversation: true}) {
			t.Errorf("%s = %+v, want conversation only", protocol, got)
		}
	}
	if got := CapabilitiesForProtocol(sdk.ProtocolClaudeStream).Rewind; !got.Conversation || !got.Files || !got.SupportsRewindBoth() {
		t.Errorf("Claude = %+v", got)
	}
	for _, protocol := range []sdk.Protocol{sdk.ProtocolACP, sdk.ProtocolOpenCodeHTTP, sdk.ProtocolMSP, "unknown"} {
		if got := CapabilitiesForProtocol(protocol).Rewind; got != (RewindCapabilities{}) {
			t.Errorf("%s = %+v, cannot promise rewind before negotiation", protocol, got)
		}
	}
}

// The combined mode is only available when both halves are.
func TestSupportsRewindBoth(t *testing.T) {
	if (RewindCapabilities{Conversation: true, Files: true}).SupportsRewindBoth() != true {
		t.Fatal("both should be available")
	}
	if (RewindCapabilities{Conversation: true}).SupportsRewindBoth() {
		t.Fatal("conversation-only must not claim both")
	}
	if (RewindCapabilities{Files: true}).SupportsRewindBoth() {
		t.Fatal("files-only must not claim both")
	}
}
