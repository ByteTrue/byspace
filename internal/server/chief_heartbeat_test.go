package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

// Run the actual Pi RPC client against a loopback chat-completions model. The
// provider account and durable session tree both live under the test directory.
func newHeartbeatPi(t *testing.T, respond func(history, last string) string) *Server {
	t.Helper()
	return newHeartbeatPiWithFinish(t, func(history, last string) (string, string) { return respond(history, last), "stop" })
}

func newHeartbeatPiWithFinish(t *testing.T, respond func(history, last string) (string, string)) *Server {
	t.Helper()
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js")
	}
	dir := t.TempDir()
	t.Setenv("USERPROFILE", dir)
	t.Setenv("HOME", dir)
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "")
	t.Setenv("BYSPACE_HOME", filepath.Join(dir, "home"))
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			t.Errorf("model input: %v", err)
			http.Error(w, "bad request", 400)
			return
		}
		var history []string
		for _, m := range req.Messages {
			if m.Role != "system" && m.Role != "developer" {
				history = append(history, string(m.Content))
			}
		}
		reply, finish := respond(strings.Join(history, "\n"), string(req.Messages[len(req.Messages)-1].Content))
		if reply == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"deployment unavailable","type":"invalid_request_error"}}`)
			return
		}
		body, _ := json.Marshal(reply)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, `data: {"id":"test","object":"chat.completion.chunk","model":"local","choices":[{"index":0,"delta":{"role":"assistant","content":%s},"finish_reason":%q}]}

data: [DONE]

