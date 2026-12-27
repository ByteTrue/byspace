package cli

import (
	"strings"
	"testing"
)

func TestChiefInboxCLI(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "chief.inbox.list.request" {
			t.Errorf("unexpected request %v", req)
		}
		return mockChiefResponse{MessageType: "chief.inbox.list.response", Payload: map[string]any{"requestId": req["requestId"], "items": []map[string]any{{"chiefId": "main", "agentId": "worker", "eventId": "event-1", "kind": "permission", "state": "pending", "turnId": "build", "requestId": "ask-1", "at": "2026-12-03T00:00:00Z"}}, "error": nil}}
	})
	for _, args := range [][]string{{"inbox"}, {"inbox", "--json"}} {
		code, out, stderr := runChiefCLI(t, append(args, "--addr", mock.addr)...)
		if code != 0 {
			t.Fatal(stderr)
		}
		for _, field := range []string{"main", "worker", "build", "ask-1", "pending", "event-1"} {
			if !strings.Contains(out, field) {
				t.Fatalf("%v missing %s in %s", args, field, out)
			}
		}
	}
}

func TestChiefInboxReviewCLI(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		switch req["type"] {
		case "chief.inbox.list.request":
			return mockChiefResponse{MessageType: "chief.inbox.list.response", Payload: map[string]any{"requestId": req["requestId"], "items": []map[string]any{{"chiefId": "main", "agentId": "worker", "eventId": "event-1", "kind": "completed", "at": "2026-12-03T00:00:00Z", "state": "review", "batchId": "msg_build", "delivery": "unknown", "resultDigest": "sha256-digest"}}, "error": nil}}
		case "chief.inbox.ack.request":
			payload := map[string]any{"requestId": req["requestId"], "batchId": req["batchId"], "error": nil}
			if req["batchId"] != "msg_build" {
				payload["error"] = "no review with that batchId"
			}
			return mockChiefResponse{MessageType: "chief.inbox.ack.response", Payload: payload}
		default:
			t.Errorf("unexpected request %v", req)
			return mockChiefResponse{}
		}
	})
	code, out, stderr := runChiefCLI(t, "inbox", "--addr", mock.addr)
	if code != 0 || !strings.Contains(out, "byspace chief inbox ack") || !strings.Contains(out, "msg_build") || !strings.Contains(out, "sha256-digest") || !strings.Contains(out, "unknown") {
		t.Fatalf("review instructions: %s %s", out, stderr)
	}
	code, out, stderr = runChiefCLI(t, "inbox", "ack", "--json", "msg_build", "--addr", mock.addr)
	if code != 0 || !strings.Contains(out, `"msg_build"`) {
		t.Fatalf("ack: %s %s", out, stderr)
	}
	code, _, stderr = runChiefCLI(t, "inbox", "ack", "msg_b", "--addr", mock.addr)
	if code == 0 || !strings.Contains(stderr, "no review") {
		t.Fatalf("bad batch: %s", stderr)
	}
}

func TestChiefInventoryCLI(t *testing.T) {
	for _, tc := range []struct {
		name        string
		args        []string
		want        string
		donotWant   string
		wantSession string
	}{
		{name: "skills", args: []string{"skills", "--all", "--session-key", "telegram:1"}, want: "review", wantSession: "telegram:1"},
		{name: "commands", args: []string{"commands", "--session-key", "telegram:1"}, want: "deploy", donotWant: "review", wantSession: "telegram:1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
				if req["type"] != "chief.inventory.list.request" {
					t.Fatalf("unexpected request type: %v", req["type"])
				}
				return mockChiefResponse{MessageType: "chief.inventory.list.response", Payload: map[string]any{
					"requestId": req["requestId"],
					"commands": []any{
						map[string]any{"name": "review", "description": "Review changes", "argumentHint": "[path]", "kind": "skill", "scope": "project"},
						map[string]any{"name": "deploy", "description": "Deploy service", "argumentHint": "[env]", "kind": "command", "source": "extension"},
					},
					"error": nil,
				}}
			})
			code, stdout, stderr := runChiefCLI(t, append(tc.args, "--addr", mock.addr)...)
			if code != 0 {
				t.Fatalf("chief %s failed: %s", tc.name, stderr)
			}
			if !strings.Contains(stdout, tc.want) || (tc.donotWant != "" && strings.Contains(stdout, tc.donotWant)) {
				t.Fatalf("unexpected output: %s", stdout)
			}
			if got := mock.lastRequest(t).Request["sessionKey"]; got != tc.wantSession {
				t.Fatalf("sessionKey = %v, want %s", got, tc.wantSession)
			}
		})
	}
}

func TestChiefReloadUsesFullReloadAction(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "chief.trigger.request" || req["action"] != "reload" {
			t.Fatalf("Chief reload request = %+v, want full provider reload", req)
		}
		return mockChiefResponse{MessageType: "chief.trigger.response", Payload: map[string]any{
			"requestId": req["requestId"], "accepted": true, "message": "Chief providers reloaded.",
		}}
	})
	code, stdout, stderr := runChiefCLI(t, "reload", "--addr", mock.addr)
	if code != 0 {
		t.Fatalf("chief reload failed: %s", stderr)
	}
	if !strings.Contains(stdout, "Chief providers reloaded") {
		t.Fatalf("unexpected reload output: %s", stdout)
	}
}

