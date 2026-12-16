package providers

import (
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
)

func newACPFormSession(t *testing.T, events *[]map[string]any) (*ACPSession, *acpPermissionWriter) {
	t.Helper()
	s := newACPUpdateTestSession(events)
	t.Cleanup(s.frames.Stop)
	w := &acpPermissionWriter{}
	s.stdin, s.sessionID = w, "sess"
	s.pendingPermissions = map[string]map[string]any{}
	s.permissionRPCIDs = map[string]any{}
	return s, w
}

func acpFormMessage() map[string]any {
	return map[string]any{"params": map[string]any{"sessionId": "sess", "toolCallId": "tool", "mode": "form", "message": "Choose", "requestedSchema": map[string]any{"type": "object", "required": []any{"pick"}, "properties": map[string]any{"pick": map[string]any{"type": "string", "enum": []any{"left", "right"}}}}}}
}

func TestACPElicitationRetirement(t *testing.T) {
	for _, mode := range []string{"dismiss", "decline", "interrupt", "abort", "expired", "finished"} {
		t.Run(mode, func(t *testing.T) {
			var events []map[string]any
			s, w := newACPFormSession(t, &events)
			s.promptSent = make(chan struct{})
			close(s.promptSent)
			s.handleNotificationOrRequest("elicitation/create", 7, acpFormMessage())
			id := s.PendingPermissions()[0]["id"].(string)
			want := "cancel"
			switch mode {
			case "abort":
				if err := s.Abort(t.Context()); err != nil {
					t.Fatal(err)
				}
			case "expired":
				acpUpdate(s, map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "tool", "status": "completed"})
			case "finished":
				s.finishPrompt(nil)
			default:
				resp := map[string]any{"behavior": "deny", "interrupt": mode == "interrupt"}
				if mode == "decline" {
					want = "decline"
				}
				if mode == "dismiss" {
					resp["message"] = "Dismissed by user"
				}
				if err := s.RespondToPermission(id, resp); err != nil {
					t.Fatal(err)
				}
			}
			if len(s.PendingPermissions()) != 0 || s.RespondToPermission(id, map[string]any{"behavior": "deny"}) == nil {
				t.Fatal("retired request still answerable")
			}
			if strings.Count(w.String(), `"id":7`) != 1 || !strings.Contains(w.String(), `"result":{"action":"`+want+`"}`) || strings.Contains(w.String(), "session/cancel") != (mode == "abort" || mode == "interrupt") {
				t.Fatal(w.String())
			}
		})
	}
}