`, body, finish)
	}))
	t.Cleanup(model.Close)
	models := fmt.Sprintf(`{"providers":{"loopback":{"baseUrl":"%s/v1","api":"openai-completions","apiKey":"local-only","models":[{"id":"local","name":"local"}]}}}`, model.URL)
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	_, err := store.New(home).SaveDaemonConfigChecked(map[string]any{
		"providers": map[string]any{"pi": map[string]any{"command": []string{"node", cli, "--no-extensions"}}},
		"chief":     map[string]any{"provider": "pi", "model": "loopback/local"},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", PiCommand: "node"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := os.WriteFile(filepath.Join(srv.chief.workspaceDir(), "HEARTBEAT.md"), []byte("## Active Tasks\n- Check deployment"), 0600); err != nil {
		t.Fatal(err)
	}
	return srv
}

type chiefDelivery struct {
	*chief.TelegramPlatform
	replies chan string
}

func (d *chiefDelivery) Reply(_ context.Context, rc chief.TelegramReplyContext, text string) error {
	d.replies <- fmt.Sprintf("%d/%d: %s", rc.ChatID, rc.ThreadID, text)
	return nil
}

func observeChiefDelivery(t *testing.T, srv *Server) <-chan string {
	t.Helper()
	b := srv.chief
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cfg.Telegram.Enabled = true
	b.cfg.Telegram.DefaultSessionKey = "telegram:10"
	d := &chiefDelivery{TelegramPlatform: b.telegram.(*chief.TelegramPlatform), replies: make(chan string, 8)}
	b.telegram = d
	return d.replies
}

func TestChiefCronPiDelivery(t *testing.T) {
	srv := newHeartbeatPi(t, func(_, last string) string {
		if strings.Contains(last, "literal") {
			return "HEARTBEAT_OK"
		}
		return "Deployment unchanged."
	})
	delivers := observeChiefDelivery(t, srv)
	const key = "telegram:42:topic:7"
	if _, err := srv.chief.createSideAgent(key, "Deployment"); err != nil {
		t.Fatal(err)
	}
	for _, job := range []chief.CronJob{{SessionKey: key, Prompt: "Check deployment"}, {SessionKey: key, Prompt: "Check deployment", Mute: true}, {SessionKey: key, Prompt: "Check deployment"}, {SessionKey: key, Prompt: "literal"}} {
		if err := srv.chief.runCronJob(&job); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"42/7: Deployment unchanged.", "42/7: Deployment unchanged.", "42/7: HEARTBEAT_OK"} {
		select {
		case got := <-delivers:
			if got != want {
				t.Errorf("got %q want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing %q", want)
		}
	}
}

func TestChiefHeartbeatPiTruncation(t *testing.T) {
	type run struct{ check, evaluation string }
	var stage atomic.Int32
	runs := []run{{"stop", "length"}, {"length", "stop"}, {"length", "length"}, {"stop", "stop"}}
	var checks, evaluations atomic.Int32
	srv := newHeartbeatPiWithFinish(t, func(_, last string) (string, string) {
		i := stage.Load()
		if strings.Contains(last, "Response:") {
			evaluations.Add(1)
			return "NOTIFY", runs[i].evaluation
		}
		checks.Add(1)
		return fmt.Sprintf("result-%d", i), runs[i].check
	})
	replies := observeChiefDelivery(t, srv)
	var want []string
	for i, run := range runs {
		stage.Store(int32(i))
		err := srv.chief.heartbeat.Trigger()
		switch {
		case run.check == "length":
			if err == nil || !strings.Contains(err.Error(), "length") || strings.Contains(err.Error(), "result-") {
				t.Errorf("run %d: expected truncation error without partial output, got %v", i, err)
			} else {
				want = append(want, "❌ Error: "+err.Error())
			}
		case run.evaluation == "length":
			if err == nil || !strings.Contains(err.Error(), "length") {
				t.Errorf("run %d: missing evaluation error: %v", i, err)
			}
		case err != nil:
			t.Errorf("run %d: %v", i, err)
		case run.evaluation == "stop":
			want = append(want, "result-3")
		}
		var got []string
		for len(replies) > 0 {
			got = append(got, <-replies)
		}
		if run.check == "stop" && run.evaluation == "length" {
			if len(got) != 0 {
				t.Errorf("truncated decision delivered %q", got)
			}
		} else if len(got) != 1 || len(want) == 0 || got[0] != "10/0: "+want[len(want)-1] {
			t.Errorf("run %d: deliveries = %q", i, got)
		}
	}
	if checks.Load() != 4 || evaluations.Load() != 2 {
		t.Errorf("checks = %d evaluations = %d, want 4 and 2", checks.Load(), evaluations.Load())
	}
	checkHeartbeatHistory(t, srv, want...)
}

func TestChiefHeartbeatPiExecutionFailure(t *testing.T) {
	srv := newHeartbeatPi(t, func(_, _ string) string { return "" })
	replies := observeChiefDelivery(t, srv)
	err := srv.chief.heartbeat.Trigger()
	if err == nil || !strings.Contains(err.Error(), "deployment unavailable") {
		t.Fatalf("execution failure = %v", err)
	}
	select {
	case reply := <-replies:
		if !strings.Contains(reply, "deployment unavailable") {
			t.Errorf("failure notice = %q", reply)
		}
	default:
		t.Fatal("missing execution failure notice")
	}
}

func TestChiefHeartbeatPiIsolated(t *testing.T) {
	const unchanged = "Deployment unchanged."
	var evaluate atomic.Int32
	srv := newHeartbeatPi(t, func(history, last string) string {
		switch {
		case strings.Contains(last, "Check deployment"):
			if strings.Contains(history, "main-only note") {
				t.Error("internal check received main conversation")
			}
			if strings.Contains(last, unchanged) {
				if evaluate.Add(1) == 1 {
					return "SUPPRESS"
				}
				return ""
			}
			return unchanged
		case strings.Contains(last, "check replay"):
			if !strings.Contains(history, "main-only note") || strings.Contains(history, "Check deployment") || strings.Contains(history, unchanged) {
				t.Errorf("main replay: %s", history)
			}
		}
		return "ack"
	})
	remind := func(prompt string) {
		t.Helper()
		if err := srv.chief.runCronJob(&chief.CronJob{SessionKey: "main", Prompt: prompt}); err != nil {
			t.Fatal(err)
		}
	}
	replies := observeChiefDelivery(t, srv)
	remind("main-only note")
	if err := srv.chief.heartbeat.Trigger(); err != nil {
		t.Fatal(err)
	}
	if err := srv.chief.heartbeat.Trigger(); err == nil || !strings.Contains(err.Error(), "deployment unavailable") {
		t.Errorf("evaluation failure = %v", err)
	}
	if evaluate.Load() != 2 {
		t.Error("missing evaluation")
	}
	remind("check replay")
	for i := 0; i < 2; i++ {
		select {
		case reply := <-replies:
			if reply != "10/0: ack" {
				t.Errorf("unexpected reply: %q", reply)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing scheduled reply")
		}
	}
}

func checkHeartbeatHistory(t *testing.T, srv *Server, want ...string) {
	t.Helper()
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	var liveIDs []string
	check := func(stage string, s *Server) {
		sink := &recordingSink{}
		s.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": stage, "agentId": main.ID}))
		entries, _ := responsePayload(t, sink)["entries"].([]any)
		var got, ids []string
		for _, entry := range entries {
			item := entryItem(t, entry)
			if item["type"] == "assistant_message" {
				got = append(got, item["text"].(string))
				if strings.HasPrefix(item["text"].(string), "update-") {
					id, _ := item["messageId"].(string)
					if id == "" || slices.Contains(ids, id) {
						t.Errorf("%s notification identity = %q, previous %q", stage, id, ids)
					}
					ids = append(ids, id)
				}
			}
		}
		if stage == "live" {
			liveIDs = ids
		} else if !slices.Equal(ids, liveIDs) {
			t.Errorf("reopened identities %q, live %q", ids, liveIDs)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s assistants = %q, want %q", stage, got, want)
		}
	}
	check("live", srv)
	if main.Persistence == nil {
		t.Error("missing Pi persistence handle")
	} else {
		entries, err := pi.LoadTimelineFromJSONL(stringifyHandle(main.Persistence.NativeHandle))
		if err != nil {
			t.Errorf("immediate Pi history: %v", err)
		}
		var got []string
		for _, entry := range entries {
			if entry.Item.Type == "assistant_message" {
				got = append(got, entry.Item.Text)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("persisted assistants = %q, want %q", got, want)
		}
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(isolatedServerOptions(t, Options{HomeDir: srv.homeDir, Version: "test", PiCommand: "node"}))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	check("reopened", reopened)
}

func TestChiefHeartbeatPiBeforeFirstTurn(t *testing.T) {
	var calls atomic.Int32
	srv := newHeartbeatPi(t, func(_, last string) string {
		calls.Add(1)
		if strings.Contains(last, "update-1") {
			return "NOTIFY"
		}
		return "update-1"
	})
	if err := srv.chief.heartbeat.Trigger(); err != nil {
		t.Fatal(err)
	}
	checkHeartbeatHistory(t, srv, "update-1")
	if n := calls.Load(); n != 2 {
		t.Errorf("model requests = %d, want check and evaluation only", n)
	}
}

func TestChiefHeartbeatPiTelegramDestination(t *testing.T) {
	srv := newHeartbeatPi(t, func(_, last string) string {
		if strings.Contains(last, "Response:") {
			return "NOTIFY"
		}
		return "Deployment ready."
	})
	replies := observeChiefDelivery(t, srv)
	for _, key := range []string{"", "telegram:invalid", "telegram:10:topic:bad"} {
		srv.chief.mu.Lock()
		srv.chief.cfg.Telegram.DefaultSessionKey = key
		srv.chief.mu.Unlock()
		err := srv.chief.heartbeat.Trigger()
		if (err != nil) != (key != "") {
			t.Errorf("destination %q: %v", key, err)
		}
	}
	if len(replies) != 0 {
		t.Errorf("unexpected delivery: %s", <-replies)
	}
	checkHeartbeatHistory(t, srv, "Deployment ready.", "Deployment ready.", "Deployment ready.")
}

func TestChiefHeartbeatPiSeparateUpdates(t *testing.T) {
	var checks atomic.Int32
	srv := newHeartbeatPi(t, func(_, last string) string {
		switch {
		case strings.Contains(last, "ordinary prompt"):
			return "main-ack"
		case strings.Contains(last, "update-"):
			return "NOTIFY"
		case checks.Add(1) == 1:
			return "update-1"
		default:
			return "update-2"
		}
	})
	mp, err := srv.chief.loadMainSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.chief.promptMainSession(mp, "ordinary prompt", true); err != nil {
		t.Fatal(err)
	}
	replies := observeChiefDelivery(t, srv)
	for _, want := range []string{"update-1", "update-2", "update-2"} {
		if err := srv.chief.heartbeat.Trigger(); err != nil {
			t.Fatal(err)
		}
		select {
		case reply := <-replies:
			if reply != "10/0: "+want {
				t.Errorf("delivery = %q, want %q", reply, want)
			}
		default:
			t.Fatalf("no delivery for %s", want)
		}
	}
	if len(replies) != 0 {
		t.Error("duplicate delivery")
	}
	checkHeartbeatHistory(t, srv, "main-ack", "update-1", "update-2", "update-2")
}

func TestChiefHeartbeatPiDeliversOnlyApprovedResult(t *testing.T) {
	const update = "Deployment ready."
	var replayed atomic.Bool
	srv := newHeartbeatPi(t, func(history, last string) string {
		switch {
		case strings.Contains(last, "Check deployment"):
			if strings.Contains(last, update) {
				return "NOTIFY"
			}
			return update
		case strings.Contains(last, "check replay"):
			if !strings.Contains(history, update) || strings.Contains(history, "Check deployment") || strings.Contains(history, "NOTIFY") {
				t.Errorf("main replay: %s", history)
			}
			replayed.Store(true)
		default:
			t.Errorf("unexpected extra model turn: %s", last)
		}
		return "ack"
	})
	if err := srv.chief.heartbeat.Trigger(); err != nil {
		t.Fatal(err)
	}
	if err := srv.chief.runCronJob(&chief.CronJob{SessionKey: "main", Prompt: "check replay"}); err != nil {
		t.Fatal(err)
	}
	if !replayed.Load() {
		t.Fatal("no main session replay")
	}
	main, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "heartbeat", "agentId": main.ID}))
	entries, _ := responsePayload(t, sink)["entries"].([]any)
	if len(entries) == 0 {
		t.Fatal("no timeline")
	}
	if item := entryItem(t, entries[0]); item["type"] != "assistant_message" || item["text"] != update {
		t.Errorf("first visible item: %v", item)
	}
	home := srv.homeDir
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := New(isolatedServerOptions(t, Options{HomeDir: home, Version: "test", PiCommand: "node"}))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	sink = &recordingSink{}
	reopened.handleFetchAgentTimeline(context.Background(), sink, request(t, map[string]any{"requestId": "reopen", "agentId": main.ID}))
	entries, _ = responsePayload(t, sink)["entries"].([]any)
	if len(entries) == 0 {
		t.Fatal("no persisted timeline")
	}
	if item := entryItem(t, entries[0]); item["type"] != "assistant_message" || item["text"] != update {
		t.Errorf("first persisted item: %v", item)
	}
}
