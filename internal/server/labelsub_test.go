package server

import "testing"

// A second list refreshes the existing subscription. A late handler must not
// recreate the writer or send another snapshot after the connection was removed.
func TestLabelSubscribeIsRecorded(t *testing.T) {
	srv := newLabelSyncTestServer(t, t.TempDir())
	sink := &recordingSink{}
	registerLabelTestConnection(srv, sink)
	if got := srv.labelSubscriberCount(); got != 0 {
		t.Fatalf("count = %d", got)
	}
	for _, id := range []string{"subscribe", "refresh"} {
		srv.handleSessionMessage(t.Context(), sink, mustLabelSessionRaw(t, labelListRequest(id, nil)))
		response := decodeLastSessionPayload(t, sink, "workspace.label.list.response")
		if response["requestId"] != id {
			t.Fatalf("%s: response = %v", id, response)
		}
		if got := srv.labelSubscriberCount(); got != 1 {
			t.Fatalf("count after %s = %d, want 1", id, got)
		}
	}
	srv.cleanupConnection(sink)
	if got := srv.labelSubscriberCount(); got != 0 {
		t.Fatalf("count after removal = %d", got)
	}
	srv.handleSessionMessage(t.Context(), sink, mustLabelSessionRaw(t, labelListRequest("late", nil)))
	if got := sink.count(); got != 2 {
		t.Fatalf("writes after disconnect: got %d total frames, want only subscribe and refresh", got)
	}
}
