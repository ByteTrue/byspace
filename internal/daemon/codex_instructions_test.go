package daemon

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestCodexConfiguredInstructions(t *testing.T) {
	for _, op := range []string{"thread/start", "thread/resume"} {
		for _, extra := range []string{"", "Profile instructions"} {
			t.Run(op+"/"+extra, func(t *testing.T) {
				agent := result{"cwd": t.TempDir()}
				if op == "thread/resume" {
					agent["persistence"] = result{"sessionId": "existing"}
				}
				options := result{}
				c := &codexProcess{send: make(chan result, 2), messages: make(chan codexMessage, 2)}
				reply := func(value result) {
					c.messages <- codexMessage{ID: json.RawMessage(fmt.Sprint(len(c.messages) + 1)), Result: value}
				}
				if extra != "" {
					options["developerInstructions"] = extra
					reply(result{"config": result{"developer_instructions": "  Host instructions  ", "other": "ignored"}})
				}
				reply(result{"thread": result{"id": "existing"}})
				close(c.messages)
				id, err := c.thread(agent, options)
				if err != nil || id != "existing" {
					t.Fatal("failed to open thread", err)
				}
				if extra != "" {
					req := <-c.send
					if req["method"] != "config/read" || object(req["params"])["cwd"] != agent["cwd"] {
						t.Fatal("did not resolve workspace configuration")
					}
				}
				req := <-c.send
				p := object(req["params"])
				if req["method"] != op || extra != "" && p["developerInstructions"] != "Host instructions\n\nProfile instructions" || extra == "" && p["developerInstructions"] != nil {
					t.Fatal("missing or replaced developer instructions")
				}
				if str(options["developerInstructions"]) != extra {
					t.Fatal("mutated caller options")
				}
			})
		}
	}
}
