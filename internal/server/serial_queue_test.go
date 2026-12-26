package server

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// The skills queue has to keep arrival order, not just mutual exclusion: two saves that arrive in
// one order must be applied in that order, so the last request the client sent is the selection
// left on disk.
func TestSerialQueueAppliesJobsInArrivalOrder(t *testing.T) {
	queue := newSerialQueue()
	queue.start()
	t.Cleanup(queue.stop)

	var mu sync.Mutex
	var order []int
	var running int
	var concurrent bool

	var wg sync.WaitGroup
	for index := 0; index < 50; index++ {
		wg.Add(1)
		queue.enqueue(func() {
			defer wg.Done()
			mu.Lock()
			running++
			if running > 1 {
				concurrent = true
			}
			mu.Unlock()

			mu.Lock()
			order = append(order, index)
			mu.Unlock()

			mu.Lock()
			running--
			mu.Unlock()
		})
	}
	wg.Wait()

	if concurrent {
		t.Fatal("two jobs ran at the same time")
	}
	if len(order) != 50 {
		t.Fatalf("ran %d jobs, want 50", len(order))
	}
	for index, got := range order {
		if got != index {
			t.Fatalf("job %d ran at position %d; arrival order was not kept", got, index)
		}
	}
}

// A nil queue means the server was built by hand (tests, one-off callers). Running the job inline
// keeps those callers working instead of panicking.
func TestSerialQueueNilRunsInline(t *testing.T) {
	var queue *serialQueue
	ran := false
	queue.enqueue(func() { ran = true })
	if !ran {
		t.Fatal("a nil queue must run the job inline")
	}
}

// Shutdown rejects work that arrives after it starts, drains the jobs that were already accepted
// in FIFO order, and does not return until the running job finishes.
func TestSerialQueueStopDrainsAcceptedJobsInOrderAndRejectsNewJobs(t *testing.T) {
	queue := newSerialQueue()
	queue.start()

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseFirstOnce sync.Once
	releaseFirstJob := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
	defer releaseFirstJob()
	var mu sync.Mutex
	var order []int
	job := func(index int, release <-chan struct{}) func() {
		return func() {
			if release != nil {
				close(firstStarted)
				<-release
			}
			mu.Lock()
			order = append(order, index)
			mu.Unlock()
		}
	}
	if !queue.enqueue(job(1, releaseFirst)) {
		t.Fatal("the queue rejected work before shutdown")
	}
	<-firstStarted
	for index := 2; index <= 4; index++ {
		if !queue.enqueue(job(index, nil)) {
			t.Fatalf("the queue rejected job %d before shutdown", index)
		}
	}

	stopDone := make(chan struct{})
	go func() {
		queue.stop()
		close(stopDone)
	}()

	// Wait until stop has started rejecting arrivals. Accepted jobs still wait for job 1.
	deadline := time.Now().Add(2 * time.Second)
	for queue.enqueue(func() {}) {
		if time.Now().After(deadline) {
			t.Fatal("queue never started rejecting jobs during stop")
		}
		runtime.Gosched()
	}
	select {
	case <-stopDone:
		t.Fatal("stop returned while an accepted job was still running")
	default:
	}
	releaseFirstJob()
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("stop did not return after accepted jobs drained")
	}

	mu.Lock()
	got := append([]int(nil), order...)
	mu.Unlock()
	want := []int{1, 2, 3, 4}
	if len(got) != len(want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("ran %v, want %v in FIFO order", got, want)
		}
	}
	var lateRan atomic.Bool
	if queue.enqueue(func() { lateRan.Store(true) }) {
		t.Fatal("queue accepted work after stop returned")
	}
	if lateRan.Load() {
		t.Fatal("a job enqueued after stop ran")
	}

	repeatDone := make(chan struct{})
	go func() {
		queue.stop()
		close(repeatDone)
	}()
	select {
	case <-repeatDone:
	case <-time.After(2 * time.Second):
		t.Fatal("repeated stop blocked")
	}
}

