package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
)

func serveOpenCode() {
	pass := os.Getenv("OPENCODE_SERVER_PASSWORD")
	if os.Getenv("BYSPACE_TEST_PROFILE") == "opencode" {
		if os.Getenv("OPENCODE_DISABLE_PROJECT_CONFIG") != "" || os.Getenv("OPENCODE_DISABLE_DEFAULT_PLUGINS") != "" {
			os.Exit(78)
		}
		var cfg obj
		if json.Unmarshal([]byte(os.Getenv("OPENCODE_CONFIG_CONTENT")), &cfg) != nil || cfg["model"] != "demo/fast" || cfg["permission"] != "ask" || os.Getenv("OPENCODE_PASSWORD") != pass {
			os.Exit(78)
		}
	}
	if pass == "" || len(os.Args) < 2 || os.Args[1] != "serve" || arg("--hostname") != "127.0.0.1" {
		return
	}
	ln, e := net.Listen("tcp", "127.0.0.1:"+arg("--port"))
	if e != nil {
		return
	}
	fmt.Println("opencode server listening on http://" + ln.Addr().String())
	events := make(chan string, 8)
	http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, key, ok := r.BasicAuth()
		if !ok || user != "opencode" || key != pass {
			http.Error(w, "unauthorized", 401)
			return
		}
		dir := r.URL.Query().Get("directory")
		switch r.Method + " " + r.URL.Path {
		case "GET /global/health":
			fmt.Fprint(w, `{"healthy":true,"version":"1.14.42"}`)
		case "GET /session":
			if dir == "" {
				dir, _ = historyDirectory(nil, "directory").(string)
			}
			json.NewEncoder(w).Encode([]obj{{"id": "ses_past", "directory": dir, "title": "Previous", "time": obj{"updated": 1234567890000}}})
		case "GET /session/ses_past/message":
			fmt.Fprint(w, `[{"info":{"sessionID":"ses_past","role":"user"},"parts":[{"type":"text","text":"User"}]},{"info":{"sessionID":"ses_past","role":"assistant"},"parts":[{"type":"text","text":"Assistant"}]}]`)
		case "GET /provider":
			if _, err := os.Stat("fixture-unconfigured"); err == nil {
				fmt.Fprint(w, `{"connected":[],"all":[{"id":"offline","source":"config","models":{"paid":{"name":"Disconnected"}}}]}`)
				return
			}
			fmt.Fprint(w, `{"connected":["demo"],"all":[{"id":"demo","models":{"fast":{"name":"Fast","id":"fast"}}},{"id":"opencode","source":"api","name":"OpenCode","models":{"fixture-free":{"name":"Fixture Flash Free"}}},{"id":"offline","source":"config","models":{"paid":{"name":"Disconnected"}}}]}`)
		case "GET /command":
			fmt.Fprint(w, `[{"name":"example","description":"Example"}]`)
		case "POST /session", "GET /session/ses_local":
			json.NewEncoder(w).Encode(obj{"id": "ses_local", "directory": dir})
		case "GET /event":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"server.connected\",\"properties\":{}}\n\n")
			w.(http.Flusher).Flush()
			for {
				select {
				case <-r.Context().Done():
					return
				case text := <-events:
					send := func(kind string, p obj) {
						p["sessionID"] = "ses_local"
						b, _ := json.Marshal(obj{"type": kind, "properties": p})
						fmt.Fprintf(w, "data: %s\n\n", b)
						w.(http.Flusher).Flush()
					}
					switch text {
					case "exit":
						os.Exit(1)
					case "free text":
						send("question.asked", obj{"id": "que_1", "questions": []obj{{"header": " Note ", "question": "Any notes?"}}})
						continue
					case "questions":
						send("question.asked", obj{"id": "que_1", "questions": questions("multiple")})
						continue
					case "permission":
						send("permission.asked", obj{"id": "per_1", "permission": "edit", "patterns": []string{"note.txt"}, "metadata": obj{}})
						continue
					case "hold":
						continue
					case "abort":
						send("session.idle", obj{})
						continue
					case "hello":
						text = "Hello"
					case "again":
						text = "Resumed"
					}
					send("message.updated", obj{"info": obj{"id": "msg_reply", "sessionID": "ses_local", "role": "assistant"}})
					if text == "details" {
						for _, status := range []string{"running", "completed"} {
							send("message.part.updated", obj{"part": obj{"type": "tool", "tool": "read", "callID": "call_example", "messageID": "msg_reply", "id": "tool_part", "state": obj{"status": status, "input": obj{"path": "sample"}, "output": "example"}}})
						}
					}
					send("message.part.updated", obj{"part": obj{"type": "text", "messageID": "msg_reply", "id": "part", "text": text}})
					send("session.idle", obj{})
				}
			}
		case "POST /session/ses_local/prompt_async":
			var body obj
			json.NewDecoder(r.Body).Decode(&body)
			events <- body["parts"].([]any)[0].(obj)["text"].(string)
			w.WriteHeader(204)
		case "POST /session/ses_local/abort":
			events <- "abort"
			fmt.Fprint(w, "true")
		case "POST /question/que_1/reply":
			var body obj
			json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body["answers"])
			events <- string(raw)
			fmt.Fprint(w, "true")
		case "POST /question/que_1/reject":
			events <- "Denied"
			fmt.Fprint(w, "true")
		case "POST /permission/per_1/reply":
			var body obj
			json.NewDecoder(r.Body).Decode(&body)
			if body["reply"] == "reject" {
				events <- "Denied"
			}
			fmt.Fprint(w, "true")
		default:
			http.NotFound(w, r)
		}
	}))
}
