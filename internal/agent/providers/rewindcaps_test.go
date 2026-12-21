package providers

import "testing"

// A capability is a promise the client renders a button from. Claiming rewind everywhere made the button appear
// for providers that cannot do it, and pressing it fails — which reads as the app being broken.
func TestRewindCapabilitiesFor(t *testing.T) {
	pi := RewindCapabilitiesFor("pi")
	if !pi.Conversation || pi.Files {
		t.Fatalf("pi = %+v: the tree extension rewinds the conversation, not the working tree", pi)
	}
	if pi.SupportsRewindBoth() {
		t.Fatal("both needs both halves")
	}

	// OpenCode never advertises file-only rewind; its loaded session narrows conversation support by version.
	if opencode := RewindCapabilitiesFor("opencode"); !opencode.Conversation || opencode.Files || !opencode.SupportsRewindBoth() {
		t.Fatalf("opencode = %+v", opencode)
	}
	if codex := RewindCapabilitiesFor("codex"); !codex.Conversation || codex.Files {
		t.Fatalf("codex = %+v", codex)
	}

	// Non-built-in providers (copilot/omp connect through ACP, cursor and unknown are custom)
	// honestly report nothing. Claude restores its own checkpointed files and forks the transcript.
	if claude := RewindCapabilitiesFor("claude"); !claude.Conversation || !claude.Files {
		t.Fatalf("claude = %+v", claude)
	}

	if omp := RewindCapabilitiesFor("omp"); !omp.Conversation || omp.Files || omp.SupportsRewindBoth() {
		t.Fatalf("omp = %+v, want conversation-only rewind", omp)
	}
	for _, provider := range []string{"copilot", "cursor", "unknown"} {
		caps := RewindCapabilitiesFor(provider)
		if caps.Conversation || caps.Files || caps.SupportsRewindBoth() {
			t.Fatalf("%s = %+v, want no rewind", provider, caps)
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
