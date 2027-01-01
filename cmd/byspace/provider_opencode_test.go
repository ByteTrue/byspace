package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestOpenCodeV2Models(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("location[directory]")
		if !filepath.IsAbs(dir) || r.Method != "GET" {
			http.NotFound(w, r)
			return
		}
		var data []record
		switch r.URL.Path {
		case "/api/plugin", "/api/provider":
			data = []record{{"id": "test"}}
		case "/api/model":
			data = []record{{"id": "disabled", "providerID": "test", "enabled": false}, {"id": "fast", "providerID": "test", "enabled": true, "name": "Fast", "limit": record{"context": 7777}, "variants": []record{{"id": "high"}}}}
		case "/api/agent":
			data = []record{{"id": "build", "name": "Build"}}
		default:
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(record{"location": record{"directory": dir}, "data": data})
	}))
	defer peer.Close()
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("daemon", "config", "set", "agents.openCodeServerURL", peer.URL)
	f.ok("start")
	defer f.cmd("stop").Run()
	models, _ := f.ok("provider", "models", "opencode")["models"].([]any)
	if len(models) != 1 {
		t.Fatal(models)
	}
	m := models[0].(record)
	if m["id"] != "test/fast" || m["contextWindowMaxTokens"] != float64(7777) || m["defaultThinkingOptionId"] != "default" {
		t.Fatal(m)
	}
}

