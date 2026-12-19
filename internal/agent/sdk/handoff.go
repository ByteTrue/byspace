package sdk

import "context"

// HandoffCapabilities describes what a provider session can do for a stored Chief handoff.
// The idle checkpoint is provider-neutral; a provider only declares whether a fresh session can
// receive that context before the next user turn.
type HandoffCapabilities struct {
	SeedContext bool `json:"seedContext"`
}

// HandoffCapabilityReporter is implemented by provider sessions whose handoff support depends on
// the negotiated provider version or configuration.
type HandoffCapabilityReporter interface {
	HandoffCapabilities() HandoffCapabilities
}

// HandoffContextSeeder seeds hidden background context into a fresh session without starting a
// model turn or showing a synthetic user message.
type HandoffContextSeeder interface {
	SeedHandoffContext(ctx context.Context, text string) error
}
