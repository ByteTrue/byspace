package server

import (
	"sync"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// terminalOutputBuffer collects the output events of one terminal subscription until the single
// sender goroutine streams them to the client.
//
// A session's publisher copies its subscriber list before it delivers, so a subscription callback
// can run after the subscription was dropped: publish must therefore tolerate close having
// happened, and close must tolerate a publish in flight.
type terminalOutputBuffer struct {
	mu     sync.Mutex
	events []terminal.OutputEvent
	signal chan struct{}
	closed bool
}

func newTerminalOutputBuffer() *terminalOutputBuffer {
	return &terminalOutputBuffer{signal: make(chan struct{}, 1)}
}

// publish is the terminal subscription callback. It runs on the session's publisher goroutine.
//
// The check and the send both happen under the lock: a send on a closed channel panics even
// inside a non-blocking select, and close takes the same lock, so a callback the publisher
// captured before the subscription was dropped becomes a no-op instead of crashing the daemon.
func (b *terminalOutputBuffer) publish(ev terminal.OutputEvent) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.events = append(b.events, ev)
	select {
	case b.signal <- struct{}{}:
	default:
	}
}

// take removes and returns the events published since the last call.
func (b *terminalOutputBuffer) take() []terminal.OutputEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch := b.events
	b.events = nil
	return batch
}

// signals is the channel the sender goroutine ranges over.
func (b *terminalOutputBuffer) signals() <-chan struct{} { return b.signal }

// close ends the subscription and releases the sender goroutine. It is safe to call more than once
// and while a publisher is inside publish.
func (b *terminalOutputBuffer) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	close(b.signal)
}
