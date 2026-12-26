package server

import (
	"context"
	"slices"
	"sync"
)

type serialJob struct {
	ctx context.Context
	run func()
}

// serialQueue runs jobs one at a time in the order they were enqueued.
//
// The skills commands need both properties: they must not interleave (each one plans from a
// snapshot of the skills on disk and then copies and deletes to match it), and they must apply in
// arrival order (two concurrent saves must leave the selection the client sent last). A mutex
// gives the first property only: whichever goroutine reaches the lock first wins, so the earlier
// selection could end up on disk. Node gets both by chaining every command onto one promise queue,
// which is what this reproduces without blocking the socket's read loop.
type serialQueue struct {
	mu       sync.Mutex
	cond     *sync.Cond
	pending  []serialJob
	started  bool
	stopping bool
	done     chan struct{}
}

func newSerialQueue() *serialQueue {
	queue := &serialQueue{done: make(chan struct{})}
	queue.cond = sync.NewCond(&queue.mu)
	return queue
}

// start launches the worker. Call it once.
func (q *serialQueue) start() {
	q.mu.Lock()
	if q.started || q.stopping {
		q.mu.Unlock()
		return
	}
	q.started = true
	q.mu.Unlock()
	go q.run()
}

// enqueue accepts a job only while the worker can drain it.
func (q *serialQueue) enqueue(job func()) bool {
	return q.enqueueFor(context.Background(), job)
}

func (q *serialQueue) enqueueFor(ctx context.Context, job func()) bool {
	if q == nil {
		if ctx.Err() != nil {
			return false
		}
		job()
		return true
	}
	q.mu.Lock()
	if !q.started || q.stopping || ctx.Err() != nil {
		q.mu.Unlock()
		return false
	}
	q.pending = append(q.pending, serialJob{ctx, job})
	q.mu.Unlock()
	q.cond.Signal()
	return true
}

// Drop captured frames on disconnect even when an earlier job is blocked. The
// context check in enqueueFor covers an arrival racing this sweep.
func (q *serialQueue) discardCanceled() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.pending = slices.DeleteFunc(q.pending, func(job serialJob) bool { return job.ctx.Err() != nil })
	q.mu.Unlock()
}

// stop rejects new jobs, drains the ones already accepted in arrival order, and waits for the
// worker to exit. It is safe to call repeatedly or concurrently.
func (q *serialQueue) stop() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.stopping = true
	q.cond.Broadcast()
	started := q.started
	q.mu.Unlock()
	if started {
		<-q.done
	}
}

func (q *serialQueue) run() {
	defer close(q.done)
	for {
		q.mu.Lock()
		for len(q.pending) == 0 && !q.stopping {
			q.cond.Wait()
		}
		if len(q.pending) == 0 {
			q.mu.Unlock()
			return
		}
		job := q.pending[0]
		q.pending[0] = serialJob{}
		q.pending = q.pending[1:]
		q.mu.Unlock()
		if job.ctx.Err() == nil {
			job.run()
		}
	}
}
