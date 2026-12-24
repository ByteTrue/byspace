package server

import (
	"testing"
)

// A subscribed session is recorded so live label updates reach only clients that asked for them.
func TestLabelSubscribeIsRecorded(t *testing.T) {
	srv := newCleanTestServer(t)
	if got := srv.labelSubscriberCount(); got != 0 {
		t.Fatalf("count = %d", got)
	}
	sink := &recordingSink{}
	srv.mu.Lock()
	srv.connections[sink] = true
	srv.mu.Unlock()
	srv.addLabelSubscriber(sink)
	if got := srv.labelSubscriberCount(); got != 1 {
		t.Fatalf("count = %d", got)
	}
	// Adding twice is idempotent: a reconnecting client must not inflate the count.
	srv.addLabelSubscriber(sink)
	if got := srv.labelSubscriberCount(); got != 1 {
		t.Fatalf("count after re-subscribe = %d", got)
	}
	srv.removeLabelSubscriber(sink)
	if got := srv.labelSubscriberCount(); got != 0 {
		t.Fatalf("count after removal = %d", got)
	}
}
