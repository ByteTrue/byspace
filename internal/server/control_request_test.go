package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/ByteTrue/byspace/internal/testutil/updatefixture"
)

// A restart or stop ask has to be acknowledged and handed to the process owner.
//
// It used to reach a channel nobody read and produce no reply at all, so the app's restart button
// neither restarted the daemon nor reported that nothing happened.
func TestControlRequestIsAckedAndReachesTheProcessOwner(t *testing.T) {
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: filepath.Join(t.TempDir(), "home"), Version: "0.20.2-test"}))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ts := httptest.NewServer(srv)
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"hello","clientId":"cli_control","clientType":"browser","protocolVersion":1}`))
	_ = readUntilSessionType(t, ctx, ws, "status", "server_info")

	for _, tc := range []struct {
		msgType string
		status  string
		restart bool
	}{
		{"daemon.restart.request", "restart_requested", true},
		{"daemon.shutdown.request", "shutdown_requested", false},
	} {
		frame, _ := json.Marshal(map[string]any{
			"type": "session",
			"message": map[string]any{
				"type":      tc.msgType,
				"requestId": "req_" + tc.msgType,
				"reason":    "control test",
			},
		})
		if err := ws.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatal(err)
		}
		ack := readUntilSessionType(t, ctx, ws, strings.TrimSuffix(tc.msgType, ".request")+".response", tc.status)
		if ack["requestId"] != "req_"+tc.msgType {
			t.Fatalf("%s ack carried requestId %v", tc.msgType, ack["requestId"])
		}
		select {
		case got := <-srv.ControlRequests():
			if got.Restart != tc.restart || got.Reason != "control test" {
				t.Fatalf("%s handed the owner %+v", tc.msgType, got)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s never reached the process owner", tc.msgType)
		}
	}
}

// Every ask reaches the process owner, in order, however many are already waiting for it.
//
// The control channel held one ask and turned the rest away, so a client pressing restart while
// another ask was still unread was told nothing and the daemon kept running.
func TestEveryControlAskReachesTheProcessOwner(t *testing.T) {
	srv := newIsolatedTestServer(t, filepath.Join(t.TempDir(), "home"))
	ctx, ws := dialUpdateSession(t, srv)

	reasons := []string{"first", "second", "third"}
	for i, reason := range reasons {
		requestID := fmt.Sprintf("req_restart_%d", i)
		sendSessionFrame(t, ctx, ws, map[string]any{
			"type":      "daemon.restart.request",
			"requestId": requestID,
			"reason":    reason,
		})
		if ack := readUntilSessionType(t, ctx, ws, "daemon.restart.response", "restart_requested"); ack["requestId"] != requestID {
			t.Fatalf("ask %d was acked with requestId %v", i, ack["requestId"])
		}
	}

	for i, reason := range reasons {
		select {
		case got := <-srv.ControlRequests():
			if !got.Restart || got.Reason != reason {
				t.Fatalf("ask %d handed the owner %+v, want the %q restart", i, got, reason)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("the owner never received ask %d (%q): an ask that was already pending dropped it", i, reason)
		}
	}
}

// An explicit restart is immediate: work in progress does not hold it.
//
// Waiting for an idle moment is what the idle watcher does for a restart the daemon scheduled
// itself. A user who asks for a restart means now, so the ask goes straight to the process owner
// while a turn is running and an installed update is still waiting.
func TestExplicitRestartIsNotHeldByWorkInProgress(t *testing.T) {
	startUpdateFeed(t, "0.20.3", updatefixture.BySpaceBinary(t, "0.20.3"))
	srv, clock := newUpdateWatchDaemon(t, "0.20.2")
	ctx, ws := dialUpdateSession(t, srv)
	setUpdatePreferences(t, ctx, ws, map[string]any{"autoCheck": false})

	newWatchSession(t, srv, "agent_restart")
	startAgentTurn(t, ctx, ws, "agent_restart")
	installUpdate(t, ctx, ws)
	srv.StartUpdateWatcher()
	clock.Advance(3 * time.Hour)
	requireNoRestartHandoff(t, srv)

	sendSessionFrame(t, ctx, ws, map[string]any{
		"type":      "daemon.restart.request",
		"requestId": "req_restart_now",
		"reason":    "apply the installed update now",
	})
	if ack := readUntilSessionType(t, ctx, ws, "daemon.restart.response", "restart_requested"); ack["requestId"] != "req_restart_now" {
		t.Fatalf("the explicit restart was acked with requestId %v", ack["requestId"])
	}
	select {
	case got := <-srv.ControlRequests():
		if !got.Restart || got.Reason != "apply the installed update now" {
			t.Fatalf("the owner was handed %+v, want the explicit restart", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the explicit restart never reached the process owner")
	}
}

func TestControlDeliveryWaitsForEachAcknowledgement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := &Server{controlRequests: make(chan ControlRequest), pollStop: make(chan struct{})}
		defer close(srv.pollStop)
		srv.requestControl(ControlRequest{Reason: "first"})
		synctest.Wait()
		ackStarted := make(chan struct{})
		finishAck := make(chan struct{})
		defer func() {
			if finishAck != nil {
				close(finishAck)
			}
		}()
		gate := finishAck
		go srv.requestControlAfterAck(ControlRequest{Reason: "second"}, func() { close(ackStarted); <-gate })
		<-ackStarted
		srv.requestControl(ControlRequest{Reason: "third"})
		if got := <-srv.ControlRequests(); got.Reason != "first" {
			t.Fatalf("first delivery: %+v", got)
		}
		synctest.Wait()
		select {
		case got := <-srv.ControlRequests():
			t.Fatalf("delivered before acknowledgement: %+v", got)
		default:
		}
		close(finishAck)
		finishAck = nil
		for _, want := range []string{"second", "third"} {
			if got := <-srv.ControlRequests(); got.Reason != want {
				t.Fatalf("got %+v, want %s", got, want)
			}
		}
	})
}