func TestOpenCodeV2History(t *testing.T) {
	var active atomic.Value
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch r.URL.Path {
		case "/global/health":
			http.NotFound(w, r)
		case "/api/plugin":
			fmt.Fprint(w, `{"data":[{"id":"ready"}]}`)
		case "/api/session":
			dir := q.Get("directory")
			if dir == "" {
				dir = active.Load().(string)
			}
			json.NewEncoder(w).Encode(record{"data": []record{
				{"id": "ses_here", "location": record{"directory": dir}, "title": "Existing", "model": record{"providerID": "local", "id": "chosen"}, "agent": "plan", "time": record{"updated": 1700000000000}},
				{"id": "ses_other", "location": record{"directory": dir + "-other"}},
				{"id": "ses_closed", "location": record{"directory": dir}, "time": record{"archived": 1700000000000}},
				{"id": "ses_child", "location": record{"directory": dir}, "parentID": "ses_here"},
			}})
		case "/api/session/ses_here/message":
			if q.Get("cursor") == "next" {
				fmt.Fprint(w, `{"data":[{"type":"assistant","content":[{"type":"text","text":"answer"}]}]}`)
				return
			}
			if q.Get("order") != "asc" {
				t.Error("wrong history order")
			}
			fmt.Fprint(w, `{"data":[{"type":"user","text":"question"}],"cursor":{"next":"next"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("daemon", "config", "set", "agents.openCodeServerURL", peer.URL)
	addr := f.ok("start")["listen"].(string)
	defer f.cmd("stop").Run()
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	w := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}}, "workspace.create.response")["workspace"].(record)
	cwd := w["workspaceDirectory"]
	active.Store(cwd)
	all := rpc(t, c, record{"type": "fetch_recent_provider_sessions_request", "providers": []string{"opencode"}}, "fetch_recent_provider_sessions_response")
	if entries := all["entries"].([]any); len(entries) != 1 || entries[0].(record)["providerHandleId"] != "ses_here" {
		t.Fatal(all)
	}
	listed := rpc(t, c, record{"type": "fetch_recent_provider_sessions_request", "providers": []string{"opencode"}, "cwd": cwd}, "fetch_recent_provider_sessions_response")
	rows, _ := listed["entries"].([]any)
	if len(rows) != 1 || rows[0].(record)["providerHandleId"] != "ses_here" {
		t.Fatal(listed)
	}
	req := record{"type": "import_agent_request", "providerId": "opencode", "workspaceId": w["id"], "cwd": cwd, "providerHandleId": "ses_other"}
	if out := rpc(t, c, req, "status"); out["status"] != "agent_create_failed" {
		t.Fatal(out)
	}
	req["providerHandleId"] = "ses_here"
	if out := rpc(t, c, req, "status"); out["status"] != "agent_resumed" || out["timelineSize"] != float64(2) {
		t.Fatal(out)
	} else if a := out["agent"].(record); a["title"] != "Existing" || a["model"] != "local/chosen" || a["currentModeId"] != "plan" {
		t.Fatal("lost OpenCode import settings", a["title"], a["model"], a["currentModeId"])
	}
}

func TestOpenCodeV2Conversation(t *testing.T) {
	events := make(chan string, 8)
	var changedAgent, changedModel, updatedCommands, hasPrompt atomic.Bool
	var steers atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("location[directory]")
		switch r.Method + " " + r.URL.Path {
		case "GET /global/health":
			http.NotFound(w, r)
		case "GET /api/plugin":
			fmt.Fprint(w, `{"data":[{"id":"ready"}]}`)
		case "POST /api/session", "GET /api/session/ses_local":
			hasPrompt.Store(false)
			if r.Method == "POST" {
				var req struct {
					Model       struct{ ProviderID, ID string }
					Location    struct{ Directory string }
					Permissions []struct{ Effect string }
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Model.ProviderID != "local" || req.Model.ID != "fast" || req.Location.Directory != dir || dir == "" || len(req.Permissions) != 1 || req.Permissions[0].Effect != "ask" {
					t.Error("bad session request")
					http.Error(w, "bad", 400)
					return
				}
			}
			json.NewEncoder(w).Encode(record{"data": record{"id": "ses_local", "location": record{"directory": dir}, "agent": "build", "model": record{"providerID": "local", "id": "fast"}}})
		case "PUT /api/experimental/session/ses_local/instructions/entries/byspace":
			var req struct{ Value string }
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Value != "Session rules.\n\nHost rules." || dir == "" {
				t.Error("wrong scoped instructions")
			}
			hasPrompt.Store(true)
			fmt.Fprint(w, `{}`)
		case "POST /api/session/ses_local/agent":
			var body struct{ Agent string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Agent != "plan" {
				t.Error("wrong resumed agent")
			}
			changedAgent.Store(true)
			w.WriteHeader(204)
		case "POST /api/session/ses_local/model":
			var body struct {
				Model struct{ ProviderID, ID, Variant string }
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model.ProviderID != "fixture" || body.Model.ID != "alt/fast" || body.Model.Variant != "high" {
				t.Error("wrong resumed model")
			}
			changedModel.Store(true)
			w.WriteHeader(204)
		case "GET /api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			emit := func(kind string, data record) {
				if data["sessionID"] == nil && kind != "form.created" {
					data["sessionID"] = "ses_local"
				}
				b, _ := json.Marshal(record{"type": kind, "data": data})
				fmt.Fprintf(w, "data: %s\n\n", b)
				w.(http.Flusher).Flush()
			}
			for {
				select {
				case <-r.Context().Done():
					return
				case text := <-events:
					emit("session.execution.succeeded", record{"sessionID": "other"})
					switch text {
					case "form", "decline":
						fields := []record{
							{"type": "string", "key": "note", "title": "Note", "required": true},
							{"type": "multiselect", "key": "colors", "title": "Colors", "options": []record{{"value": "r", "label": "Red"}, {"value": "b", "label": "Blue"}}},
							{"type": "boolean", "key": "confirm", "title": "Confirm"},
						}
						for _, sid := range []string{"other", "ses_local"} {
							emit("form.created", record{"form": record{"sessionID": sid, "id": "form_" + sid, "title": "Review", "fields": fields}})
						}
					case "ask":
						emit("permission.asked", record{"id": "perm_local", "action": "shell", "resources": []string{"fixture"}})
					case "declined":
						emit("session.tool.input.started", record{"id": "question-1", "name": "question"})
						emit("session.tool.failed", record{"id": "question-1", "error": record{"type": "aborted", "message": "The user dismissed this question"}})
						emit("session.execution.interrupted", record{})
					case "hold":
					case "split":
						for _, id := range []string{"first", "second"} {
							emit("session.text.delta", record{"assistantMessageID": id, "ordinal": 0, "delta": "Reply "})
							emit("session.text.ended", record{"assistantMessageID": id, "ordinal": 0, "text": "Reply " + id})
						}
						emit("session.execution.succeeded", record{})
					case "cancelled":
						emit("session.execution.interrupted", record{})
					default:
						emit("session.text.delta", record{"assistantMessageID": "reply", "ordinal": 0, "delta": "Answer "})
						emit("session.text.ended", record{"assistantMessageID": "reply", "ordinal": 0, "text": "Answer " + text})
						emit("session.execution.succeeded", record{})
					}
				}
			}
		case "GET /api/command":
			if updatedCommands.Load() {
				fmt.Fprint(w, `{"data":[{"name":"check"},{"name":"new-command"}]}`)
				return
			}
			fmt.Fprint(w, `{"data":[{"name":"check","description":"Inspect"},{"name":"compact"}]}`)
		case "GET /api/skill":
			fmt.Fprint(w, `{"data":[{"id":"check"},{"id":"review"}]}`)
		case "POST /api/session/ses_local/command":
			var body struct{ Name, Text string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name != "check" || body.Text != "two words" {
				t.Error("bad command", body)
			}
			events <- "checked"
			fmt.Fprint(w, `{"data":{}}`)
		case "POST /api/session/ses_local/compact":
			events <- "compacted"
			fmt.Fprint(w, `{"data":{}}`)
		case "POST /api/session/ses_local/prompt":
			if !hasPrompt.Load() {
				t.Error("no active instructions")
			}
			var body struct {
				Text     string
				Skills   []record
				Delivery string
				Metadata record
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Text == "" {
				http.Error(w, "prompt", 400)
				return
			}
			if body.Delivery == "steer" {
				if body.Text == "reject" {
					http.Error(w, "busy", 409)
					return
				}
				if body.Text != "use @review" || len(body.Skills) != 1 || body.Metadata["paseoClientMessageId"] != "steer-ok" {
					t.Errorf("bad steer %v", body)
				}
				steers.Add(1)
				fmt.Fprint(w, `{"data":{}}`)
				return
			}
			if body.Text == "again" && (!changedAgent.Load() || !changedModel.Load()) {
				t.Error("sent prompt before applying resumed settings")
			}
			if body.Text == "Use the review skill." && (len(body.Skills) != 1 || body.Skills[0]["id"] != "review") {
				t.Error("missing skill attachment")
			}
			events <- body.Text
			fmt.Fprint(w, `{"data":{}}`)
		case "POST /api/session/ses_local/permission/perm_local/reply":
			var reply struct{ Decision string }
			if json.NewDecoder(r.Body).Decode(&reply) != nil || reply.Decision != "reject" {
				t.Error("expected rejection")
			}
			events <- "denied"
			w.WriteHeader(204)
		case "POST /api/session/ses_local/form/form_ses_local/reply":
			var body struct {
				Answer struct {
					Note    string
					Colors  []string
					Confirm *bool
				}
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Answer.Note != "yes, please" || len(body.Answer.Colors) != 2 || body.Answer.Colors[0] != "r" || body.Answer.Colors[1] != "b" || body.Answer.Confirm == nil || *body.Answer.Confirm {
				t.Error("incorrect typed form answer")
			}
			events <- "answered"
			w.WriteHeader(204)
		case "DELETE /api/session/ses_local/form/form_ses_local":
			events <- "declined"
			w.WriteHeader(204)
		case "POST /api/session/ses_local/interrupt":
			events <- "cancelled"
			fmt.Fprint(w, `{"interrupted":true}`)
		default:
			t.Error(r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("daemon", "config", "set", "agents.openCodeServerURL", peer.URL)
	addr := f.ok("start")["listen"].(string)
	defer f.cmd("stop").Run()
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	rpc(t, c, record{"type": "set_daemon_config_request", "config": record{"appendSystemPrompt": " Host rules. "}}, "set_daemon_config_response")
	got := rpc(t, c, record{"type": "workspace.create.request", "source": record{"kind": "managed_directory"}, "idempotencyKey": "v2", "agent": record{"config": record{"provider": "opencode", "model": "local/fast", "cwd": "", "systemPrompt": " Session rules. "}, "initialPrompt": "ask", "clientMessageId": "first"}}, "workspace.create.response")
	if got["agent"] == nil {
		t.Fatal(got)
	}
	id := got["agent"].(record)["id"].(string)
	pending := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
	send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": pending["id"], "response": record{"behavior": "deny"}}})
	if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
		t.Fatal(msg)
	}
	awaitProvider(t, c, id, "idle")
	settings := record{"modeId": "plan", "modelId": "fixture/alt/fast", "thinkingOptionId": "high"}
	if got := rpc(t, c, record{"type": "agent.config.apply.request", "agentId": id, "config": settings}, "agent.config.apply.response"); got["accepted"] != true {
		t.Fatal(got)
	}
	message(t, c, id, "second", "again", "queue")
	awaitProvider(t, c, id, "idle")
	rows := f.ok("agent", "logs", id)["entries"].([]any)
	if len(rows) != 4 || rows[1].(record)["item"].(record)["text"] != "Answer denied" || rows[3].(record)["item"].(record)["text"] != "Answer again" {
		t.Fatal(rows)
	}
	updatedCommands.Store(true)
	for _, target := range []record{{"agentId": id}, {"agentId": "draft", "draftConfig": record{"provider": "opencode", "cwd": got["agent"].(record)["cwd"]}}} {
		target["type"] = "list_commands_request"
		commands := rpc(t, c, target, "list_commands_response")["commands"].([]any)
		if len(commands) != 5 {
			t.Fatal(commands)
		}
	}
	for text, want := range map[string]string{"/check two words": "checked", "/compact": "compacted", "/summarize": "compacted", "/unknown": "/unknown", "/review": "Use the review skill."} {
		if r := message(t, c, id, text, text, "queue"); r["accepted"] != true {
			t.Fatal(r)
		}
		awaitProvider(t, c, id, "idle")
		rows := f.ok("agent", "logs", id)["entries"].([]any)
		if last := rows[len(rows)-1].(record)["item"].(record)["text"]; last != "Answer "+want {
			t.Fatal(text, last)
		}
	}
	for _, text := range []string{"form", "decline"} {
		message(t, c, id, text, text, "queue")
		request := awaitProvider(t, c, id, "permission")["pendingPermissions"].([]any)[0].(record)
		if request["kind"] != "question" || len(request["input"].(record)["questions"].([]any)) != 3 {
			t.Fatal(request)
		}
		response := record{"behavior": "deny"}
		if text == "form" {
			response = record{"behavior": "allow", "updatedInput": record{"answers": record{"Note": "yes, please", "Colors": "Red, Blue", "Confirm": "No"}}}
		}
		send(t, c, record{"type": "session", "message": record{"type": "agent_permission_response", "agentId": id, "requestId": request["id"], "response": response}})
		if msg := receive(t, c)["message"].(record); msg["type"] != "agent_permission_resolved" {
			t.Fatal(msg)
		}
		awaitProvider(t, c, id, "idle")
	}
	rows = f.ok("agent", "logs", id)["entries"].([]any)
	last := rows[len(rows)-1].(record)["item"].(record)
	if last["callId"] != "question-1" || last["status"] != "canceled" || last["error"] != nil {
		t.Fatal("incorrect dismissal status", last)
	}
	message(t, c, id, "third", "hold", "queue")
	if r := message(t, c, id, "steer-bad", "reject", "steer"); r["accepted"] != false {
		t.Fatal(r)
	}
	for range 2 {
		if r := message(t, c, id, "steer-ok", "use /review", "steer"); r["disposition"] != "steered" {
			t.Fatal(r)
		}
	}
	if steers.Load() != 1 {
		t.Fatal("duplicate steer", steers.Load())
	}
	if r := message(t, c, id, "steer-command", "/check two words", "steer"); r["disposition"] != "turn_started" {
		t.Fatal(r)
	}
	awaitProvider(t, c, id, "idle")
	message(t, c, id, "two-replies", "split", "queue")
	awaitProvider(t, c, id, "idle")
	rows = f.ok("agent", "logs", id)["entries"].([]any)
	a, b := rows[len(rows)-2].(record)["item"].(record), rows[len(rows)-1].(record)["item"].(record)
	if a["text"] != "Reply first" || b["text"] != "Reply second" || a["messageId"] == b["messageId"] {
		t.Fatal(a, b)
	}
	message(t, c, id, "fourth", "hold", "queue")
	if out := rpc(t, c, record{"type": "cancel_agent_request", "agentId": id}, "cancel_agent_response"); out["error"] != nil || out["agent"].(record)["status"] != "idle" {
		t.Fatal(out)
	}
}

func TestNativeOpenCodeExistingServer(t *testing.T) {
	events := make(chan string, 8)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("directory")
		switch r.Method + " " + r.URL.Path {
		case "GET /global/health":
			fmt.Fprint(w, `{"healthy":true,"version":"1.14.42"}`)
		case "GET /command":
			fmt.Fprint(w, `[{"name":"inspect","hints":["$1"],"source":"skill"}]`)
		case "POST /session/ses_owner/command":
			var body struct{ Command, Arguments, Model string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Command != "inspect" || body.Arguments != "project" || body.Model != "opencode/fast" {
				t.Error(body)
			}
			events <- "Inspected"
			w.WriteHeader(204)
		case "POST /session/ses_owner/summarize":
			var body struct{ ProviderID, ModelID string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.ProviderID != "opencode" || body.ModelID != "fast" {
				t.Error(body)
			}
			events <- "Summarized"
			w.WriteHeader(204)
		case "POST /session", "GET /session/ses_owner":
			if dir == "" {
				http.Error(w, "missing workspace", 400)
				return
			}
			json.NewEncoder(w).Encode(record{"id": "ses_owner", "directory": dir})
		case "GET /event":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"server.connected\",\"properties\":{}}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				return
			case text := <-events:
				fmt.Fprint(w, "data: {\"type\":\"session.idle\",\"properties\":{\"sessionID\":\"ses_other\"}}\n\n")
				for _, v := range []record{
					{"type": "message.updated", "properties": record{"info": record{"id": "msg_reply", "sessionID": "ses_owner", "role": "assistant"}}},
					{"type": "message.part.updated", "properties": record{"sessionID": "ses_owner", "part": record{"type": "text", "messageID": "msg_reply", "id": "part", "text": text}}},
					{"type": "session.idle", "properties": record{"sessionID": "ses_owner"}},
				} {
					data, _ := json.Marshal(v)
					fmt.Fprintf(w, "data: %s\n\n", data)
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}
		case "POST /session/ses_owner/prompt_async":
			var body struct {
				Model struct{ ProviderID, ModelID string }
				Parts []struct{ Text string }
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Model.ProviderID != "opencode" || body.Model.ModelID != "fast" || len(body.Parts) != 1 {
				http.Error(w, "bad prompt", 400)
				return
			}
			if body.Parts[0].Text == "again" {
				events <- "Resumed"
			} else {
				events <- "Hello"
			}
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	f := isolated(t)
	f.ok("daemon", "config", "set", "daemon.listen", "127.0.0.1:0")
	f.ok("daemon", "config", "set", "agents.openCodeServerURL", peer.URL)
	addr := f.ok("start")["listen"].(string)
	t.Cleanup(func() { f.cmd("stop").Run() })
	c, _ := invited(t, addr, f.ok("access", "invite", "--add-device", "owner")["token"])
	got := toolConversation(t, c, "opencode", "hello")
	if got["agent"] == nil {
		t.Fatal(got)
	}
	id := got["agent"].(record)["id"].(string)
	awaitProvider(t, c, id, "idle")
	if m := message(t, c, id, "second", "again", "queue"); m["accepted"] != true {
		t.Fatal(m)
	}
	awaitProvider(t, c, id, "idle")
	rows := f.ok("agent", "logs", id)["entries"].([]any)
	if len(rows) != 4 || rows[1].(record)["item"].(record)["text"] != "Hello" || rows[3].(record)["item"].(record)["text"] != "Resumed" {
		t.Fatal(rows)
	}
	for text, want := range map[string]string{"/inspect project": "Inspected", "/summarize": "Summarized"} {
		if m := message(t, c, id, text, text, "queue"); m["accepted"] != true {
			t.Fatal(m)
		}
		awaitProvider(t, c, id, "idle")
		rows := f.ok("agent", "logs", id)["entries"].([]any)
		if last := rows[len(rows)-1].(record)["item"].(record)["text"]; last != want {
			t.Fatal(last)
		}
	}
	f.ok("stop")
	resp, e := peer.Client().Get(peer.URL + "/global/health")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
}
