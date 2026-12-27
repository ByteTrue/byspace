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
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/chief"
)

func TestChiefPiJournalDecisionsSurviveDreamAndRestore(t *testing.T) {
	b, m := newArchiveEndpoint(t)
	ws := b.workspaceDir()
	const edited = "Egret exhibition: review every Friday."
	const updated = edited + "\nVenue: east hall."
	const original = "[decision] Egret exhibition on Fridays. Initial choice 09:00."
	const change = "[exception] This week only: use 11:00."
	writeRepoFile(t, ws, "memory/MEMORY.md", edited)
	for _, turn := range []struct{ user, reply, checkpoint string }{
		{"白鹭展例行周五，在东厅。我先选第一个。", "09:00 或 11:00，先按 09:00。", original},
		{"这次照第二个办，下次照旧。", "本次 11:00。", change},
	} {
		m.replies <- archiveReply{turn.reply, "stop"}
		m.replies <- archiveReply{turn.checkpoint, "stop"}
		sendArchiveMessage(t, b, turn.user)
		b.sweepIdleSessions(time.Now().Add(2 * time.Minute))
	}
	m.replies <- archiveReply{updated, "write_memory"}
	m.replies <- archiveReply{"Done.", "stop"}
	for range 2 {
		if _, err := b.dream.Run(true); err != nil {
			t.Fatal(err)
		}
	}
	if got := readChiefContextRegion(t, ws); strings.Count(got, edited) != 1 || !strings.Contains(got, "Venue: east hall.") || strings.Contains(got, change) {
		t.Fatal("Dream lost the standing rule or promoted the one-off change")
	}
	commits, err := chief.ListDreamCommits(ws, 2)
	if err != nil || len(commits) != 1 {
		t.Fatalf("Dream history: %v, %v", commits, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "memory", "daily")); !os.IsNotExist(err) {
		t.Fatalf("unexpected Daily after archive and Dream: %v", err)
	}
	if jobs := b.cronStore.List(); len(jobs) != 0 {
		t.Fatalf("a decision became a scheduled reminder: %+v", jobs)
	}
	if err := b.hostServer(t).Close(); err != nil {
		t.Fatal(err)
	}
	// Undo must preserve work recorded since Dream, including pending mail.
	const skill = ".agents/skills/egret/SKILL.md"
	const instructions = "---\nname: egret\ndescription: Review the exhibition\n---\nInspect the lighting.\n"
	writeRepoFile(t, ws, skill, instructions)
	job := &chief.CronJob{Prompt: "Check the venue.", CronExpr: "0 9 * * 5", SessionKey: "telegram:1"}
	if err := b.cronStore.Add(job); err != nil {
		t.Fatal(err)
	}
	mail := inboxEvent{ChiefID: "main", AgentID: "worker", Kind: "message", MessageID: "venue"}
	if added, err := b.hostServer(t).store.ReceiveChiefInbox(mail, ""); err != nil || !added {
		t.Fatalf("save inbox item: %v, %v", added, err)
	}
	if _, err := chief.RevertDreamCommit(ws, commits[0].SHA); err != nil {
		t.Fatal(err)
	}
	if items, err := b.hostServer(t).store.ListChiefInbox(nil); err != nil || len(items) != 1 || items[0].MessageID != mail.MessageID || items[0].State != "pending" {
		t.Fatalf("inbox after restore: %+v, %v", items, err)
	}
	openChiefWorkspace(t, b.hostServer(t).homeDir)
	if got := readChiefFile(t, ws, skill); got != instructions {
		t.Fatalf("workspace skill after restore: %q", got)
	}
	crons, err := chief.NewCronStore(ws)
	if err != nil {
		t.Fatal(err)
	}
	if jobs := crons.List(); len(jobs) != 1 || jobs[0].ID != job.ID || jobs[0].Prompt != job.Prompt || jobs[0].SessionKey != job.SessionKey {
		t.Fatalf("reminders after restore: %+v", jobs)
	}
	if cursor, err := chief.ReadDreamCursor(ws); err != nil || cursor != 2 {
		t.Fatalf("Dream progress after restore: %d, %v", cursor, err)
	}
	if got := readChiefContextRegion(t, ws); strings.Count(got, edited) != 1 || strings.Contains(got, "Venue: east hall.") || strings.Contains(got, change) {
		t.Fatal("reopening did not load the restored standing rule")
	}
	if got := readChiefFile(t, ws, "memory/MEMORY.md"); got != edited {
		t.Fatalf("restore lost the user's pre-Dream edit: %q", got)
	}
	entries, err := chief.ReadJournal(ws)
	if err != nil || len(entries) != 2 || entries[0].Content != original || entries[1].Content != change {
		t.Fatalf("checkpoints: %v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(ws, "memory", "daily")); !os.IsNotExist(err) {
		t.Fatalf("unexpected Daily after restore and restart: %v", err)
	}
}

func TestChiefDreamPiResumesIdleMain(t *testing.T) {
	b, m := newArchiveEndpoint(t)
	const goal = "Prepare Orion proofs. Wait for approval."
	const memory = "Orion proofs: use jade. [dream-162]"
	const next = "Resume the unfinished work now."
	m.replies <- archiveReply{"OK", "stop"}
	sendArchiveMessage(t, b, goal)
	// Pi persists the native handle asynchronously at turn end.
	var agentID, handle string
	waitForCondition(t, 10*time.Second, func() bool {
		before := b.findExistingMainAgent()
		if before == nil {
			return false
		}
		agentID, handle = before.ID, nativeSessionHandle(*before)
		return handle != ""
	}, "missing native main session")
	if _, err := chief.AppendCheckpoint(b.workspaceDir(), "telegram:1", "Use jade for Orion.", time.Now()); err != nil {
		t.Fatal(err)
	}
	m.replies <- archiveReply{memory, "write_memory"}
	m.replies <- archiveReply{"Published.", "stop"}
	m.replies <- archiveReply{"(nothing)", "stop"} // checkpoint before safe collection
	var reply string
	b.hostServer(t).handleChiefTrigger(context.Background(), &recordingSink{onText: func(text string) { reply = text }}, json.RawMessage(`{"type":"chief.trigger.request","requestId":"dream","action":"dream","wait":true}`))
	if !strings.Contains(reply, `"accepted":true`) || !strings.Contains(readChiefContextRegion(t, b.workspaceDir()), memory) {
		t.Fatalf("Dream did not publish the memory: %s", reply)
	}

	m.replies <- archiveReply{"OK", "stop"}
	sendArchiveMessage(t, b, next)
	after, err := b.activeAgentForSessionKey("telegram:1")
	if err != nil || after == nil || after.ID != agentID || nativeSessionHandle(*after) != handle {
		t.Fatalf("Dream replaced the native main session: %v", err)
	}
	for len(m.requests) > 0 {
		raw := <-m.requests
		if !strings.Contains(raw, next) {
			continue
		}
		var messages []struct {
			Role    string
			Content json.RawMessage
		}
		if err := json.Unmarshal([]byte(raw), &messages); err != nil {
			t.Fatal(err)
		}
		last := messages[len(messages)-1]
		var parts []struct{ Text string }
		if last.Role != "user" || json.Unmarshal(last.Content, &parts) != nil || len(parts) != 1 || parts[0].Text != next || !strings.Contains(raw, goal) {
			t.Fatal("lost the goal or altered the user's continuation")
		}
		if messages[0].Role != "system" || !strings.Contains(string(messages[0].Content), memory) || strings.Count(raw, memory) != 1 {
			t.Fatal("first turn after Dream must receive the published memory once in system instructions")
		}
		return
	}
	t.Fatal("missing continuation request")
}

func TestChiefDreamPiRetriesTruncatedRange(t *testing.T) {
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to Pi's cli.js")
	}
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "")
	srv := newTestServer(t, t.TempDir())
	ws := srv.chief.workspaceDir()
	const initial = "Launch day: Monday"
	const corrected = "Launch day: Friday"
	const late = "Venue: Seattle"
	var attempts atomic.Int32
	var reopened atomic.Bool
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content    json.RawMessage
				ToolCallID string `json:"tool_call_id"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Errorf("model request: %v", err)
			http.Error(w, "invalid", 400)
			return
		}
		msg := req.Messages[len(req.Messages)-1]
		last := string(msg.Content)
		w.Header().Set("Content-Type", "text/event-stream")
		finish := "stop"
		delta := map[string]any{"role": "assistant", "content": "Done"}
		tool := func(id, name string, args map[string]any) {
			data, _ := json.Marshal(args)
			finish = "tool_calls"
			call := map[string]any{
				"index": 0, "type": "function", "id": id,
				"function": map[string]any{"name": name, "arguments": string(data)},
			}
			delta = map[string]any{"role": "assistant", "tool_calls": []any{call}}
		}
		write := func(id, path, content string) { tool(id, "write", map[string]any{"path": path, "content": content}) }
		switch {
		case strings.Contains(last, "Read lines 1-2"):
			if attempts.Add(1) == 2 {
				if _, err := chief.AppendCheckpoint(ws, "main", late, time.Now()); err != nil {
					t.Error(err)
				}
			}
			tool("first", "read", map[string]any{"path": "memory/history.jsonl", "offset": 1, "limit": 2})
		case strings.Contains(last, "Read lines 3-3"):
			tool("next", "read", map[string]any{"path": "memory/history.jsonl", "offset": 3, "limit": 1})
		case msg.ToolCallID == "first":
			if !strings.Contains(last, initial) || !strings.Contains(last, "Correction: "+corrected) || strings.Contains(last, late) {
				t.Errorf("wrong first range: %s", last)
			}
			if attempts.Load() == 1 {
				finish = "length"
				delta["content"] = ""
			} else {
				write("memory", "memory/MEMORY.md", corrected)
			}
		case msg.ToolCallID == "memory":
			write("index", "memory/wiki/index.md", "[Launch](launch.md)")
		case msg.ToolCallID == "index":
			write("page", "memory/wiki/launch.md", corrected)
		case msg.ToolCallID == "next":
			if !strings.Contains(last, late) || strings.Contains(last, initial) {
				t.Errorf("wrong next range: %s", last)
			}
			write("venue", "memory/MEMORY.md", corrected+"\n"+late)
		case strings.Contains(last, "Check launch"):
			reopened.Store(true)
			system := string(req.Messages[0].Content)
			if !strings.Contains(system, corrected) || !strings.Contains(system, late) || strings.Contains(system, initial) {
				t.Error("reopened Pi session did not receive corrected memory")
			}
		case msg.ToolCallID == "venue", msg.ToolCallID == "page":
		default:
			t.Errorf("unexpected model input: %.160s", last)
		}
		data, _ := json.Marshal(delta)
		fmt.Fprintf(w, "data: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":%q}]}\n\ndata: [DONE]\n\n", data, finish)
	}))
	defer model.Close()
	models := fmt.Sprintf(`{"providers":{"fixture":{"api":"openai-completions","baseUrl":%q,"apiKey":"local-only","models":[{"id":"dream","name":"Dream"}]}}}`, model.URL+"/v1")
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}

	_, err := srv.store.SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"dream-pi": map[string]any{"extends": "pi", "command": []any{"node", cli}}},
		"chief":     map[string]any{"provider": "dream-pi", "model": "fixture/dream"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, fact := range []string{initial, "Correction: " + corrected} {
		if _, err := chief.AppendCheckpoint(ws, "main", fact, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	run := func(want int, accepted bool) {
		t.Helper()
		var reply string
		srv.handleChiefTrigger(context.Background(), &recordingSink{onText: func(text string) { reply = text }}, json.RawMessage(`{"type":"chief.trigger.request","requestId":"dream","action":"dream","wait":true}`))
		cursor, err := chief.ReadDreamCursor(ws)
		if err != nil || cursor != want || !strings.Contains(reply, fmt.Sprintf(`"accepted":%t`, accepted)) {
			t.Fatalf("want cursor %d, got %d err=%v reply=%s", want, cursor, err, reply)
		}
	}
	run(0, false)
	run(2, true)
	check := func(path, want string) {
		t.Helper()
		content, err := os.ReadFile(filepath.Join(ws, path))
		if err != nil || strings.TrimSpace(string(content)) != want {
			t.Fatalf("%s = %q, %v", path, content, err)
		}
	}
	check("memory/MEMORY.md", corrected)
	check("memory/wiki/index.md", "[Launch](launch.md)")
	check("memory/wiki/launch.md", corrected)
	run(3, true)
	check("memory/MEMORY.md", corrected+"\n"+late)
	commits, err := chief.ListDreamCommits(ws, 5)
	if err != nil || len(commits) != 2 {
		t.Fatalf("Dream commits: %+v, %v", commits, err)
	}
	// Dream is ephemeral. A new persistent Pi session must see the published memory.
	session, err := pi.StartSession(pi.LaunchOptions{Command: "node", Args: []string{cli}, Cwd: ws, Model: "fixture/dream", Session: filepath.Join(dir, "session.jsonl")})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := session.Prompt(ctx, "Check launch", nil); err != nil {
		t.Fatal(err)
	}
	if err := session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	if !reopened.Load() {
		t.Fatal("missing request from persistent Pi session")
	}
}
