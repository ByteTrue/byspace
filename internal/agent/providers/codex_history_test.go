package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

func TestCodexLoadNativeHistoryUsesLegacyThreadItems(t *testing.T) {
	reader, writer := io.Pipe()
	s := &CodexSession{stdin: writer, pending: map[int64]chan map[string]any{}, threadID: "thread-1", activeTextIdx: -1, activeThinkIdx: -1, eventSubscribers: map[int]func(map[string]any){}}
	s.frames = sdk.NewStreamFrames(func() {})
	defer s.frames.Stop()
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			var request map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &request)
			if request["method"] != "thread/read" {
				t.Errorf("method = %v", request["method"])
				continue
			}
			id := int64(request["id"].(float64))
			s.mu.Lock()
			ch := s.pending[id]
			delete(s.pending, id)
			s.mu.Unlock()
			ch <- map[string]any{"result": map[string]any{"thread": map[string]any{"turns": []any{map[string]any{"id": "turn-native-1", "items": []any{
				map[string]any{"id": "user-1", "type": "userMessage", "text": "First"},
				map[string]any{"id": "agent-1", "type": "agentMessage", "text": "Answer"},
			}}}}}}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.LoadNativeHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if len(s.timeline) != 2 || s.timeline[0].Item.Type != "user_message" || s.timeline[0].Item.Text != "First" || s.timeline[1].Item.Text != "Answer" {
		t.Fatalf("timeline = %#v", s.timeline)
	}
	if len(s.turnIDs) != 1 || s.turnIDs[0] != "turn-native-1" {
		t.Fatalf("native turn IDs = %#v", s.turnIDs)
	}
}

func TestCodexSubagentTimelineReadsNativeChildWhenUserNotificationIsMissing(t *testing.T) {
	reader, writer := io.Pipe()
	s := &CodexSession{
		stdin: writer, pending: map[int64]chan map[string]any{}, threadID: "parent",
		subagents:         map[string]sdk.SubagentDescriptor{"child": {ID: "child", Provider: "codex"}},
		subagentTimelines: map[string][]sdk.TimelineEntry{}, eventSubscribers: map[int]func(map[string]any){},
	}
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			var request map[string]any
			_ = json.Unmarshal(scanner.Bytes(), &request)
			id := int64(request["id"].(float64))
			params, _ := request["params"].(map[string]any)
			if request["method"] != "thread/read" || params["threadId"] != "child" {
				t.Errorf("request = %#v", request)
				continue
			}
			s.mu.Lock()
			ch := s.pending[id]
			delete(s.pending, id)
			s.mu.Unlock()
			ch <- map[string]any{"result": map[string]any{"thread": map[string]any{"turns": []any{map[string]any{"items": []any{
				map[string]any{"id": "user-1", "type": "UserMessage", "text": "Child prompt"},
				map[string]any{"id": "agent-1", "type": "AgentMessage", "text": "Child answer"},
			}}}}}}
		}
	}()
	entries, err := s.SubagentTimeline("parent", "child")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Item.Type != "user_message" || entries[0].Item.Text != "Child prompt" || entries[1].Item.Text != "Child answer" {
		t.Fatalf("entries = %#v", entries)
	}
}

func TestCodexListSessionsHelperProcess(t *testing.T) {
	if os.Getenv("BYSPACE_CODEX_LIST_HELPER") != "1" {
		t.Skip("helper process")
	}
	cwd := os.Getenv("BYSPACE_CODEX_LIST_CWD")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req map[string]any
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			continue
		}
		id, _ := req["id"].(float64)
		method, _ := req["method"].(string)
		switch method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%d,"result":{"userAgent":"codex-test"}}`+"\n", int64(id))
		case "thread/list":
			data := []any{
				map[string]any{"id": "th_root", "cwd": cwd, "preview": "Root codex prompt", "source": "cli", "updatedAt": 1700000003},
				map[string]any{"id": "th_sub_str", "cwd": cwd, "preview": "String subagent source", "source": "subagent", "updatedAt": 1700000002},
				map[string]any{"id": "th_sub_obj", "cwd": cwd, "preview": "Nested subagent source", "source": map[string]any{"subagent": map[string]any{"thread_spawn": map[string]any{"parent_thread_id": "th_root"}}}, "updatedAt": 1700000001},
				map[string]any{"id": "th_sub_parent", "cwd": cwd, "preview": "Parent thread id child", "parentThreadId": "th_root", "updatedAt": 1700000000},
			}
			if os.Getenv("BYSPACE_CODEX_LIST_MISSING_CWD_ONLY") == "1" {
				data = []any{map[string]any{"id": "th_missing_cwd", "preview": "Missing cwd", "source": "cli", "updatedAt": 1700000004}}
			}
			resp := map[string]any{
				"jsonrpc": "2.0",
				"id":      int64(id),
				"result": map[string]any{
					"data": data,
				},
			}
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		}
	}
}

func TestListCodexSessionsMissingCwdFallbackAndScopedFilter(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(tmp, "fake-codex")
	body := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestCodexListSessionsHelperProcess$\n", exe)
	if runtime.GOOS == "windows" {
		wrapper = filepath.Join(tmp, "fake-codex.cmd")
		body = fmt.Sprintf("@\"%s\" -test.run=^TestCodexListSessionsHelperProcess$\r\n", exe)
	}
	if err := os.WriteFile(wrapper, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"BYSPACE_CODEX_LIST_HELPER=1",
		"BYSPACE_CODEX_LIST_MISSING_CWD_ONLY=1",
	)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	scoped, err := ListCodexSessions(ctx, LaunchConfig{Provider: "codex", CommandOverride: wrapper, Cwd: workDir, Env: env}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(scoped) != 0 {
		t.Fatalf("scoped listing admitted a row without cwd: %+v", scoped)
	}
	wide, err := ListCodexSessions(ctx, LaunchConfig{Provider: "codex", CommandOverride: wrapper, Env: env}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(wide) != 1 || wide[0].ProviderHandleID != "th_missing_cwd" || strings.TrimSpace(wide[0].Cwd) == "" {
		t.Fatalf("host-wide listing did not provide a nonempty fallback cwd: %+v", wide)
	}
	if hostCwd, err := os.Getwd(); err == nil && wide[0].Cwd != hostCwd {
		t.Fatalf("fallback cwd = %q, want process cwd %q", wide[0].Cwd, hostCwd)
	}
}

func TestListCodexSessionsExcludesSubagentThreads(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(tmp, "fake-codex")
	body := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestCodexListSessionsHelperProcess$\n", exe)
	if runtime.GOOS == "windows" {
		wrapper = filepath.Join(tmp, "fake-codex.cmd")
		body = fmt.Sprintf("@\"%s\" -test.run=^TestCodexListSessionsHelperProcess$\r\n", exe)
	}
	if err := os.WriteFile(wrapper, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(),
		"BYSPACE_CODEX_LIST_HELPER=1",
		"BYSPACE_CODEX_LIST_CWD="+workDir,
	)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sessions, err := ListCodexSessions(ctx, LaunchConfig{Provider: "codex", CommandOverride: wrapper, Cwd: workDir, Env: env}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || sessions[0].ProviderHandleID != "th_root" {
		t.Fatalf("got %d sessions, want only th_root: %+v", len(sessions), sessions)
	}
}
