package tunnel

import (
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type manualAckTimer struct {
	mu      sync.Mutex
	fn      func()
	stopped bool
}

func (t *manualAckTimer) Stop() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	wasActive := !t.stopped
	t.stopped = true
	return wasActive
}

func (t *manualAckTimer) isStopped() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stopped
}

func (t *manualAckTimer) fire() {
	t.fn()
}

type fakeAckScheduler struct {
	mu     sync.Mutex
	timers []*manualAckTimer
	armed  chan *manualAckTimer
}

func newFakeAckScheduler() *fakeAckScheduler {
	return &fakeAckScheduler{armed: make(chan *manualAckTimer, 16)}
}

func (s *fakeAckScheduler) after(_ time.Duration, fn func()) ackTimer {
	timer := &manualAckTimer{fn: fn}
	s.mu.Lock()
	s.timers = append(s.timers, timer)
	s.mu.Unlock()
	s.armed <- timer
	return timer
}

func (s *fakeAckScheduler) waitArmed(t *testing.T) *manualAckTimer {
	t.Helper()
	select {
	case timer := <-s.armed:
		return timer
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for ACK timer to arm")
		return nil
	}
}

func (s *fakeAckScheduler) waitStopped(t *testing.T, timer *manualAckTimer) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for !timer.isStopped() {
		select {
		case <-deadline:
			t.Fatal("timed out waiting for ACK timer to stop")
		default:
			time.Sleep(time.Millisecond)
		}
	}
}

type ackTestHarness struct {
	manager   *Manager
	conn      net.Conn
	in        chan Frame
	out       chan Frame
	streamID  string
	scheduler *fakeAckScheduler
	logMu     sync.Mutex
	logs      []string
}

func newAckTestHarness(t *testing.T) *ackTestHarness {
	t.Helper()
	requireTCP(t)
	h := &ackTestHarness{
		in:        make(chan Frame, 256),
		out:       make(chan Frame, 256),
		scheduler: newFakeAckScheduler(),
	}
	h.manager = NewManager("peer-ack", "", func(format string, _ ...any) {
		h.logMu.Lock()
		h.logs = append(h.logs, format)
		h.logMu.Unlock()
	})
	h.manager.afterFn = h.scheduler.after
	t.Cleanup(func() { _ = h.manager.Close() })

	if _, err := h.manager.AddForward(ForwardConfig{RemotePort: 4100, Label: "api"}); err != nil {
		t.Fatal(err)
	}
	port, _ := h.manager.LocalPort(4100)
	h.manager.SetPeer(&chanPeer{send: h.out, recv: h.in})

	conn, err := net.Dial("tcp", "127.0.0.1:"+itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	h.conn = conn
	t.Cleanup(func() { _ = conn.Close() })
	h.streamID = waitStreamID(t, h.out)
	h.in <- Frame{Opcode: OpcodeOpenAck, TunnelID: h.streamID, Payload: EncodeOpenAck(true, "")}
	waitResumeAck(t, h.out, h.streamID, 0)
	return h
}

func waitResumeAck(t *testing.T, out <-chan Frame, id string, want uint64) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f := <-out:
			if f.Opcode == OpcodeResumeAck && f.TunnelID == id {
				if got := binary.BigEndian.Uint64(f.Payload); got != want {
					t.Fatalf("ResumeAck = %d, want %d", got, want)
				}
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for ResumeAck(%d)", want)
		}
	}
}

func waitDataAck(t *testing.T, out <-chan Frame, id string) uint64 {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f := <-out:
			if f.Opcode == OpcodeDataAck && f.TunnelID == id && len(f.Payload) == 8 {
				return binary.BigEndian.Uint64(f.Payload)
			}
		case <-deadline:
			t.Fatal("timed out waiting for DataAck")
		}
	}
}

func drainAcks(out <-chan Frame, id string) []uint64 {
	var acks []uint64
	for {
		select {
		case f := <-out:
			if f.Opcode == OpcodeDataAck && f.TunnelID == id && len(f.Payload) == 8 {
				acks = append(acks, binary.BigEndian.Uint64(f.Payload))
			}
		default:
			return acks
		}
	}
}

func sequencedFrameFor(id string, seq uint64, payload []byte) Frame {
	return Frame{
		Opcode:   OpcodeDataDownstreamSeq,
		TunnelID: id,
		Payload:  encodeSequencedPayload(sequencedFrame{Sequence: seq, Payload: payload}),
	}
}

