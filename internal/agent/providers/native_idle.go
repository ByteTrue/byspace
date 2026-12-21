package providers

import "sync"

// nativeIdleActivity invalidates an observation even when work starts and finishes while the
// native state request is in flight. Its lock is independent of the session's state lock.
type nativeIdleActivity struct {
	mu       sync.Mutex
	revision uint64
	active   int
}

func (a *nativeIdleActivity) begin() func() {
	a.mu.Lock()
	a.revision++
	a.active++
	a.mu.Unlock()
	return func() { a.mu.Lock(); a.revision++; a.active--; a.mu.Unlock() }
}

func (a *nativeIdleActivity) snapshot() (uint64, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.revision, a.active == 0
}

func nativeWorkTerminal(status string) bool {
	return status == "completed" || status == "failed" || status == "canceled"
}
