package providers

import "testing"

func TestPermissionRecycledBeforeAdapterReservation(t *testing.T) {
	first := map[string]any{"id": "same", "kind": "tool"}
	replacement := map[string]any{"id": "same", "kind": "tool"}
	s := &CodexSession{pendingPermissions: map[string]map[string]any{"same": replacement}, permissionRPCIDs: map[string]any{"same": 1}}
	if err := s.RespondToPendingPermission("same", map[string]any{"behavior": "allow"}, first); err == nil || len(s.PendingPermissions()) != 1 {
		t.Fatal("response claimed a recycled native identifier")
	}
}
