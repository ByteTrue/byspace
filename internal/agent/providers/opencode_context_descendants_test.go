package providers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestOpenCodeDescendantContextFollowsOnlyItsNativeOwnerAndReconnects(t *testing.T) {
	type update struct {
		id        string
		variables map[string]string
	}
	updates := make(chan update, 64)
	streams := make(chan chan map[string]any, 8)
	var mu sync.Mutex
	environments := map[string]map[string]string{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/environment") {
			var input struct {
				Variables map[string]string `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&input)
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/environment")
			mu.Lock()
			environments[id] = input.Variables
			mu.Unlock()
			updates <- update{id, input.Variables}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/api/session" {
			children := map[string][]map[string]string{
				"root-one":  {{"id": "child-one", "parentID": "root-one"}},
				"child-one": {{"id": "grandchild-one", "parentID": "child-one"}},
				"root-two":  {{"id": "child-two", "parentID": "root-two"}},
			}
			data := children[r.URL.Query().Get("parentID")]
			if data == nil {
				data = []map[string]string{}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "cursor": map[string]any{"next": nil}})
			return
		}
		if r.URL.Path == "/api/event" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			events := make(chan map[string]any, 8)
			streams <- events
			for {
				select {
				case <-r.Context().Done():
					return
				case event, ok := <-events:
					if !ok {
						return
					}
					payload, _ := json.Marshal(event)
					_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
					w.(http.Flusher).Flush()
				}
			}
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer peer.Close()
	cfg := LaunchConfig{Cwd: t.TempDir(), SessionHandle: "root-one", Env: []string{"BYSPACE_AGENT_ID=agent-one"}}
	first, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	cfg.SessionHandle = "root-two"
	cfg.Env = []string{"BYSPACE_AGENT_ID=agent-two"}
	second, err := newOpenCodeV2SessionWithContext(cfg, peer.URL, "", false, newOpenCodeSessionContext(cfg))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	waitStream := func() chan map[string]any {
		select {
		case stream := <-streams:
			return stream
		case <-time.After(3 * time.Second):
			t.Fatal("event stream missing")
			return nil
		}
	}
	one, two := waitStream(), waitStream()
	created := func(id, parent string) map[string]any {
		return map[string]any{"type": "session.created", "data": map[string]any{"sessionID": id, "parentID": parent}}
	}
	for _, stream := range []chan map[string]any{one, two} {
		stream <- created("child-one", "root-one")
		stream <- created("grandchild-one", "child-one")
		stream <- created("unrelated", "unknown-parent")
		stream <- created("child-two", "root-two")
	}
	want := map[string]string{"child-one": "agent-one", "grandchild-one": "agent-one", "child-two": "agent-two"}
	deadline := time.After(3 * time.Second)
	for len(want) > 0 {
		select {
		case got := <-updates:
			if agent, exists := want[got.id]; exists {
				if got.variables["BYSPACE_AGENT_ID"] != agent {
					t.Fatalf("%s attributed to %s", got.id, got.variables["BYSPACE_AGENT_ID"])
				}
				delete(want, got.id)
			}
		case <-deadline:
			t.Fatalf("descendant context not bound: %v", want)
		}
	}
	mu.Lock()
	if environments["unrelated"] != nil {
		t.Error("unrelated session acquired Agent context")
	}
	mu.Unlock()
	close(one)
	_ = waitStream()
	// Reconnecting must restore a process-local environment, including descendants.
	want = map[string]string{"root-one": "agent-one", "child-one": "agent-one", "grandchild-one": "agent-one"}
	// The first connection can belong to either root, so accept the matching family.
	mu.Lock()
	delete(environments, "unrelated")
	mu.Unlock()
	select {
	case got := <-updates:
		if got.id == "root-two" {
			want = map[string]string{"root-two": "agent-two", "child-two": "agent-two"}
		}
		if want[got.id] == got.variables["BYSPACE_AGENT_ID"] {
			delete(want, got.id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reconnect did not restore native context")
	}
	deadline = time.After(3 * time.Second)
	for len(want) > 0 {
		select {
		case got := <-updates:
			if want[got.id] == got.variables["BYSPACE_AGENT_ID"] {
				delete(want, got.id)
			}
		case <-deadline:
			t.Fatalf("reconnect left descendant context unrestored: %v", want)
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if environments["child-one"]["BYSPACE_AGENT_ID"] != "" || environments["grandchild-one"]["BYSPACE_AGENT_ID"] != "" {
		t.Error("closed root retained descendant bindings")
	}
	if environments["child-two"]["BYSPACE_AGENT_ID"] != "agent-two" {
		t.Error("closing root-one cleared root-two's descendant")
	}
}
