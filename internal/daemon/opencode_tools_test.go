package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestOpenCodeSessionToolScope(t *testing.T) {
	var count atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var frame result
		if r.Method != "POST" || r.URL.Query().Get("location[directory]") != "workspace" || json.NewDecoder(r.Body).Decode(&frame) != nil {
			t.Error("bad RPC")
			return
		}
		in := object(frame["input"])
		if in["sessionID"] != "verified" || in["binding"] == "" {
			t.Error("missing binding")
		}
		switch r.URL.Path {
		case "/api/rpc/byspace.session/bind":
			if count.Add(1) == 1 {
				http.Error(w, "loading", 400)
				return
			}
			tools := array(in["tools"])
			if len(tools) != 1 || object(tools[0])["name"] != "list_profiles" {
				t.Error("unexpected tools")
			}
		case "/api/rpc/byspace.session/unbind":
			count.Add(1)
		default:
			t.Error("unexpected request")
		}
		json.NewEncoder(w).Encode(result{"output": result{"ok": true}})
	}))
	defer server.Close()
	tools := []result{{"name": "list_profiles"}}
	for _, managed := range []bool{false, true} {
		var release func()
		if managed {
			release = func() {}
		}
		c := openCodeClient(context.Background(), server.URL, "workspace", "", release)
		o := c.openCode
		o.v2 = true
		o.id = "verified"
		o.sessionTools = tools
		if err := o.bindTools(); err != nil {
			t.Fatal(err)
		}
		c.close()
		if !managed && count.Load() != 0 {
			t.Fatal("changed external server")
		}
	}
	if count.Load() != 3 {
		t.Fatal("missing binding lifecycle", count.Load())
	}
}
