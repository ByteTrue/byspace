package relay

import (
	"context"
	"strconv"
	"sync"
	"testing"
)

type capacityCase struct {
	name        string
	count, size int
}

func TestFrameBufferRejectsOverflowAndPreservesAdmittedFrames(t *testing.T) {
	for _, tc := range []capacityCase{
		{"frame count", 200, 1},
		{"connection bytes", 4, 1 << 20},
		{"oversized", 0, 4<<20 + 1},
	} {
		t.Run(tc.name, func(t *testing.T) { checkConnectionCapacity(t, tc) })
	}
}

func checkConnectionCapacity(t *testing.T, tc capacityCase) {
	r, b, room := Router{}, NewFrameBuffer(), testRoom{}
	c := &deliveryPeer{id: "x"}
	client := deliveryConn(t, "client", "x")
	data := make([]byte, tc.size)
	for i := 0; i <= tc.count; i++ {
		if c.closed != 0 {
			t.Fatalf("early close %d before frame %d", c.closed, i+1)
		}
		data[0] = byte(i)
		r.Message(t.Context(), room, b, c, client, MessageBinary, data)
	}
	if c.closed != 1013 {
		t.Fatalf("overflow close %d, want 1013", c.closed)
	}
	got := 0
	p := &deliveryPeer{id: "x", write: func(_ context.Context, mt MessageType, frame []byte) error {
		changed := mt != MessageBinary || len(frame) != tc.size || frame[0] != byte(got)
		if changed {
			t.Fatalf("frame %d changed", got)
		}
		got++
		return nil
	}}
	r.Connected(t.Context(), room, b, p, deliveryConn(t, "server", "x"))
	if got != tc.count {
		t.Fatalf("sent %d, want %d", got, tc.count)
	}
}

func TestFrameBufferRoomLimitsAndReclamation(t *testing.T) {
	for _, tc := range []capacityCase{
		{"connections", 256, 0},
		{"room bytes", 8, 4 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) { checkRoomCapacity(t, tc) })
	}
}

func checkRoomCapacity(t *testing.T, tc capacityCase) {
	r, b, room := Router{}, NewFrameBuffer(), testRoom{}
	data := make([]byte, tc.size)
	offer := func(id string, want StatusCode) {
		t.Helper()
		c := &deliveryPeer{id: id}
		r.Message(t.Context(), room, b, c, deliveryConn(t, "client", id), MessageBinary, data)
		if c.closed != want {
			t.Fatalf("%s close %d, want %d", id, c.closed, want)
		}
	}
	for i := 0; i < tc.count; i++ {
		offer(strconv.Itoa(i), 0)
	}
	offer("full", 1013)
	var writers sync.WaitGroup
	started, release := make(chan struct{}, tc.count), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release); writers.Wait() })
	defer resume()
	for i := range tc.count {
		id := strconv.Itoa(i)
		server := deliveryConn(t, "server", id)
		p := &deliveryPeer{id: id, write: func(context.Context, MessageType, []byte) error {
			started <- struct{}{}
			<-release
			return nil
		}}
		writers.Go(func() { r.Connected(t.Context(), room, b, p, server) })
	}
	for range tc.count {
		<-started
	}
	offer("all-in-flight", 1013)
	r.Disconnected(t.Context(), room, b, deliveryConn(t, "client", "0"))
	offer("retired-still-in-flight", 1013)
	resume()
	for i := range tc.count {
		offer(strconv.Itoa(i), 0)
	}
	offer("full-again", 1013)
	r.Disconnected(t.Context(), room, b, deliveryConn(t, "client", "0"))
	offer("after-drop", 0)
}
