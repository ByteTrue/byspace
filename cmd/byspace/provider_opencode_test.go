package main_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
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

func TestNativeOpenCodeExistingServer(t *testing.T) {
	events := make(chan string, 8)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dir := r.URL.Query().Get("directory")
		switch r.Method + " " + r.URL.Path {
		case "GET /global/health":
			fmt.Fprint(w, `{"healthy":true,"version":"1.14.42"}`)
		case "GET /command":
			fmt.Fprint(w, "[]")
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
	f.ok("stop")
	resp, e := peer.Client().Get(peer.URL + "/global/health")
	if e != nil {
		t.Fatal(e)
	}
	resp.Body.Close()
}
