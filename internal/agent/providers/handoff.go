package providers

import (
	"context"
	"errors"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func HandoffCapabilitiesFor(session ManagedSession) sdk.HandoffCapabilities {
	if session == nil {
		return sdk.HandoffCapabilities{}
	}
	if reporter, ok := session.(sdk.HandoffCapabilityReporter); ok {
		return reporter.HandoffCapabilities()
	}
	return sdk.HandoffCapabilities{}
}

func SeedHandoffContext(ctx context.Context, session ManagedSession, text string) error {
	seeder, ok := session.(sdk.HandoffContextSeeder)
	if !ok {
		return errors.New("provider session does not support seeding handoff context")
	}
	return seeder.SeedHandoffContext(ctx, text)
}