func TestACPElicitationURL(t *testing.T) {
	for _, action := range []string{"accept", "decline", "cancel", "abort", "request scope", "unsafe"} {
		t.Run(action, func(t *testing.T) {
			var events []map[string]any
			s, w := newACPFormSession(t, &events)
			params := map[string]any{"sessionId": "sess", "mode": "url", "message": "Continue in browser", "elicitationId": "flow1", "url": "https://example.test/continue?x=1"}
			if action == "unsafe" {
				params["url"] = "javascript:alert(1)"
			}
			if action == "request scope" {
				delete(params, "sessionId")
				params["requestId"] = 42
			}
			s.handleNotificationOrRequest("elicitation/create", 7, map[string]any{"params": params})
			pending := s.PendingPermissions()
			if action == "unsafe" || action == "request scope" {
				want := `"code":-32602`
				if action == "request scope" {
					want = `"action":"cancel"`
				}
				if len(pending) != 0 || len(events) != 0 || !strings.Contains(w.String(), want) {
					t.Fatalf("wire=%s pending=%v", w, pending)
				}
				return
			}
			if len(pending) != 1 || w.Len() != 0 {
				t.Fatalf("wire=%s pending=%v", w, pending)
			}
			b, _ := json.Marshal(pending[0]["input"])
			if !strings.Contains(string(b), `"externalUrl":"https://example.test/continue?x=1"`) {
				t.Fatal(string(b))
			}
			id := pending[0]["id"].(string)
			resp := map[string]any{"behavior": "deny"}
			want := action
			switch action {
			case "cancel":
				resp["message"] = "Dismissed by user"
			case "accept":
				resp["behavior"] = "allow"
				if s.RespondToPermission(id, resp) == nil || w.Len() != 0 {
					t.Fatal("accepted without acknowledgment")
				}
				resp["updatedInput"] = map[string]any{"answers": map[string]any{"flow1": "true"}}
			case "abort":
				want = "cancel"
				s.promptSent = make(chan struct{})
				close(s.promptSent)
				if err := s.Abort(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if action != "abort" {
				if err := s.RespondToPermission(id, resp); err != nil {
					t.Fatal(err)
				}
			}
			if len(s.PendingPermissions()) != 0 || !strings.Contains(w.String(), `"result":{"action":"`+want+`"}`) {
				t.Fatal(w.String())
			}
		})
	}
}

func TestACPElicitationScope(t *testing.T) {
	for _, mode := range []string{"url", "missing mode", "wrong session", "request scope", "unsupported property"} {
		t.Run(mode, func(t *testing.T) {
			var events []map[string]any
			s, w := newACPFormSession(t, &events)
			msg := acpFormMessage()
			params := msg["params"].(map[string]any)
			expected := `"code":-32602`
			switch mode {
			case "url":
				params["mode"] = "url"
			case "missing mode":
				delete(params, "mode")
			case "wrong session":
				params["sessionId"] = "other"
			case "request scope":
				delete(params, "sessionId")
				delete(params, "toolCallId")
				params["requestId"] = 1
				expected = `"action":"cancel"`
			case "unsupported property":
				params["requestedSchema"].(map[string]any)["properties"] = map[string]any{"pick": map[string]any{"type": "object"}}
			}
			s.handleNotificationOrRequest("elicitation/create", 7, msg)
			if len(events) != 0 || len(s.PendingPermissions()) != 0 || !strings.Contains(w.String(), expected) {
				t.Fatalf("wire=%s events=%v", w, events)
			}
		})
	}
}

func TestACPElicitationInvalidAnswerRetry(t *testing.T) {
	var events []map[string]any
	s, w := newACPFormSession(t, &events)
	msg := acpFormMessage()
	schema := msg["params"].(map[string]any)["requestedSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	props["count"] = map[string]any{"type": "integer", "minimum": float64(1), "maximum": float64(10)}
	props["tags"] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []any{"a", "b"}}, "maxItems": float64(1)}
	props["name"] = map[string]any{"type": "string", "minLength": float64(3)}
	s.handleNotificationOrRequest("elicitation/create", 7, msg)
	id := s.PendingPermissions()[0]["id"].(string)
	respond := func(answers map[string]any) error {
		return s.RespondToPermission(id, map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": answers}})
	}
	for _, answers := range []map[string]any{{}, {"pick": "wrong"}, {"pick": "left", "count": "0"}, {"pick": "left", "count": "11"}, {"pick": "left", "count": true}, {"pick": "left", "tags": "a, b"}, {"pick": "left", "name": "ab"}} {
		if respond(answers) == nil || w.Len() != 0 || len(s.PendingPermissions()) != 1 {
			t.Fatalf("invalid answer %v settled form: %s", answers, w)
		}
	}
	if err := respond(map[string]any{"pick": "right", "count": "1", "tags": "a", "name": "你好呀"}); err != nil {
		t.Fatal(err)
	}
}

func TestACPElicitationBlockedTransport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var events []map[string]any
		s, w := newACPFormSession(t, &events)
		s.handleNotificationOrRequest("elicitation/create", 7, acpFormMessage())
		id := s.PendingPermissions()[0]["id"].(string)
		r, writer := io.Pipe()
		defer writer.Close()
		s.stdin = writer
		done := make(chan error, 1)
		respond := func() error {
			return s.RespondToPermission(id, map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": map[string]any{"pick": "right"}}})
		}
		go func() { done <- respond() }()
		synctest.Wait()
		if !s.mu.TryLock() {
			t.Error("blocked response holds state lock")
		} else {
			s.mu.Unlock()
		}
		r.Close()
		if <-done == nil || len(s.PendingPermissions()) != 1 {
			t.Fatal("lost pending form after failed write")
		}
		s.stdin = w
		if err := respond(); err != nil || !strings.Contains(w.String(), `"content":{"pick":"right"}`) {
			t.Fatalf("retry: err=%v wire=%s", err, w)
		}
	})
}

