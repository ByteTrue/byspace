package server

import (
	"sync"
	"testing"

	"github.com/ByteTrue/byspace/internal/terminal"
)

// A session's publisher copies its subscriber list under its own lock and delivers after
// releasing it, so a callback it captured can run after the subscription was dropped and the
// sender's channel closed. Delivering to a closed channel panics, and a panic on the publisher
// goroutine takes the whole daemon down.
func TestTerminalOutputBufferIgnoresAPublishThatArrivesAfterClose(t *testing.T) {
	buffer := newTerminalOutputBuffer()
	publish := buffer.publish // what the publisher captured before the subscription was dropped
	buffer.close()

	publish(terminal.OutputEvent{Data: []byte("late"), Revision: 7})

	if got := buffer.take(); len(got) != 0 {
		t.Fatalf("events accepted after close = %d, want 0", len(got))
	}
	if _, open := <-buffer.signals(); open {
		t.Fatal("the sender's channel must be closed")
	}
}

func TestTerminalOutputBufferBuffersAndSignalsBeforeClose(t *testing.T) {
	buffer := newTerminalOutputBuffer()
	buffer.publish(terminal.OutputEvent{Data: []byte("a"), Revision: 1})
	buffer.publish(terminal.OutputEvent{Data: []byte("b"), Revision: 2})

	select {
	case <-buffer.signals():
	default:
		t.Fatal("publish must signal the sender")
	}
	got := buffer.take()
	if len(got) != 2 || string(got[0].Data) != "a" || string(got[1].Data) != "b" {
		t.Fatalf("events = %#v, want a then b", got)
	}
	if again := buffer.take(); len(again) != 0 {
		t.Fatalf("take must empty the buffer, left %d", len(again))
	}
}

func TestTerminalOutputBufferDrainsPendingBatchOnClose(t *testing.T) {
	buffer := newTerminalOutputBuffer()
	buffer.publish(terminal.OutputEvent{Data: []byte("last"), Revision: 3})
	buffer.close()
	buffer.publish(terminal.OutputEvent{Data: []byte("late"), Revision: 4})
	var output string
	for range buffer.signals() {
		for _, event := range buffer.take() {
			output += string(event.Data)
		}
	}
	if output != "last" {
		t.Fatalf("drained %q", output)
	}
}

func TestTerminalOutputBufferSurvivesPublishesRacingClose(t *testing.T) {
	for round := 0; round < 200; round++ {
		buffer := newTerminalOutputBuffer()
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				buffer.publish(terminal.OutputEvent{Data: []byte("x"), Revision: 1})
			}()
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			buffer.close()
			buffer.close()
		}()
		close(start)
		wg.Wait()
	}
}

func TestStalledViewerDropsQueuedBytesUntilCatchup(t *testing.T) {
	buffer := newTerminalOutputBuffer()
	for i := 1; i <= 10; i++ {
		buffer.publish(terminal.OutputEvent{Revision: int64(i), Data: make([]byte, 64*1024)})
	}
	batch := buffer.take()
	if len(batch) != 1 || batch[0].Data != nil || batch[0].Revision != 10 {
		t.Fatalf("want one catch-up through revision 10, got %d events", len(batch))
	}
}
