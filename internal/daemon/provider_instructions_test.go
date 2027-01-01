package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestOpenCodeInstructions(t *testing.T) {
	cwd := t.TempDir()
	var cleared, sent atomic.Bool
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /global/health":
			json.NewEncoder(w).Encode(result{"version": "1.2.0"})
		case "POST /session":
			json.NewEncoder(w).Encode(result{"id": "ses_local", "directory": cwd})
		case "GET /command":
			json.NewEncoder(w).Encode([]result{})
		case "POST /session/ses_local/prompt_async":
			var body result
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["system"] != "local instructions" {
				t.Error("missing v1 system field")
			}
			sent.Store(true)
		case "GET /api/experimental/session/ses_local/instructions/entries":
			json.NewEncoder(w).Encode(result{"data": []result{{"key": "paseo"}, {"key": "other"}, {"key": "byspace"}}})
		case "DELETE /api/experimental/session/ses_local/instructions/entries/byspace":
			if r.URL.Query().Get("location[directory]") != cwd {
				t.Error("wrong workspace")
			}
			cleared.Store(true)
		default:
			t.Error("unexpected request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()
	client := openCodeClient(t.Context(), peer.URL, cwd, "", nil)
	defer client.close()
	o := client.openCode
	o.instructions = "local instructions"
	if _, err := o.open(result{}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.prompt([]result{{"type": "text", "text": "hello"}}, 0); err != nil || !sent.Load() {
		t.Fatal(err)
	}
	o.instructions = ""
	if err := o.syncInstructions(o.id, true); err != nil || !cleared.Load() {
		t.Fatal("stale host instructions", err)
	}
}