func TestACPElicitationForm(t *testing.T) {
	var events []map[string]any
	s, w := newACPFormSession(t, &events)
	var msg map[string]any
	if err := json.Unmarshal([]byte(`{"params":{"sessionId":"sess","mode":"form","message":"Configure build","requestedSchema":{
 "type":"object","required":["from","to","targets","debug","jobs","ratio"],"properties":{
 "from":{"title":"Location","type":"string","oneOf":[{"title":"Same","const":"a"},{"title":"Same","const":"b"}]},
 "to":{"title":"Location","type":"string"},
 "targets":{"type":"array","items":{"anyOf":[{"title":"Win, x64","const":"win,64"},{"title":"Linux","const":"linux"}]}},
 "debug":{"type":"boolean"},"jobs":{"type":"integer","minimum":1},"ratio":{"type":"number"},"notes":{"type":"string"}
 }}}}`), &msg); err != nil {
		t.Fatal(err)
	}
	s.handleNotificationOrRequest("elicitation/create", "abc", msg)
	pending := s.PendingPermissions()
	if len(pending) != 1 || len(events) != 1 || events[0]["type"] != "permission_requested" || pending[0]["kind"] != "question" || pending[0]["title"] != "Configure build" {
		t.Fatalf("missing form: pending=%v events=%v wire=%s", pending, events, w)
	}
	caps, _ := acpClientCapabilities(nil)["elicitation"].(map[string]any)
	if caps["form"] == nil || caps["url"] == nil {
		t.Fatal(caps)
	}
	req := pending[0]
	id := req["id"].(string)
	var input struct {
		Questions []struct {
			ID, Question string
			MultiSelect  bool
			Options      []struct{ Label string }
		}
	}
	b, _ := json.Marshal(req["input"])
	if err := json.Unmarshal(b, &input); err != nil || len(input.Questions) != 7 {
		t.Fatalf("input=%s err=%v", b, err)
	}
	choices := map[string][]string{}
	for _, q := range input.Questions {
		if !strings.Contains(q.Question, "Configure build") || q.MultiSelect != (q.ID == "targets") {
			t.Fatal(q)
		}
		for _, o := range q.Options {
			choices[q.ID] = append(choices[q.ID], o.Label)
		}
	}
	if len(choices["from"]) != 2 || choices["from"][0] == choices["from"][1] || len(choices["targets"]) != 2 {
		t.Fatal(choices)
	}
	answers := map[string]any{"from": choices["from"][1], "to": "a, b", "targets": strings.Join(choices["targets"], ", "), "debug": "false", "jobs": "2", "ratio": "0.5", "notes": ""}
	if err := s.RespondToPermission(id, map[string]any{"behavior": "allow", "updatedInput": map[string]any{"answers": answers}}); err != nil {
		t.Fatal(err)
	}
	var got, want map[string]any
	_ = json.Unmarshal([]byte(`{"jsonrpc":"2.0","id":"abc","result":{"action":"accept","content":{"from":"b","to":"a, b","targets":["win,64","linux"],"debug":false,"jobs":2,"ratio":0.5}}}`), &want)
	if err := json.Unmarshal(w.Bytes(), &got); err != nil || !reflect.DeepEqual(got, want) || len(s.PendingPermissions()) != 0 {
		t.Fatalf("reply=%s err=%v", w, err)
	}
}