func TestChiefManualTriggersUseActionWithoutForce(t *testing.T) {
	for _, tc := range []struct {
		command, alias, action string
		wait                   bool
	}{
		{"heartbeat", "run", "heartbeat", false},
		{"heartbeat", "trigger", "heartbeat", false},
		{"dream", "run", "dream", true},
		{"dream", "force", "dream", true},
	} {
		t.Run(tc.command+"/"+tc.alias, func(t *testing.T) {
			peer := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
				return mockChiefResponse{MessageType: "chief.trigger.response", Payload: map[string]any{
					"requestId": req["requestId"], "accepted": true, "message": "done",
				}}
			})
			if code, _, stderr := runChiefCLI(t, tc.command, tc.alias, "--addr", peer.addr); code != 0 {
				t.Fatalf("manual trigger failed: %s", stderr)
			}
			req := peer.lastRequest(t).Request
			_, force := req["force"]
			if req["type"] != "chief.trigger.request" || req["action"] != tc.action || force || (req["wait"] == true) != tc.wait {
				t.Fatalf("unexpected manual trigger: %v", req)
			}
		})
	}
}

func TestChiefDreamRunWaitsForSummary(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		if req["type"] != "chief.trigger.request" || req["action"] != "dream" || req["wait"] != true {
			t.Fatalf("Chief dream request = %+v, want synchronous summary", req)
		}
		return mockChiefResponse{MessageType: "chief.trigger.response", Payload: map[string]any{
			"requestId": req["requestId"], "accepted": true, "message": " consolidated memory ",
		}}
	})
	code, stdout, stderr := runChiefCLI(t, "dream", "run", "--addr", mock.addr)
	if code != 0 {
		t.Fatalf("chief dream run failed: %s", stderr)
	}
	if !strings.Contains(stdout, "consolidated memory") {
		t.Fatalf("Dream summary missing from output: %s", stdout)
	}
}

func TestChiefSessionCLI(t *testing.T) {
	mock := startMockChiefDaemon(t, func(req map[string]any) mockChiefResponse {
		switch req["type"] {
		case "chief.session.list.request":
			return mockChiefResponse{MessageType: "chief.session.list.response", Payload: map[string]any{
				"requestId": req["requestId"], "provider": "pi", "archivedCount": 1,
				"sessions": []any{map[string]any{
					"id": "session-123", "title": "Investigate migration", "messageCount": 4,
					"modifiedAt": "2026-12-03T10:00:00Z", "active": true, "main": true,
				}},
				"error": nil,
			}}
		case "chief.session.manage.request":
			return mockChiefResponse{MessageType: "chief.session.manage.response", Payload: map[string]any{
				"requestId": req["requestId"], "action": req["action"], "sessionId": "session-123", "count": 2, "error": nil,
			}}
		default:
			t.Fatalf("unexpected request: %v", req)
			return mockChiefResponse{}
		}
	})

	code, stdout, stderr := runChiefCLI(t, "session", "list", "--all", "--addr", mock.addr)
	if code != 0 || !strings.Contains(stdout, "session-123") || !strings.Contains(stdout, "ACTIVE,MAIN") || !strings.Contains(stdout, "4 msgs") {
		t.Fatalf("session list: code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, tc := range []struct {
		name       string
		args       []string
		wantAction string
		wantTarget string
		wantOutput string
	}{
		{name: "main", args: []string{"session", "main", "--addr", mock.addr}, wantAction: "main", wantOutput: "🏠 Switched active session back to main session: session-123\n"},
		{name: "switch", args: []string{"sessions", "switch", "session-", "--addr", mock.addr}, wantAction: "switch", wantTarget: "session-", wantOutput: "✅ Switched active session to: session-123\n"},
		{name: "archive", args: []string{"session", "archive", "7d", "--addr", mock.addr}, wantAction: "archive", wantTarget: "7d", wantOutput: "📦 Archived 2 sessions.\n"},
		{name: "unarchive", args: []string{"session", "unarchive", "--addr", mock.addr}, wantAction: "unarchive", wantOutput: "♻️ Unarchived 2 sessions.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, stdout, stderr = runChiefCLI(t, tc.args...)
			if code != 0 || stdout != tc.wantOutput {
				t.Fatalf("%v: code=%d stdout=%q stderr=%q, want stdout %q", tc.args, code, stdout, stderr, tc.wantOutput)
			}
			request := mock.lastRequest(t).Request
			if request["action"] != tc.wantAction || request["target"] != tc.wantTarget {
				t.Fatalf("manage request = %+v, want action=%q target=%q", request, tc.wantAction, tc.wantTarget)
			}
		})
	}
}