// Stopping after the queue has started must release its worker goroutine; synctest fails the
// test if the worker is still parked on the condition variable when the bubble ends.
func TestSerialQueueStopReleasesWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		queue := newSerialQueue()
		queue.start()
		ran := false
		if !queue.enqueue(func() { ran = true }) {
			t.Fatal("the queue rejected work before shutdown")
		}
		queue.stop()
		if !ran {
			t.Fatal("stop returned before the queued job ran")
		}
		queue.stop()
		if queue.enqueue(func() { t.Error("work ran after stop") }) {
			t.Fatal("the stopped queue accepted work")
		}
	})
}

// Stopping before start leaves no worker behind and still rejects later work.
func TestSerialQueueStopBeforeStartRejectsWork(t *testing.T) {
	queue := newSerialQueue()
	if queue.enqueue(func() { t.Error("a job ran before start") }) {
		t.Fatal("the queue promised to drain a job without a worker")
	}
	queue.stop()
	queue.start()
	ran := false
	if queue.enqueue(func() { ran = true }) {
		t.Fatal("a queue stopped before start accepted work")
	}
	if ran {
		t.Fatal("a job ran on a queue stopped before start")
	}
	queue.stop()
}

// Server shutdown stops the skills queue at the start of Close: accepted commands drain in FIFO
// order, new commands are rejected, and a repeated Close returns instead of blocking.
func TestServerCloseDrainsSkillsQueueAndRejectsNewWork(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var releaseFirstOnce sync.Once
	releaseFirstJob := func() { releaseFirstOnce.Do(func() { close(releaseFirst) }) }
	t.Cleanup(releaseFirstJob)
	var mu sync.Mutex
	var order []int
	if !srv.skillsQueue.enqueue(func() {
		close(firstStarted)
		<-releaseFirst
		mu.Lock()
		order = append(order, 1)
		mu.Unlock()
	}) {
		t.Fatal("the live skills queue rejected work")
	}
	<-firstStarted
	if !srv.skillsQueue.enqueue(func() {
		mu.Lock()
		order = append(order, 2)
		mu.Unlock()
	}) {
		t.Fatal("the live skills queue rejected queued work")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- srv.Close() }()
	deadline := time.Now().Add(2 * time.Second)
	for srv.skillsQueue.enqueue(func() {}) {
		if time.Now().After(deadline) {
			t.Fatal("server Close did not stop accepting skills work")
		}
		runtime.Gosched()
	}
	select {
	case err := <-closeDone:
		t.Fatalf("Close returned while an accepted skills command was still running: %v", err)
	default:
	}
	releaseFirstJob()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the skills command drained")
	}

	mu.Lock()
	got := append([]int(nil), order...)
	mu.Unlock()
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("skills commands ran in order %v, want [1 2]", got)
	}
	lateRan := false
	if srv.skillsQueue.enqueue(func() { lateRan = true }) {
		t.Fatal("the skills queue accepted work after Close")
	}
	if lateRan {
		t.Fatal("a skills command ran after Close")
	}

	repeatDone := make(chan error, 1)
	go func() { repeatDone <- srv.Close() }()
	select {
	case err := <-repeatDone:
		if err != nil {
			t.Fatalf("repeated Close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("repeated server Close blocked")
	}
}

// Enqueue racing stop must either be accepted and run before stop returns, or be rejected.
func TestSerialQueueStopRacesEnqueue(t *testing.T) {
	for round := 0; round < 25; round++ {
		queue := newSerialQueue()
		queue.start()
		release := make(chan struct{})
		var accepted atomic.Int64
		var ran atomic.Int64
		var wg sync.WaitGroup
		for index := 0; index < 8; index++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-release
				if queue.enqueue(func() { ran.Add(1) }) {
					accepted.Add(1)
				}
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-release
			queue.stop()
		}()
		close(release)
		wg.Wait()
		queue.stop()
		if accepted.Load() != ran.Load() {
			t.Fatalf("round %d: accepted %d jobs but ran %d", round, accepted.Load(), ran.Load())
		}
	}
}
