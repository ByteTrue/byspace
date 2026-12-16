package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
)

type archiveReply struct{ text, finish string }

type archiveEndpoint struct {
	requests chan string
	replies  chan archiveReply
}

func (m *archiveEndpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct{ Messages json.RawMessage }
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	m.requests <- string(body.Messages)
	var reply archiveReply
	select {
	case reply = <-m.replies:
	case <-r.Context().Done():
		return
	default:
		reply = archiveReply{"unexpected", "stop"}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	delta := map[string]any{"role": "assistant", "content": reply.text}
	if reply.finish == "tool_calls" {
		delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "call_164", "type": "function", "function": map[string]string{"name": "read", "arguments": `{"path":"report.txt"}`}}}
	}
	raw, _ := json.Marshal(delta)
	fmt.Fprintf(w, `data: {"id":"fixture","model":"local","object":"chat.completion.chunk","choices":[{"index":0,"delta":%s,"finish_reason":%q}]}`+"\n\ndata: [DONE]\n\n", raw, reply.finish)
}

// Set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js. All settings and native sessions are disposable.
func newArchiveEndpoint(t *testing.T) (*chiefBridge, *archiveEndpoint) {
	t.Helper()
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to exercise Pi RPC")
	}
	m := &archiveEndpoint{make(chan string, 16), make(chan archiveReply, 16)}
	endpoint := httptest.NewServer(m)
	t.Cleanup(endpoint.Close)
	dir := t.TempDir()
	agent := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "BYSPACE_HOME"} {
		t.Setenv(k, dir)
	}
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "0")
	t.Setenv("PI_COMMAND", "")
	t.Setenv("NO_PROXY", "127.0.0.1")
	models := fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"fixture","models":[{"id":"local","contextWindow":128000,"maxTokens":32000}]}}}`, endpoint.URL)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	srv, err := New(Options{HomeDir: dir, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	_, err = srv.store.SaveDaemonConfigChecked(map[string]any{
		"chief":     map[string]any{"sessionTtlMinutes": 1, "provider": "pi", "model": "fixture/local"},
		"providers": map[string]any{"pi": map[string]any{"command": []any{"node", cli}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv.chief, m
}

type archiveChat struct {
	fakeChiefCommandPlatform
	done chan struct{}
}

func (p *archiveChat) StartTyping(context.Context, chief.TelegramReplyContext) func() {
	return func() { close(p.done) }
}

func sendArchiveMessage(t *testing.T, b *chiefBridge, q string) {
	t.Helper()
	p := &archiveChat{done: make(chan struct{})}
	b.handleTelegramPrompt(p, &chief.TelegramMessage{Content: q, SessionKey: "telegram:1"})
	if reply := p.lastReply(); reply != "" {
		t.Fatal(reply)
	}
	select {
	case <-p.done:
	case <-time.After(30 * time.Second):
		t.Fatal("no turn end")
	}
}

func TestChiefPiArchiveInterrupted(t *testing.T) {
	b, m := newArchiveEndpoint(t)
	const q = "Ship Atlas R-164. Blocker: legal signoff. Region A. Read report.txt."
	const checkpoint = "[ephemeral] Ship Atlas R-164. Blocker: legal signoff. Region A."
	m.replies <- archiveReply{"Noted.", "stop"}
	sendArchiveMessage(t, b, q)
	m.replies <- archiveReply{"[ephemeral] Ship Atlas R-", "length"}
	now := time.Now().Add(2 * time.Minute)
	b.sweepIdleSessions(now)
	if got, err := chief.ReadJournal(b.workspaceDir()); err != nil || len(got) != 0 {
		t.Fatalf("incomplete checkpoint was committed: %d entries (%v)", len(got), err)
	}
	m.replies <- archiveReply{strings.Repeat("x", 64001), "stop"}
	now = now.Add(2 * time.Minute)
	b.sweepIdleSessions(now)
	if got, err := chief.ReadJournal(b.workspaceDir()); err != nil || len(got) != 0 {
		t.Fatalf("oversized checkpoint was committed: %d entries (%v)", len(got), err)
	}
	m.replies <- archiveReply{checkpoint, "stop"}
	done := make(chan struct{})
	go func() { defer close(done); b.sweepIdleSessions(now.Add(2 * time.Minute)) }()
	b.sweepIdleSessions(now.Add(2 * time.Minute))
	<-done
	got, err := chief.ReadJournal(b.workspaceDir())
	if err != nil || len(got) != 1 || got[0].Content != checkpoint {
		t.Fatalf("retry journal: %v %v", got, err)
	}
	if len(m.requests) != 4 {
		t.Fatalf("expected original turn, two failed archives, retry; got %d requests", len(m.requests))
	}
	<-m.requests
	for range 3 {
		if !strings.Contains(<-m.requests, q) {
			t.Fatal("pending message lost on retry")
		}
	}
}

func TestChiefPiArchiveContinuity(t *testing.T) {
	b, m := newArchiveEndpoint(t)
	const first = "Ship Atlas R-164. Blocker: legal signoff. Region A. Read report.txt."
	const second = "Correction: replace the region with Region B."
	if err := os.WriteFile(filepath.Join(b.workspaceDir(), "report.txt"), []byte(strings.Repeat("NOISE", 8000)), 0600); err != nil {
		t.Fatal(err)
	}
	// A different workspace marker on each wake distinguishes native resume from
	// simply continuing in a runtime that never closed.
	archive := func(marker string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(b.workspaceDir(), "USER.md"), []byte(marker), 0600); err != nil {
			t.Fatal(err)
		}
		b.sweepIdleSessions(time.Now().Add(2 * time.Minute))
	}
	m.replies <- archiveReply{"", "tool_calls"}
	m.replies <- archiveReply{"Noted.", "stop"}
	m.replies <- archiveReply{"[ephemeral] Ship Atlas R-164. Blocker: legal signoff. Region A.", "stop"}
	sendArchiveMessage(t, b, first)
	archive("wake-one")
	m.replies <- archiveReply{"Noted.", "stop"}
	m.replies <- archiveReply{"[correction] Region B.", "stop"}
	sendArchiveMessage(t, b, second)
	archive("wake-two")
	m.replies <- archiveReply{"ok", "stop"}
	sendArchiveMessage(t, b, "Continue.")
	if len(m.requests) != 6 {
		t.Fatalf("got %d requests, want two chat turns, one tool result, two archives and a continuation", len(m.requests))
	}
	<-m.requests
	if tools := <-m.requests; strings.Count(tools, "NOISE") != 8000 {
		t.Fatal("Pi did not read the full report")
	}
	if archive := <-m.requests; !strings.Contains(archive, first) || strings.Contains(archive, "NOISE") {
		t.Fatal("first checkpoint must cover the goal without the tool body")
	}
	if next := <-m.requests; !strings.Contains(next, "wake-one") || !strings.Contains(next, first) || !strings.Contains(next, second) {
		t.Fatal("first resume lost the workspace update, goal or correction")
	}
	if archive := <-m.requests; !strings.Contains(archive, second) || strings.Contains(archive, "Region A") || strings.Contains(archive, "NOISE") {
		t.Errorf("wrong second checkpoint input: ...%s", archive[max(0, len(archive)-200):])
	}
	replay := <-m.requests
	if !strings.Contains(replay, "wake-two") || strings.Contains(replay, "wake-one") {
		t.Fatal("second resume did not reload the workspace")
	}
	if strings.Count(replay, "Region A") != 1 || strings.Count(replay, "Region B") != 1 ||
		!strings.Contains(replay, first) || strings.Index(replay, second) <= strings.Index(replay, first) ||
		strings.Index(replay, "Continue.") <= strings.Index(replay, second) {
		t.Error("expected the original goal, the correction and then the continuation in native replay")
	}
	entries, err := chief.ReadJournal(b.workspaceDir())
	if err != nil || len(entries) != 2 || entries[1].Content != "[correction] Region B." {
		t.Fatalf("journal: %v %v", entries, err)
	}
}
