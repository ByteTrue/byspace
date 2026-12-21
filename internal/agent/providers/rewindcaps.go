package providers

// RewindCapabilities says which rewind modes a provider actually implements.
//
// The capability is a promise the client renders a button from. Declaring rewind everywhere makes the button
// appear for providers that cannot do it, and pressing it fails — which reads as the app being broken rather
// than the feature being unavailable.
//
// These values describe what THIS daemon implements, not what the provider could do in principle.
type RewindCapabilities struct {
	Conversation bool
	// Files means file-only rewind. Both means one atomic conversation+file operation.
	Files bool
	Both  bool
}

// RewindCapabilitiesFor returns a provider's rewind support.
func RewindCapabilitiesFor(provider string) RewindCapabilities {
	switch provider {
	case "pi":
		// Conversation rewind goes through the integration extension's tree navigation, which is pi's
		// mechanism; files are not restored.
		return RewindCapabilities{Conversation: true}
	case "opencode":
		// A loaded session narrows this by native API version. Never advertise file-only rewind.
		return RewindCapabilities{Conversation: true, Both: true}
	case "omp":
		return RewindCapabilities{Conversation: true}
	case "codex":
		// `thread/rollback` drops turns from the thread; the working tree is untouched.
		return RewindCapabilities{Conversation: true}
	case "claude":
		return RewindCapabilities{Conversation: true, Files: true}
	case "mock":
		// The scripted provider truncates its own timeline. It has no native file checkpoints.
		return RewindCapabilities{Conversation: true}
	default:
		// Everything else: no rewind. Claiming it is worse than not offering it.
		return RewindCapabilities{}
	}
}

// SupportsRewindBoth reports the combined mode: it needs both halves, so it is only available when both are.
func (r RewindCapabilities) SupportsRewindBoth() bool {
	return r.Both || (r.Conversation && r.Files)
}
