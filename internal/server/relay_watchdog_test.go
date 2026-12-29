package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestRelayControlChannelSurvivesASilentRelay pins the watchdog's liveness signal.
//
// The control channel sends one `sync` when the daemon joins and then nothing until a device
// connects. A watchdog that measures liveness by inbound messages therefore declares a healthy
// relay dead on its own timer and reconnects forever: `relay: <host> unreachable (attempt 1):
// failed to get reader: use of closed network connection`, once per backoff round, with no
// device ever able to connect. The pong is the only thing that keeps arriving, so it has to be
// what the watchdog trusts.
func TestRelayControlChannelSurvivesASilentRelay(t *testing.T) {
	previousInterval, previousTimeout := relayPingInterval, relayPingTimeout
	relayPingInterval, relayPingTimeout = 100*time.Millisecond, time.Second
	t.Cleanup(func() {
		relayPingInterval, relayPingTimeout = previousInterval, previousTimeout
	})

	// The relay behaves like the real one: it greets the daemon with a single sync and then stays
	// silent. Protocol pings are answered by the WebSocket layer, not by the relay's own code.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		if err := conn.Write(r.Context(), websocket.MessageText, []byte(`{"type":"sync","connectionIds":[]}`)); err != nil {
			return
		}
		// Reading lets the WebSocket layer answer pings while the relay sends no messages.
		for {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	t.Cleanup(server.Close)

	live := make(chan struct{})
	pongs := live
	var firstPong time.Time
	srv := &Server{serverID: "srv_watchdog", relayDialOptions: websocket.DialOptions{
		OnPongReceived: func(_ context.Context, _ []byte) {
			now := time.Now()
			if firstPong.IsZero() {
				firstPong = now
			}
			if pongs != nil && now.Sub(firstPong) > relayPingTimeout {
				close(pongs)
				pongs = nil
			}
		},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var connectErr error
	url := "ws" + strings.TrimPrefix(server.URL, "http")
	go func() {
		defer close(done)
		connectErr = srv.ConnectRelay(ctx, url)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
			if !t.Failed() && !errors.Is(connectErr, context.Canceled) && !errors.Is(connectErr, net.ErrClosed) {
				t.Errorf("unexpected result after cancelling the control channel: %v", connectErr)
			}
		case <-time.After(2 * time.Second):
			t.Error("ConnectRelay did not return after cancellation")
		}
	})

	select {
	case <-done:
		t.Fatalf("the control channel closed before proving relay liveness: %v", connectErr)
	case <-live:
		select {
		case <-done:
			t.Fatalf("the control channel closed before cancellation: %v", connectErr)
		default:
		}
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("did not observe pongs spanning the watchdog timeout")
	}
}
