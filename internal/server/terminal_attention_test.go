package server

import (
	"context"
	"encoding/json"
	"github.com/ByteTrue/byspace/internal/attention"
	"net/http/httptest"
	"runtime"
	"slices"
	"testing"
	"time"
)

func TestTerminalAttentionReplayAcrossChannels(t *testing.T) {
	s := newIsolatedTestServer(t, t.TempDir())
	event := pushEvent{TerminalID: "t", Reason: "needs_input", Timestamp: "2026-01-01T00:00:01Z"}
	live := attention.Plan{InAppRecipient: 1}
	if s.notifyAttention(event, attention.Plan{ShouldPush: true, InAppRecipient: -1}) != -1 || s.notifyAttention(event, live) != -1 {
		t.Fatal("replayed push to a new connection")
	}
	event.Timestamp = "2026-01-01T00:00:00Z"
	if s.notifyAttention(event, live) != -1 {
		t.Fatal("out-of-order notification")
	}
	event.Reason = "finished"
	if s.notifyAttention(event, live) != 1 {
		t.Fatal("lost a different event")
	}
	event.TerminalID = "other"
	if s.notifyAttention(event, live) != 1 {
		t.Fatal("lost another terminal")
	}
}

func TestTerminalActivityDeliversLiveNotificationsOncePerTransition(t *testing.T) {
	srv := newIsolatedTestServer(t, t.TempDir())
	sink := &recordingSink{}
	srv.connections[sink] = true
	srv.recordConnectionPresence(sink, true, nil, nil, time.Now().UTC().Format(time.RFC3339Nano))
	cwd := t.TempDir()
	command, args := tokenWritingShell(t)
	separator := "; "
	if runtime.GOOS == "windows" {
		separator = " & "
	}
	args[len(args)-1] = "echo notification-preview" + separator + args[len(args)-1]
	request, _ := json.Marshal(map[string]any{"cwd": cwd, "workspaceId": "workspace", "command": command, "args": args, "requestId": "create"})
	srv.handleCreateTerminal(context.Background(), sink, request)
	frames := notificationFrames(t, sink, "create_terminal_response")
	if len(frames) != 1 {
		t.Fatalf("create response: %v", frames)
	}
	created := frames[0]["terminal"].(map[string]any)
	terminalID := created["id"].(string)
	token := waitForActivityToken(t, cwd)
	capture, _ := json.Marshal(map[string]any{"terminalId": terminalID, "requestId": "capture"})
	waitForCondition(t, 5*time.Second, func() bool {
		srv.handleTerminalParityOps(context.Background(), sink, "capture_terminal_request", capture)
		captured := notificationFrames(t, sink, "capture_terminal_response")
		lines := captured[len(captured)-1]["lines"].([]any)
		return slices.ContainsFunc(lines, func(line any) bool { return line == "notification-preview" })
	}, "terminal output to be captured")
	host := httptest.NewServer(srv)
	defer host.Close()
	reportTerminalActivity(t, host.URL, terminalID, token, "needs-input")
	reportTerminalActivity(t, host.URL, terminalID, token, "needs-input")
	reportTerminalActivity(t, host.URL, terminalID, token, "running")
	reportTerminalActivity(t, host.URL, terminalID, token, "idle")
	reportTerminalActivity(t, host.URL, terminalID, token, "idle")
	notifications := notificationFrames(t, sink, "terminal_attention_required")
	if len(notifications) != 2 {
		t.Fatalf("want one input and one finish notification, got %v", notifications)
	}
	for i, reason := range []string{"needs_input", "finished"} {
		notification := notifications[i]
		if notification["terminalId"] != terminalID || notification["workspaceId"] != "workspace" || notification["reason"] != reason || notification["shouldNotify"] != true {
			t.Fatalf("unexpected notification: %v", notification)
		}
		if notification["body"] != "notification-preview" {
			t.Fatalf("preview: %v", notification)
		}
		if _, err := time.Parse(time.RFC3339Nano, notification["timestamp"].(string)); err != nil {
			t.Fatal(err)
		}
	}
	srv.recordConnectionPresence(sink, true, nil, &terminalID, time.Now().UTC().Format(time.RFC3339Nano))
	reportTerminalActivity(t, host.URL, terminalID, token, "running")
	reportTerminalActivity(t, host.URL, terminalID, token, "idle")
	notifications = notificationFrames(t, sink, "terminal_attention_required")
	if len(notifications) != 3 || notifications[2]["shouldNotify"] != false {
		t.Fatalf("watching the terminal must suppress OS delivery: %v", notifications)
	}
}

func notificationFrames(t *testing.T, sink *recordingSink, messageType string) []map[string]any {
	t.Helper()
	sink.mu.Lock()
	defer sink.mu.Unlock()
	var frames []map[string]any
	for _, raw := range sink.texts {
		var envelope struct {
			Message struct {
				Type    string         `json:"type"`
				Payload map[string]any `json:"payload"`
			} `json:"message"`
		}
		if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
			t.Fatal(err)
		}
		if envelope.Message.Type == messageType {
			frames = append(frames, envelope.Message.Payload)
		}
	}
	return frames
}
