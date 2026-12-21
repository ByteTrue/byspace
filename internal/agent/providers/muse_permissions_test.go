package providers

import "testing"

func TestMusePendingPermissionsIncludesApprovalsAndQuestions(t *testing.T) {
	s := &MuseSession{pendingPermissions: map[string]map[string]any{"a": {}}, pendingQuestions: map[string]map[string]any{"q": {}}}
	if got := len(s.PendingPermissions()); got != 2 {
		t.Fatalf("pending=%v", got)
	}
}
