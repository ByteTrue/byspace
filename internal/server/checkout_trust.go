package server

import (
	"github.com/ByteTrue/byspace/internal/store"
	"github.com/ByteTrue/byspace/internal/workspace"
)

func changeRequestSource(intent workspace.WorktreeIntent, checkoutID string) *store.UntrustedSource {
	if intent.ChangeRequestNumber <= 0 || (!intent.IsCrossRepository && !intent.UnverifiedHead) {
		return nil
	}
	head := intent.HeadRepository
	if head == "" {
		head = "unknown repository"
	}
	return &store.UntrustedSource{CheckoutID: checkoutID, Kind: "change_request", Forge: intent.Forge, Number: intent.ChangeRequestNumber, HeadRepository: head}
}

func sameSource(a, b *store.UntrustedSource) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// The per-worktree Git directory follows aliases. Approval lives in the daemon
// record and names a specific checkout, never just a reusable path or PR number.
func checkoutBlock(rec store.WorkspaceRecord) (*store.UntrustedSource, error) {
	source, err := workspace.ReadAutomationSource(rec.Cwd)
	if err != nil {
		return rec.UntrustedSource, err
	}
	if source != nil {
		if sameSource(source, rec.ApprovedSource) {
			return nil, nil
		}
		return source, nil
	}
	if rec.UntrustedSource.IsBlocked() && !sameSource(rec.UntrustedSource, rec.ApprovedSource) {
		return rec.UntrustedSource, nil
	}
	return nil, nil
}
