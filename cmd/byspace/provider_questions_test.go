package main_test

import "testing"

func TestNativeTextQuestion(t *testing.T) {
	for _, provider := range []string{"pi", "omp"} {
		for _, method := range []string{"input", "editor"} {
			t.Run(provider+"/"+method, func(t *testing.T) {
				f, c := toolFixture(t, provider)
				if provider == "omp" {
					rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"providers": record{"omp": record{"enabled": true}}}}, "set_daemon_config_response")
				}
				id := toolConversation(t, c, provider, method)["agent"].(record)["id"].(string)
				pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
				q := pending["input"].(record)["questions"].([]any)[0].(record)
				if pending["kind"] != "question" || q["header"] != "Response" || len(q["options"].([]any)) != 0 {
					t.Fatal(q)
				}
				if method == "input" && (q["allowEmpty"] != true || q["dismissLabel"] != "Skip" || q["question"] != "Optional comment") {
					t.Fatal(q)
				}
				if method == "editor" && (q["allowEmpty"] == true || q["question"] != "Notes" || q["multiline"] != true) {
					t.Fatal(q)
				}
				want := "one, two\n三"
				if method == "editor" {
					send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "allow", "updatedInput": record{"answers": record{"Response": ""}}}}})
					if msg := receive(t, c)["message"].(record); msg["type"] != "rpc_error" {
						t.Fatal(msg)
					}
				}
				send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "allow", "updatedInput": record{"answers": record{"Response": want}}}}})
				if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
					t.Fatal(msg)
				}
				awaitProvider(t, c, id, "idle")
				rows := f.ok("agent", "logs", id)["entries"].([]any)
				if len(rows) != 2 || rows[1].(record)["item"].(record)["text"] != want {
					t.Fatal(rows)
				}
			})
		}
	}
}

func TestNativeQuestionForm(t *testing.T) {
	for provider, want := range map[string]string{"claude": `{"Which colours?":"Blue, Red, Teal","Which theme?":"Dark"}`, "opencode": `[["Dark"],["Blue","Red","Teal"]]`} {
		t.Run(provider, func(t *testing.T) {
			f, c := toolFixture(t, provider)
			id := toolConversation(t, c, provider, "questions")["agent"].(record)["id"].(string)
			pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
			qs := pending["input"].(record)["questions"].([]any)
			if pending["kind"] != "question" || len(qs) != 2 || qs[0].(record)["allowOther"] != true || qs[0].(record)["multiSelect"] == true || qs[1].(record)["multiSelect"] != true || qs[1].(record)["allowOther"] != true {
				t.Error("unexpected form", qs)
			}
			answers := record{"Theme": "Dark", "Which theme?": "Dark", "Colours": "Blue, Red, Teal", "Which colours?": "Blue, Red, Teal"}
			send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "allow", "updatedInput": record{"answers": answers}}}})
			if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
				t.Fatal(msg)
			}
			awaitProvider(t, c, id, "idle")
			rows := f.ok("agent", "logs", id)["entries"].([]any)
			if len(rows) != 2 || rows[1].(record)["item"].(record)["text"] != want {
				t.Fatal(rows)
			}
		})
	}
}

func TestNativeQuestionRetry(t *testing.T) {
	for provider, want := range map[string]string{"claude": `{"Which colours?":"Blue, Teal"}`, "opencode": `[[],["Red","Teal"]]`} {
		t.Run(provider, func(t *testing.T) {
			f, c := toolFixture(t, provider)
			id := toolConversation(t, c, provider, "questions")["agent"].(record)["id"].(string)
			pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
			answer := func(answers record) record {
				send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "allow", "updatedInput": record{"answers": answers}}}})
				return receive(t, c)["message"].(record)
			}
			for _, bad := range []record{nil, {"Unknown": "Dark"}, {"Theme": " ", "Colours": 4}} {
				if msg := answer(bad); msg["type"] != "rpc_error" || msg["payload"].(record)["requestId"] != pending["id"] {
					t.Fatal(msg)
				}
			}
			// Claude prefers the full question. OpenCode consumes headers in form order.
			if msg := answer(record{"Colours": "Red, Teal", "Which colours?": "Blue, Teal"}); msg["type"] != "agent_permission_resolved" {
				t.Fatal(msg)
			}
			awaitProvider(t, c, id, "idle")
			rows := f.ok("agent", "logs", id)["entries"].([]any)
			if len(rows) != 2 || rows[1].(record)["item"].(record)["text"] != want {
				t.Fatal(rows)
			}
		})
	}
}

func TestNativeQuestionDismiss(t *testing.T) {
	for _, provider := range []string{"claude", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			f, c := toolFixture(t, provider)
			id := toolConversation(t, c, provider, "questions")["agent"].(record)["id"].(string)
			request := func() any {
				return awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)["id"]
			}
			respond := func(key any, behavior string) record {
				send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": key, "response": record{"behavior": behavior, "message": "Skip these questions", "updatedInput": record{"answers": record{"Theme": "Dark", "Colours": "Blue"}}}}})
				return receive(t, c)["message"].(record)
			}
			key := request()
			if msg := respond(key, "cancel"); msg["type"] != "rpc_error" {
				t.Fatal(msg)
			}
			if msg := respond(key, "deny"); msg["type"] != "agent_permission_resolved" {
				t.Fatal(msg)
			}
			awaitProvider(t, c, id, "idle")
			rows := f.ok("agent", "logs", id)["entries"].([]any)
			want := "Denied"
			if provider == "claude" {
				want = "Skip these questions"
			}
			if len(rows) != 2 || rows[1].(record)["item"].(record)["text"] != want {
				t.Fatal(rows)
			}
			message(t, c, id, "second", "questions", "queue")
			key = request()
			if out := rpc(t, c, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response"); out["error"] != nil || len(out["agent"].(record)["pendingPermissions"].([]any)) != 0 {
				t.Fatal(out)
			}
			if msg := respond(key, "allow"); msg["type"] != "rpc_error" {
				t.Fatal(msg)
			}
		})
	}
}

func TestNativeOpenCodeFreeText(t *testing.T) {
	f, c := toolFixture(t, "opencode")
	id := toolConversation(t, c, "opencode", "free text")["agent"].(record)["id"].(string)
	pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
	qs := pending["input"].(record)["questions"].([]any)
	if len(qs) != 1 || qs[0].(record)["options"] == nil || qs[0].(record)["allowOther"] != true {
		t.Error(qs)
	}
	send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "allow", "updatedInput": record{"answers": record{"Note": "  自填内容  "}}}}})
	if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
		t.Fatal(msg)
	}
	awaitProvider(t, c, id, "idle")
	rows := f.ok("agent", "logs", id)["entries"].([]any)
	if len(rows) != 2 || rows[1].(record)["item"].(record)["text"] != `[["自填内容"]]` {
		t.Fatal(rows)
	}
}
