package providers

import (
	"bytes"
	"encoding/json"
	"io"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

type acpPermissionWriter struct{ bytes.Buffer }

func (w *acpPermissionWriter) Close() error { return nil }

func TestACPPermissionPipeFailure(t *testing.T) {
	for _, mode := range []string{"deny", "answer", "retire", "abort", "cancel", "fail"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var events []map[string]any
				s := newACPUpdateTestSession(&events)
				defer s.frames.Stop()
				r, w := io.Pipe()
				s.stdin = w
				defer w.Close()
				s.promptSent = make(chan struct{})
				close(s.promptSent)
				s.pendingPermissions = map[string]map[string]any{"r": {"id": "r"}}
				s.permissionRPCIDs = map[string]any{"r": 7}
				s.permissionTurns = map[string]string{"r": "turn-1"}
				done := make(chan struct{})
				go func() {
					defer close(done)
					switch mode {
					case "deny", "answer":
						_ = s.RespondToPermission("r", map[string]any{"behavior": "deny", "interrupt": mode == "deny"})
					case "abort":
						_ = s.Abort(t.Context())
					case "cancel":
						s.cancelPromptForID("turn-1", "stop")
					case "fail":
						s.finishPrompt(io.EOF)
					default:
						s.finishPrompt(nil)
					}
				}()
				synctest.Wait()
				if !s.mu.TryLock() {
					t.Error("blocked write holds state lock")
				} else {
					s.mu.Unlock()
				}
				r.Close()
				<-done
				for _, e := range events {
					if e["type"] == "permission_resolved" {
						t.Error("failed write reported resolution")
					}
				}
				if len(s.PendingPermissions()) != 1 {
					t.Fatal("failed write lost request")
				}
				s.stdin = &acpPermissionWriter{}
				if err := s.RespondToPermission("r", map[string]any{"behavior": "deny"}); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestACPPermissionClaimCannotCancelReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var events []map[string]any
		s := newACPUpdateTestSession(&events)
		defer s.frames.Stop()
		writer := &acpPermissionWriter{}
		s.stdin = writer
		s.pendingPermissions = map[string]map[string]any{"r": {"id": "r"}}
		s.permissionRPCIDs = map[string]any{"r": 7}
		s.permissionTurns = map[string]string{"r": "turn-1"}
		s.writeMu.Lock()
		done := make(chan error, 1)
		go func() { done <- s.RespondToPermission("r", map[string]any{"behavior": "deny", "interrupt": true}) }()
		for {
			s.mu.Lock()
			_, available := s.permissionRPCIDs["r"]
			s.mu.Unlock()
			if !available {
				break
			}
			runtime.Gosched()
		}
		if err := s.RespondToPermission("r", map[string]any{"behavior": "allow"}); err == nil {
			t.Error("duplicate response accepted")
		}
		s.finishPrompt(nil)
		s.mu.Lock()
		s.activeTurnID = "turn-2"
		s.mu.Unlock()
		s.writeMu.Unlock()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(writer.Bytes(), []byte("session/cancel")) || bytes.Count(writer.Bytes(), []byte("jsonrpc")) != 1 {
			t.Fatal(writer.String())
		}
	})
}

func TestACPPermissionLifetime(t *testing.T) {
	var events []map[string]any
	s := newACPUpdateTestSession(&events)
	defer s.frames.Stop()
	writer := &acpPermissionWriter{}
	s.stdin = writer
	s.pendingPermissions = map[string]map[string]any{}
	s.permissionRPCIDs = map[string]any{}
	ask := func(id int, tool string) {
		s.handleNotificationOrRequest("session/request_permission", id, map[string]any{"params": map[string]any{
			"toolCall": map[string]any{"toolCallId": tool},
			"options":  []any{map[string]any{"optionId": "yes", "kind": "allow_once"}},
		}})
	}
	s.activeTurnID = ""
	ask(1, "outside")
	ask(4, "outside-deny")
	s.activeTurnID = "turn-2"
	ask(2, "done")
	ask(3, "other")
	acpUpdate(s, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "done", "status": "completed"})
	if len(s.PendingPermissions()) != 3 || s.pendingPermissions["acp_perm_2"] != nil {
		t.Error("completed tool should retire only its own permission")
	}
	if err := s.RespondToPermission("acp_perm_4", map[string]any{"behavior": "deny", "interrupt": true}); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(writer.Bytes(), []byte("session/cancel")) {
		t.Fatal("unrelated permission interrupted the active turn")
	}
	s.finishPrompt(nil)
	if len(s.PendingPermissions()) != 1 || s.pendingPermissions["acp_perm_1"] == nil {
		t.Fatal("successful prompt should leave unrelated approval pending")
	}
	if err := s.RespondToPermission("acp_perm_1", map[string]any{"behavior": "allow"}); err != nil {
		t.Fatal(err)
	}
	if bytes.Count(writer.Bytes(), []byte("cancelled")) != 3 || bytes.Count(writer.Bytes(), []byte("selected")) != 1 {
		t.Fatal(writer.String())
	}
	resolved := map[any]int{}
	for _, e := range events {
		if e["type"] == "permission_resolved" {
			resolved[e["requestId"]]++
		}
	}
	if resolved["acp_perm_2"] != 1 || resolved["acp_perm_3"] != 1 || len(resolved) != 2 {
		t.Fatal(resolved)
	}
}

func TestACPTraeCatalogCommandWindow(t *testing.T) {
	if got := (&ACPSession{provider: "traecli", preset: "traecli"}).commandWaitTimeout(); got != 10*time.Second {
		t.Fatalf("Trae wait: %v", got)
	}
}