func TestSequencedAckCoalescesSmallBurstAndDropsPerFrameLog(t *testing.T) {
	h := newAckTestHarness(t)

	const count = 10
	want := strings.Repeat("tok!", count)
	for seq := uint64(0); seq < count; seq++ {
		h.in <- sequencedFrameFor(h.streamID, seq, []byte("tok!"))
	}

	got := make([]byte, len(want))
	_ = h.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(h.conn, got); err != nil {
		t.Fatalf("local client stalled waiting for downstream bytes: %v", err)
	}
	if string(got) != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	timer := h.scheduler.waitArmed(t)
	if early := drainAcks(h.out, h.streamID); len(early) != 0 {
		t.Fatalf("expected no immediate ACK before timer fires, got %v", early)
	}

	timer.fire()
	if ack := waitDataAck(t, h.out, h.streamID); ack != count {
		t.Fatalf("coalesced DataAck = %d, want %d", ack, count)
	}

	h.logMu.Lock()
	defer h.logMu.Unlock()
	for _, entry := range h.logs {
		if strings.Contains(entry, "data received") {
			t.Fatalf("unexpected per-frame log format: %q", entry)
		}
	}
}

func TestSequencedAckFlushesAtFrameAndByteThresholds(t *testing.T) {
	h := newAckTestHarness(t)
	drain := make(chan struct{})
	go func() {
		defer close(drain)
		_, _ = io.Copy(io.Discard, h.conn)
	}()

	for seq := uint64(0); seq < tunnelAckFrameThreshold; seq++ {
		h.in <- sequencedFrameFor(h.streamID, seq, []byte("x"))
	}
	if ack := waitDataAck(t, h.out, h.streamID); ack != tunnelAckFrameThreshold {
		t.Fatalf("frame-threshold DataAck = %d, want %d", ack, tunnelAckFrameThreshold)
	}

	const bigChunks = 16
	chunk := make([]byte, tunnelAckByteThreshold/bigChunks)
	for i := uint64(0); i < bigChunks; i++ {
		h.in <- sequencedFrameFor(h.streamID, tunnelAckFrameThreshold+i, chunk)
	}
	want := uint64(tunnelAckFrameThreshold + bigChunks)
	if ack := waitDataAck(t, h.out, h.streamID); ack != want {
		t.Fatalf("byte-threshold DataAck = %d, want %d", ack, want)
	}

	_ = h.conn.Close()
	<-drain
}

func TestSequencedAckCancelsTimerOnStreamClose(t *testing.T) {
	h := newAckTestHarness(t)
	for seq := uint64(0); seq < 3; seq++ {
		h.in <- sequencedFrameFor(h.streamID, seq, []byte("hi"))
	}
	timer := h.scheduler.waitArmed(t)
	h.in <- Frame{Opcode: OpcodeClose, TunnelID: h.streamID}

	got := make([]byte, 6)
	_ = h.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(h.conn, got); err != nil {
		t.Fatalf("read before close failed: %v", err)
	}

	h.scheduler.waitStopped(t, timer)
	timer.fire()
	if acks := drainAcks(h.out, h.streamID); len(acks) != 0 {
		t.Fatalf("expected no stale ACK after stream close, got %v", acks)
	}
}

func TestSequencedAckCancelsTimerOnResumeAndTeardown(t *testing.T) {
	h := newAckTestHarness(t)
	for seq := uint64(0); seq < 2; seq++ {
		h.in <- sequencedFrameFor(h.streamID, seq, []byte("ab"))
	}
	resumeTimer := h.scheduler.waitArmed(t)
	h.in <- Frame{Opcode: OpcodeResume, TunnelID: h.streamID}
	waitResumeAck(t, h.out, h.streamID, 2)
	h.scheduler.waitStopped(t, resumeTimer)
	resumeTimer.fire()
	if acks := drainAcks(h.out, h.streamID); len(acks) != 0 {
		t.Fatalf("expected no stale ACK after OpcodeResume, got %v", acks)
	}

	h.in <- sequencedFrameFor(h.streamID, 2, []byte("cd"))
	teardownTimer := h.scheduler.waitArmed(t)
	got := make([]byte, 6)
	_ = h.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(h.conn, got); err != nil {
		t.Fatalf("read before teardown failed: %v", err)
	}
	if err := h.manager.Close(); err != nil {
		t.Fatal(err)
	}
	h.scheduler.waitStopped(t, teardownTimer)
	teardownTimer.fire()
	if acks := drainAcks(h.out, h.streamID); len(acks) != 0 {
		t.Fatalf("expected no stale ACK after Manager.Close, got %v", acks)
	}
}

func TestSequencedAckCancelsTimerOnPeerReplacement(t *testing.T) {
	h := newAckTestHarness(t)
	h.in <- sequencedFrameFor(h.streamID, 0, []byte("xy"))
	timer := h.scheduler.waitArmed(t)
	got := make([]byte, 2)
	_ = h.conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(h.conn, got); err != nil {
		t.Fatalf("read failed: %v", err)
	}

	nextIn := make(chan Frame, 16)
	nextOut := make(chan Frame, 16)
	h.manager.SetPeer(&chanPeer{send: nextOut, recv: nextIn})
	h.scheduler.waitStopped(t, timer)
	timer.fire()
	if acks := drainAcks(h.out, h.streamID); len(acks) != 0 {
		t.Fatalf("expected no stale ACK on replaced peer, got %v", acks)
	}
	if acks := drainAcks(nextOut, h.streamID); len(acks) != 0 {
		t.Fatalf("expected no stale ACK on new peer, got %v", acks)
	}
}
