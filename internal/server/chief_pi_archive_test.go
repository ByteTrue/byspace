package server

import (
	"context"
	"encoding/base64"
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
	"github.com/ByteTrue/byspace/internal/store"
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
	if reply.finish == "write_memory" {
		args, _ := json.Marshal(map[string]string{"path": "memory/MEMORY.md", "content": reply.text})
		reply.finish = "tool_calls"
		delete(delta, "content")
		delta["tool_calls"] = []any{map[string]any{"index": 0, "id": "publish", "type": "function", "function": map[string]string{"name": "write", "arguments": string(args)}}}
	} else if reply.finish == "tool_calls" {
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
	models := fmt.Sprintf(`{"providers":{"fixture":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"fixture","models":[{"id":"local","input":["text","image"],"contextWindow":128000,"maxTokens":32000}]}}}`, endpoint.URL)
	if err := os.WriteFile(filepath.Join(agent, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	// The opt-in fixture owns this Pi command; install it before isolating defaults.
	if _, err := store.New(dir).SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"pi": map[string]any{"enabled": true, "command": []any{"node", cli}}},
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: dir, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	_, err = srv.store.SaveDaemonConfigChecked(map[string]any{
		"chief": map[string]any{"sessionTtlMinutes": 1, "provider": "pi", "model": "fixture/local"},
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
	sendArchivePrompt(t, b, &chief.TelegramMessage{Content: q, SessionKey: "telegram:1"})
}

func sendArchivePrompt(t *testing.T, b *chiefBridge, msg *chief.TelegramMessage) {
	t.Helper()
	p := &archiveChat{done: make(chan struct{})}
	b.handleTelegramPrompt(p, msg)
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

// The first tool turn has two text messages but could end at sequence 4 (or
// higher with more stream frames). Neither value is a count of archived text.
func TestChiefPiArchiveLegacyPosition(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		seq                               int
		pending, beforeRestart, rewritten bool
	}{
		{"seq-4", 4, false, false, false},
		{"seq-6", 6, true, false, false},
		{"untouched", 6, false, true, false},
		{"rewritten", 6, false, true, true},
		{"pending", 6, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, m := newArchiveEndpoint(t)
			if err := os.WriteFile(filepath.Join(b.workspaceDir(), "report.txt"), []byte(strings.Repeat("NOISE", 8000)), 0600); err != nil {
				t.Fatal(err)
			}
			m.replies <- archiveReply{"", "tool_calls"}
			m.replies <- archiveReply{"Noted.", "stop"}
			m.replies <- archiveReply{"[ephemeral] Region A.", "stop"}
			sendArchiveMessage(t, b, "Region A. Read report.txt.")
			b.sweepIdleSessions(time.Now().Add(2 * time.Minute))
			if len(m.requests) != 3 {
				t.Fatalf("expected tool turn and first archive, got %d requests", len(m.requests))
			}
			for range 3 {
				<-m.requests
			}
			rec, err := b.activeAgentForSessionKey("telegram:1")
			if err != nil || rec == nil {
				t.Fatalf("missing session: %v", err)
			}
			ws := b.workspaceDir()
			entries, err := chief.ReadJournal(ws)
			if err != nil || len(entries) != 1 || entries[0].SessionKey != "telegram:1" {
				t.Fatalf("first checkpoint: %+v (%v)", entries, err)
			}
			legacy := fmt.Sprintf(`{"committed":{%q:%d}}`, rec.ID, tc.seq)
			if tc.pending {
				// The journal append succeeded but the final position write did not.
				legacy = fmt.Sprintf(`{"pending":{%q:{"position":6,"cursor":1}}}`, rec.ID)
			}
			pos := chief.ArchivePositionPath(ws)
			if err := os.WriteFile(pos, []byte(legacy), 0600); err != nil {
				t.Fatal(err)
			}
			const correction = "Correction: Region B."
			const latest = "Keep R-164."
			if tc.beforeRestart {
				m.replies <- archiveReply{"B received.", "stop"}
				sendArchiveMessage(t, b, correction)
				if len(m.requests) != 1 || !strings.Contains(<-m.requests, correction) {
					t.Fatal("missing correction before restart")
				}
			}
			if err := b.hostServer(t).Close(); err != nil {
				t.Fatal(err)
			}
			if tc.rewritten {
				other := fmt.Sprintf(`{"committed":{%q:6,"other":2}}`, rec.ID)
				if err := os.WriteFile(pos, []byte(other), 0600); err != nil {
					t.Fatal(err)
				}
			}
			srv, err := New(isolatedServerOptions(t, Options{HomeDir: os.Getenv("BYSPACE_HOME"), Version: "test"}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			b = srv.chief
			previous := "Region A."
			turns := []string{correction, latest}
			if tc.beforeRestart {
				turns = []string{latest, "Continue."}
			}
			for i, q := range turns {
				m.replies <- archiveReply{"OK", "stop"}
				m.replies <- archiveReply{q, "stop"}
				sendArchiveMessage(t, b, q)
				b.sweepIdleSessions(time.Now().Add(2 * time.Minute))
				if len(m.requests) != 2 {
					t.Fatalf("expected a turn and an archive for %q, got %d requests", q, len(m.requests))
				}
				replay, got := <-m.requests, <-m.requests
				if tc.beforeRestart {
					for _, s := range []string{correction, "B received."} {
						if !strings.Contains(replay, s) || strings.Count(got, s) != 1-i {
							t.Errorf("%q replay=%v archive count=%d on turn %d", s, strings.Contains(replay, s), strings.Count(got, s), i+1)
						}
					}
				}
				if strings.Count(got, q) != 1 || strings.Contains(got, previous) || strings.Contains(got, "NOISE") || strings.Contains(got, "Noted.") {
					t.Fatalf("wrong archive delta: ...%s", got[max(0, len(got)-180):])
				}
				previous = q
			}
		})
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
		region, err := chief.ContextRegion(b.workspaceDir())
		if err != nil || !strings.Contains(region, marker) {
			t.Fatalf("workspace context did not include %q after sweep: %v", marker, err)
		}
	}
	m.replies <- archiveReply{"", "tool_calls"}
	m.replies <- archiveReply{"Noted.", "stop"}
	const firstCheckpoint = "[ephemeral] Ship Atlas R-164. Blocker: legal signoff. Region A."
	const secondCheckpoint = "[correction] Region B."
	m.replies <- archiveReply{firstCheckpoint, "stop"}
	sendArchiveMessage(t, b, first)
	archive("wake-one")
	m.replies <- archiveReply{"Noted.", "stop"}
	assertDelivered := func() {
		t.Helper()
		rec, err := b.activeAgentForSessionKey("telegram:1")
		if err != nil || rec == nil {
			t.Fatalf("missing resumed Chief session: %v", err)
		}
		raw, err := os.ReadFile(nativeSessionHandle(*rec))
		if err != nil || !strings.Contains(string(raw), second) || strings.Contains(string(raw), "BySpace archived Chief checkpoint context.") || strings.Contains(string(raw), "BYSPACE_CHECKPOINT_REQUEST_TOKEN") {
			t.Fatalf("native session after resume: first=%t second=%t checkpoint=%t token=%t read=%v", strings.Contains(string(raw), first), strings.Contains(string(raw), second), strings.Contains(string(raw), "BySpace archived Chief checkpoint context."), strings.Contains(string(raw), "BYSPACE_CHECKPOINT_REQUEST_TOKEN"), err)
		}
		pending, _, err := chief.UndeliveredCheckpoints(b.workspaceDir(), rec.ID)
		if err != nil || len(pending) != 0 {
			t.Fatalf("pending checkpoints after provider reply: %v (%v)", pending, err)
		}
	}
	m.replies <- archiveReply{secondCheckpoint, "stop"}
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	image, err := base64.StdEncoding.DecodeString(png)
	if err != nil {
		t.Fatal(err)
	}
	sendArchivePrompt(t, b, &chief.TelegramMessage{Content: second, SessionKey: "telegram:1", Images: []chief.ImageAttachment{{MimeType: "image/png", Data: image}}})
	assertDelivered()
	archive("wake-two")
	m.replies <- archiveReply{"ok", "stop"}
	sendArchiveMessage(t, b, "Continue.")
	assertDelivered()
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
	assertCheckpoint := func(request, want string) {
		t.Helper()
		var messages []struct {
			Role    string
			Content json.RawMessage
		}
		if err := json.Unmarshal([]byte(request), &messages); err != nil {
			t.Fatal(err)
		}
		if len(messages) == 0 || messages[0].Role != "system" || !strings.Contains(string(messages[0].Content), want) ||
			strings.Count(request, "BySpace archived Chief checkpoint context.") != 1 || strings.Contains(request, "BYSPACE_CHECKPOINT_REQUEST_TOKEN") {
			t.Errorf("expected only the current checkpoint in the system prompt: %s", want)
		}
	}
	next := <-m.requests
	assertCheckpoint(next, firstCheckpoint)
	if !strings.Contains(next, "data:image/png;base64,"+png) {
		t.Error("first resumed request lost the original image")
	}
	if !strings.Contains(next, "wake-one") || !strings.Contains(next, first) || !strings.Contains(next, second) {
		t.Fatalf("first resume: workspace update=%t, original goal=%t, correction=%t", strings.Contains(next, "wake-one"), strings.Contains(next, first), strings.Contains(next, second))
	}
	if archive := <-m.requests; !strings.Contains(archive, second) || strings.Contains(archive, "Region A") || strings.Contains(archive, "NOISE") {
		t.Errorf("wrong second checkpoint input: ...%s", archive[max(0, len(archive)-200):])
	}
	replay := <-m.requests
	if !strings.Contains(replay, "wake-two") || strings.Contains(replay, "wake-one") {
		t.Fatal("second resume did not reload the workspace")
	}
	assertCheckpoint(replay, secondCheckpoint)
	if strings.Count(replay, "Region A") != 1 || strings.Count(replay, "Region B") != 2 ||
		!strings.Contains(replay, first) || strings.Index(replay, second) <= strings.Index(replay, first) ||
		strings.Index(replay, "Continue.") <= strings.Index(replay, second) {
		t.Error("expected the original goal, the correction and then the continuation in native replay")
	}
	entries, err := chief.ReadJournal(b.workspaceDir())
	if err != nil || len(entries) != 2 || entries[1].Content != "[correction] Region B." {
		t.Fatalf("journal: %v %v", entries, err)
	}
}

func TestChiefPiCheckpointDoesNotRewriteExtensionCommand(t *testing.T) {
	b, endpoint := newArchiveEndpoint(t)
	rec, err := b.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chief.AppendCheckpoint(b.workspaceDir(), rec.ID, "keep this for the next model request", time.Unix(123, 0)); err != nil {
		t.Fatal(err)
	}
	mp, err := b.hostServer(t).startOrGetAgent(*rec)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"text": "argument survives", "requestId": "command-proof", "customType": "checkpoint-command-proof", "display": true})
	if err != nil {
		t.Fatal(err)
	}
	prompt := "/byspace_notify " + base64.RawURLEncoding.EncodeToString(payload)
	commands, err := mp.session.GetCommands(t.Context())
	if err != nil || !piPromptIsProviderCommand(prompt, commands) {
		t.Fatalf("Pi command lookup: %v, %v", commands, err)
	}
	if err := b.hostServer(t).promptSession(t.Context(), mp, prompt, nil, ""); err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := mp.session.WaitForFinish(waitCtx); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, row := range mp.session.Timeline() {
		if row.Item.Type == "tool_call" && row.Item.Name == "checkpoint-command-proof" && strings.Contains(fmt.Sprint(row.Item.Detail), "argument survives") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Pi extension command did not receive its original payload: %+v", mp.session.Timeline())
	}
	if len(endpoint.requests) != 0 {
		t.Fatal("an extension command unexpectedly started a model request")
	}
	pending, _, err := chief.UndeliveredCheckpoints(b.workspaceDir(), rec.ID)
	if err != nil || len(pending) != 1 || pending[0].Content != "keep this for the next model request" {
		t.Fatalf("extension command consumed checkpoint: %v (%v)", pending, err)
	}
}
