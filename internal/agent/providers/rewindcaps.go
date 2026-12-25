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

// SupportsRewindBoth reports the combined mode: it needs both halves, so it is only available when both are.
func (r RewindCapabilities) SupportsRewindBoth() bool {
	return r.Both || (r.Conversation && r.Files)
}
