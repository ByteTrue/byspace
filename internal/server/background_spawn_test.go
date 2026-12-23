package server

import (
	"sync"
	"testing"
	"time"
)

// A message handler is not tracked by bgWg, so it can still be finishing when shutdown starts, and
// it spawns background naming work. Close waits on bgWg, so a spawn that arrives after Close has
// begun must be refused: a WaitGroup Add running concurrently with that Wait is a data race the
// runtime can panic on.
func TestSpawnAutoNameIsRefusedOnceTheServerHasClosed(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}

	ran := make(chan struct{})
	if srv.spawnAutoName(func() { close(ran) }) {
		t.Fatal("spawnAutoName reported a start after the server closed")
	}
	select {
	case <-ran:
		t.Fatal("a naming goroutine started after the server closed")
	case <-time.After(200 * time.Millisecond):
	}
}

// The race detector caught this as a real shutdown race: a handler that is still finishing calls
// spawnAutoName while Close is inside bgWg.Wait. Run both at once; neither a race nor a WaitGroup
// misuse panic may come out.
func TestSpawnAutoNameDoesNotRaceCloseWaitingOnBackgroundWork(t *testing.T) {
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	for round := 0; round < 25; round++ {
		srv, err := New(isolatedServerOptions(t, Options{HomeDir: t.TempDir(), Version: "test"}))
		if err != nil {
			t.Fatal(err)
		}
		release := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-release
				srv.spawnAutoName(func() {})
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-release
			_ = srv.Close()
		}()
		close(release)
		wg.Wait()
	}
}
