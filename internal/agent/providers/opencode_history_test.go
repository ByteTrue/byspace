package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestOpenCodeV2NativeHistoryAndSessionListing(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/session":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"id": "child", "parentID": "parent", "location": map[string]any{"directory": "/workspace/a"}},
				map[string]any{"id": "archived", "location": map[string]any{"directory": "/workspace/a"}, "time": map[string]any{"archived": "2026-01-01T00:00:00Z"}},
				map[string]any{"id": "ses_new", "title": "Selected session", "location": map[string]any{"directory": "/workspace/a"}, "time": map[string]any{"updated": "2026-01-02T00:00:00Z"}},
			}, "cursor": map[string]any{"next": nil}})
		case "/api/session/ses_new/message":
			_ = json.NewEncoder(w).Encode([]any{
				map[string]any{"id": "user-1", "type": "user", "text": "hello", "time": map[string]any{"created": 1}},
				map[string]any{"id": "assistant-1", "type": "assistant", "content": []any{map[string]any{"type": "text", "text": "hi"}}, "time": map[string]any{"created": 2, "completed": 3}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("OPENCODE_SERVER_URL", server.URL)
	listed, err := ListOpenCodeSessions(context.Background(), LaunchConfig{Provider: "opencode"}, "", "/workspace/a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ProviderHandleID != "ses_new" || listed[0].Title != "Selected session" {
		t.Fatalf("listed = %#v", listed)
	}
	s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "ses_new", cwd: "/workspace/a", partTypes: map[string]string{}, messageRoles: map[string]string{}, materializedText: map[string]string{}, closedParts: map[string]bool{}, toolIndexByID: map[string]int{}, eventSubscribers: map[int]func(map[string]any){}, eventTimelineIndex: -1}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	timeline := s.Timeline()
	if len(timeline) != 2 || timeline[0].Item.Type != "user_message" || timeline[0].Item.Text != "hello" || timeline[1].Item.Type != "assistant_message" || timeline[1].Item.Text != "hi" {
		t.Fatalf("timeline = %#v", timeline)
	}
}

func TestOpenCodeV2HistoryTool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"type":"assistant","id":"msg_1","content":[
			{"type":"tool","id":"call_1","name":"read","state":{"status":"completed","input":{"path":"local.txt"},"content":[{"type":"text","text":"sapphire"}]}}
		]}]}`))
	}))
	defer server.Close()
	s := newOpenCodeEventFixture()
	s.baseURL, s.httpClient, s.version = server.URL, server.Client(), 2
	if err := s.LoadNativeHistory(t.Context()); err != nil {
		t.Fatal(err)
	}
	entries := s.Timeline()
	if len(entries) != 1 {
		t.Fatalf("entries = %#v", entries)
	}
	item := entries[0].Item
	detail, _ := item.Detail.(map[string]any)
	if item.Name != "read" || item.CallID != "call_1" || item.Status != "completed" || detail["filePath"] != "local.txt" || detail["content"] != "sapphire" {
		t.Fatalf("tool = %#v", item)
	}
}

func TestOpenCodeV1HistoryImportsUserAndAssistant(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]any{
			map[string]any{"info": map[string]any{"id": "u1", "sessionID": "s1", "role": "user"}, "parts": []any{map[string]any{"id": "up", "sessionID": "s1", "messageID": "u1", "type": "text", "text": "import only this session"}}},
			map[string]any{"info": map[string]any{"id": "a1", "sessionID": "s1", "role": "assistant", "time": map[string]any{"completed": 1}}, "parts": []any{map[string]any{"id": "ap", "sessionID": "s1", "messageID": "a1", "type": "text", "text": "done", "time": map[string]any{"end": 1}}}},
		})
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 1, httpClient: server.Client(), sessionID: "s1", partTypes: map[string]string{}, messageRoles: map[string]string{}, materializedText: map[string]string{}, closedParts: map[string]bool{}, toolIndexByID: map[string]int{}, eventSubscribers: map[int]func(map[string]any){}, eventTimelineIndex: -1}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	entries := s.Timeline()
	if len(entries) != 2 || entries[0].Item.Type != "user_message" || entries[1].Item.Text != "done" {
		t.Fatalf("entries = %#v", entries)
	}
}

func TestOpenCodeV2SubagentsUseFlatSessionParentID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/child/message" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{
				"type": "assistant", "agent": "explore", "model": map[string]any{"id": "big-pickle", "variant": "default"},
				"tokens": map[string]any{"input": 1000, "output": 20, "reasoning": 5},
			}}})
			return
		}
		if r.URL.Path != "/api/session" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"id": "child", "parentID": "parent", "title": "Child", "directory": "/workspace"},
			map[string]any{"id": "other", "parentID": "other-parent", "title": "Other"},
		}})
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "parent", cwd: "/workspace"}
	subagents := s.ListSubagents("agent")
	if len(subagents) != 1 || subagents[0].ID != "child" || subagents[0].ParentAgentID != "agent" {
		t.Fatalf("subagents = %#v", subagents)
	}
	if subagents[0].Subtitle == nil || *subagents[0].Subtitle != "explore · big-pickle · 1k tok" {
		t.Fatalf("subtitle = %#v", subagents[0].Subtitle)
	}
}

func TestOpenCodeListSubagentsUsesStableTimestamps(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/message") {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{
				"id":        "child-numeric",
				"parentID":  "parent",
				"title":     "Numeric child",
				"directory": "/workspace",
				"time":      map[string]any{"created": 1700000000000, "updated": 1700000005000},
			},
			map[string]any{
				"id":        "child-string",
				"parentID":  "parent",
				"title":     "String child",
				"directory": "/workspace",
				"time":      map[string]any{"created": "2026-01-02T00:00:00Z", "updated": "2026-01-02T00:05:00Z"},
			},
			map[string]any{
				"id":        "child-untimed",
				"parentID":  "parent",
				"title":     "Untimed child",
				"directory": "/workspace",
			},
		}})
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "parent", cwd: "/workspace"}
	first := s.ListSubagents("agent")
	second := s.ListSubagents("agent")
	if len(first) != 3 || len(second) != 3 {
		t.Fatalf("first=%#v second=%#v", first, second)
	}
	if first[0].CreatedAt != "2023-11-14T22:13:20Z" || first[0].UpdatedAt != "2023-11-14T22:13:25Z" {
		t.Fatalf("numeric child timestamps = (%q, %q)", first[0].CreatedAt, first[0].UpdatedAt)
	}
	if first[1].CreatedAt != "2026-01-02T00:00:00Z" || first[1].UpdatedAt != "2026-01-02T00:05:00Z" {
		t.Fatalf("string child timestamps = (%q, %q)", first[1].CreatedAt, first[1].UpdatedAt)
	}
	const epoch = "1970-01-01T00:00:00Z"
	untimedStable := first[2].CreatedAt == epoch && first[2].UpdatedAt == epoch
	untimedRepeated := second[2].CreatedAt == epoch && second[2].UpdatedAt == epoch
	if !untimedStable || !untimedRepeated {
		t.Fatalf("untimed child timestamps not stable: first=(%q, %q) second=(%q, %q)",
			first[2].CreatedAt, first[2].UpdatedAt, second[2].CreatedAt, second[2].UpdatedAt)
	}
}

func TestOpenCodeListSessionsExcludesAllParentIDSpellings(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
			map[string]any{"id": "child-1", "parentID": "root", "location": map[string]any{"directory": "/workspace/a"}},
			map[string]any{"id": "child-2", "parentId": "root", "location": map[string]any{"directory": "/workspace/a"}},
			map[string]any{"id": "child-3", "parent_id": "root", "location": map[string]any{"directory": "/workspace/a"}},
			map[string]any{"id": "root", "title": "Root", "location": map[string]any{"directory": "/workspace/a"}, "time": map[string]any{"updated": 1700000000000}},
		}, "cursor": map[string]any{"next": nil}})
	}))
	defer server.Close()
	t.Setenv("OPENCODE_SERVER_URL", server.URL)
	listed, err := ListOpenCodeSessions(context.Background(), LaunchConfig{Provider: "opencode"}, "", "/workspace/a", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].ProviderHandleID != "root" {
		t.Fatalf("listed = %#v, want only root", listed)
	}
}

func TestOpenCodeV2SubagentsIncludeRecursiveDescendantsAndNativeStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/session":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]any{"id": "child", "parentID": "parent", "title": "Child", "directory": "/workspace", "outcome": "succeeded"},
				map[string]any{"id": "grandchild", "parentID": "child", "title": "Grandchild", "directory": "/workspace", "outcome": "succeeded"},
			}})
		case "/api/session/active":
			_, _ = w.Write([]byte(`{"data":{"child":{"type":"busy"}}}`))
		case "/api/session/child/message":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"info": map[string]any{"role": "assistant", "agent": "explore", "model": map[string]any{"id": "big-pickle"}, "tokens": map[string]any{"input": 1000, "output": 20}}, "parts": []any{map[string]any{"id": "p1", "messageID": "m1", "sessionID": "child", "type": "text", "text": "child answer", "time": map[string]any{"end": 1}}}}}})
		case "/api/session/grandchild/message":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	s := &OpenCodeSession{baseURL: server.URL, version: 2, httpClient: server.Client(), sessionID: "parent", cwd: "/workspace"}
	children := s.ListSubagents("agent")
	if len(children) != 2 {
		t.Fatalf("children = %#v, want direct child and grandchild", children)
	}
	byID := map[string]sdk.SubagentDescriptor{}
	for _, child := range children {
		byID[child.ID] = child
	}
	if byID["child"].Status != "running" || byID["grandchild"].Status != "completed" {
		t.Fatalf("native statuses = child:%q grandchild:%q", byID["child"].Status, byID["grandchild"].Status)
	}
	if byID["child"].Kind == nil || *byID["child"].Kind != "explore" || byID["child"].TotalTokens == nil || *byID["child"].TotalTokens != 1020 {
		t.Fatalf("child native facts = %#v", byID["child"])
	}
	timeline, err := s.SubagentTimeline("agent", "child")
	if err != nil || len(timeline) != 1 || timeline[0].Item.Text != "child answer" {
		t.Fatalf("child timeline = %#v, err=%v", timeline, err)
	}
	if byID["grandchild"].ParentSubagentID == nil || *byID["grandchild"].ParentSubagentID != "child" {
		t.Fatalf("grandchild parent = %#v", byID["grandchild"].ParentSubagentID)
	}
}
