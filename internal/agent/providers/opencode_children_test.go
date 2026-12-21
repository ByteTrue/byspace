package providers

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOpenCodeV2SubagentsCompleteConfirmedInactiveDescendants(t *testing.T) {
	for _, active := range []string{
		`{"data":{"active":{"type":"busy"}}}`,
		`{"active":{"type":"busy"}}`,
	} {
		t.Run(active, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/session":
					_, _ = w.Write([]byte(`{"data":[
						{"id":"nested","parentID":"child"},
						{"id":"child","parentID":"root"},
						{"id":"stale","parentID":"root","status":"busy"},
						{"id":"failed","parentID":"root","status":"busy","outcome":"failed"},
						{"id":"canceled","parentID":"child","status":"idle","outcome":"interrupted"},
						{"id":"active","parentID":"root","outcome":"succeeded"},
						{"id":"unrelated","parentID":"other"}
					]}`))
				case "/api/session/active":
					_, _ = w.Write([]byte(active))
				case "/api/session/nested/message", "/api/session/child/message", "/api/session/stale/message", "/api/session/failed/message", "/api/session/canceled/message", "/api/session/active/message":
					_, _ = w.Write([]byte(`{"data":[]}`))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "root", cwd: "/workspace"}
			children := s.ListSubagents("agent")
			byID := make(map[string]sdk.SubagentDescriptor, len(children))
			for _, child := range children {
				byID[child.ID] = child
			}
			want := map[string]string{"child": "completed", "nested": "completed", "stale": "completed", "failed": "failed", "canceled": "canceled", "active": "running"}
			if len(children) != len(want) {
				t.Fatalf("children = %#v, want only root descendants", children)
			}
			for id, status := range want {
				if byID[id].Status != status {
					t.Errorf("%s status = %q, want %q", id, byID[id].Status, status)
				}
			}
			if parent := byID["nested"].ParentSubagentID; parent == nil || *parent != "child" {
				t.Errorf("nested parent = %v, want child", parent)
			}
		})
	}
}

func TestOpenCodeV2SubagentsPreserveUnknownActivityUntilConfirmedInactive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		drop   bool
	}{
		{name: "http failure", status: http.StatusServiceUnavailable, body: `{}`},
		{name: "http failure with active-looking body", status: http.StatusServiceUnavailable, body: `{"data":{"failed":{}}}`},
		{name: "unexpected http success", status: http.StatusAccepted, body: `{}`},
		{name: "malformed json", body: `{"data":`},
		{name: "null response", body: `null`},
		{name: "null data", body: `{"data":null}`},
		{name: "array response", body: `[]`},
		{name: "array data", body: `{"data":[]}`},
		{name: "connection failure", drop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var phase atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/api/session":
					_, _ = w.Write([]byte(`{"data":[
						{"id":"nested","parentID":"child"},
						{"id":"child","parentID":"root"},
						{"id":"failed","parentID":"root","outcome":"failed"},
						{"id":"canceled","parentID":"child","outcome":"interrupted"},
						{"id":"completed","parentID":"root","time":{"completed":123}}
					]}`))
				case "/api/session/active":
					switch phase.Load() {
					case 0:
						_, _ = w.Write([]byte(`{"data":{"child":{},"nested":{}}}`))
					case 1:
						if tc.drop {
							conn, _, err := w.(http.Hijacker).Hijack()
							if err != nil {
								t.Errorf("hijack fixture connection: %v", err)
								return
							}
							_ = conn.Close()
							return
						}
						if tc.status != 0 {
							w.WriteHeader(tc.status)
						}
						_, _ = w.Write([]byte(tc.body))
					default:
						_, _ = w.Write([]byte(`{"data":{}}`))
					}
				case "/api/session/nested/message", "/api/session/child/message", "/api/session/failed/message", "/api/session/canceled/message", "/api/session/completed/message":
					_, _ = w.Write([]byte(`{"data":[]}`))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "root", cwd: "/workspace"}
			for i, step := range []struct {
				name string
				want map[string]string
			}{
				{name: "active", want: map[string]string{"child": "running", "nested": "running", "failed": "failed", "canceled": "canceled", "completed": "completed"}},
				{name: "unknown", want: map[string]string{"child": "running", "nested": "running", "failed": "failed", "canceled": "canceled", "completed": "completed"}},
				{name: "inactive", want: map[string]string{"child": "completed", "nested": "completed", "failed": "failed", "canceled": "canceled", "completed": "completed"}},
			} {
				phase.Store(int32(i))
				got := map[string]string{}
				for _, child := range s.ListSubagents("agent") {
					got[child.ID] = child.Status
				}
				if !reflect.DeepEqual(got, step.want) {
					t.Errorf("%s statuses = %v, want %v", step.name, got, step.want)
				}
			}
		})
	}
}