func TestACPPermissionReturnsExactNativeOption(t *testing.T) {
	writer := &acpPermissionWriter{}
	s := &ACPSession{provider: "generic-acp", stdin: writer, pendingPermissions: map[string]map[string]any{}, permissionRPCIDs: map[string]any{}, eventSubscribers: map[int]func(map[string]any){}}
	var event map[string]any
	s.eventSubscribers[1] = func(e map[string]any) { event = e }
	s.handleNotificationOrRequest("session/request_permission", 7, map[string]any{"params": map[string]any{
		"sessionId": "s1",
		"toolCall":  map[string]any{"toolCallId": "q1", "title": "Choose a fix", "kind": "switch_mode"},
		"options": []any{
			map[string]any{"optionId": "narrow", "name": "Narrow fix", "kind": "allow_once"},
			map[string]any{"optionId": "protocol", "name": "Protocol fix", "kind": "allow_once"},
			map[string]any{"optionId": "skip", "name": "Skip", "kind": "reject_once"},
		},
	}})
	request, _ := event["request"].(map[string]any)
	actions, _ := request["actions"].([]map[string]any)
	if event["type"] != "permission_requested" || request["kind"] != "mode" || len(actions) != 3 || actions[1]["id"] != "protocol" {
		t.Fatalf("request = %#v", event)
	}
	if err := s.RespondToPermission("acp_perm_7", map[string]any{"behavior": "allow", "selectedActionId": "missing"}); err == nil {
		t.Fatal("unknown native option was accepted")
	}
	if len(s.PendingPermissions()) != 1 {
		t.Fatal("invalid response resolved the pending request")
	}
	if err := s.RespondToPermission("acp_perm_7", map[string]any{"behavior": "allow", "selectedActionId": "protocol"}); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	if err := json.Unmarshal(writer.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	result, _ := response["result"].(map[string]any)
	outcome, _ := result["outcome"].(map[string]any)
	if outcome["outcome"] != "selected" || outcome["optionId"] != "protocol" {
		t.Fatalf("native response = %s", writer.String())
	}
}

func TestACPPermissionDenyCanSelectNativeReject(t *testing.T) {
	writer := &acpPermissionWriter{}
	s := &ACPSession{stdin: writer, pendingPermissions: map[string]map[string]any{}, permissionRPCIDs: map[string]any{"r": 9}, eventSubscribers: map[int]func(map[string]any){}}
	s.pendingPermissions["r"] = map[string]any{"metadata": map[string]any{"options": []any{map[string]any{"optionId": "no", "kind": "reject_once"}}}}
	if err := s.RespondToPermission("r", map[string]any{"behavior": "deny"}); err != nil {
		t.Fatal(err)
	}
	var response map[string]any
	_ = json.Unmarshal(writer.Bytes(), &response)
	outcome, _ := response["result"].(map[string]any)["outcome"].(map[string]any)
	if outcome["outcome"] != "selected" || outcome["optionId"] != "no" {
		t.Fatalf("deny response = %s", writer.String())
	}
}

func TestACPAutoAcceptApprovesSingleAllowOptionButLeavesChooserForUser(t *testing.T) {
	var events []map[string]any
	s := newACPUpdateTestSession(&events)
	defer s.frames.Stop()
	s.autoAccept = true
	s.pendingPermissions = map[string]map[string]any{}
	s.permissionRPCIDs = map[string]any{}
	s.permissionTurns = map[string]string{}
	writer := &acpPermissionWriter{}
	s.stdin = writer
	s.handleNotificationOrRequest("session/request_permission", 10, map[string]any{"params": map[string]any{
		"toolCall": map[string]any{"toolCallId": "single", "title": "Read file"},
		"options":  []any{map[string]any{"optionId": "allow-once", "name": "Allow", "kind": "allow_once"}},
	}})
	if len(events) != 0 || !bytes.Contains(writer.Bytes(), []byte(`"optionId":"allow-once"`)) {
		t.Fatalf("single permission was not accepted locally: events=%+v response=%s", events, writer.String())
	}
	s.handleNotificationOrRequest("session/request_permission", 11, map[string]any{"params": map[string]any{
		"toolCall": map[string]any{"toolCallId": "choice", "title": "Choose approach"},
		"options": []any{
			map[string]any{"optionId": "a", "name": "Option A", "kind": "allow_once"},
			map[string]any{"optionId": "b", "name": "Option B", "kind": "allow_once"},
		},
	}})
	if len(events) != 1 || events[0]["type"] != "permission_requested" {
		t.Fatalf("permission chooser was auto accepted: %+v", events)
	}
}

func TestACPFeatureSelectionUpdatePublishesNegotiatedValue(t *testing.T) {
	var events []map[string]any
	s := newACPUpdateTestSession(&events)
	defer s.frames.Stop()
	s.provider, s.preset = "work", "copilot"
	s.configOptions = []any{map[string]any{
		"id": "agent", "category": "_agent", "type": "select", "currentValue": "review",
		"options": []any{map[string]any{"value": "review", "name": "Review"}},
	}}
	acpUpdate(s, map[string]any{"sessionUpdate": "config_option_update", "configOptions": []any{map[string]any{
		"id": "agent", "category": "_agent", "type": "select", "currentValue": "", "options": []any{map[string]any{"value": "review", "name": "Review"}},
	}}})
	found := false
	for _, event := range events {
		if event["type"] == "feature_values_changed" {
			values, _ := event["featureValues"].(map[string]any)
			found = values["agent"] == ""
		}
	}
	if !found {
		t.Fatalf("missing provider-originated default selection event: %+v", events)
	}
}
