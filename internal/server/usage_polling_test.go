package server

import (
	"sync"
	"testing"
)

// A turn can end from more than one goroutine at once: the provider's event stream reports
// process_exit while the prompt call returns its own error, and both stop the usage sampler.
// Closing the same channel twice panics, so the hand-off has to be atomic.
func TestStopUsagePollingStopsTheSamplerOnceAcrossConcurrentTurnEnds(t *testing.T) {
	for round := 0; round < 200; round++ {
		mp := &managedPi{usageStop: make(chan struct{})}
		release := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-release
				mp.stopUsagePolling()
			}()
		}
		close(release)
		wg.Wait()
		if mp.usageStop != nil {
			t.Fatalf("round %d: the sampler is still marked active after every caller stopped it", round)
		}
	}
}
