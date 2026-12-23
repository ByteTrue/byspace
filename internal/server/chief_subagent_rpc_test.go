package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/chief"
	"github.com/ByteTrue/byspace/internal/store"
)

const subagentTask = "Collect facts"

type subagentRequest struct {
	Tools    []struct{ Function struct{ Name string } }
	Messages []struct {
		Role    string
		Content any
	}
	answer chan map[string]any
}

func (r subagentRequest) hasTool(name string) bool {
	for _, tool := range r.Tools {
		if tool.Function.Name == name {
			return true
		}
	}
	return false
}

func chiefSubagentFixture(t *testing.T, extension, crash bool, roleMaxTurns ...int) (*Server, func() subagentRequest) {
	t.Helper()
	maxTurns := 0
	if len(roleMaxTurns) > 0 {
		maxTurns = roleMaxTurns[0]
	}
	srv, next := chiefPiToolFixture(t, extension, crash, maxTurns)

	sendSubagentPrompt(t, srv, subagentTask)
	return srv, next
}

func chiefPiToolFixture(t *testing.T, extension, crash bool, roleMaxTurns ...int) (*Server, func() subagentRequest) {
	t.Helper()
	maxTurns := 0
	if len(roleMaxTurns) > 0 {
		maxTurns = roleMaxTurns[0]
	}
	cli := os.Getenv("BYSPACE_TEST_PI_CLI")
	if cli == "" {
		t.Skip("set BYSPACE_TEST_PI_CLI to Pi's dist/cli.js")
	}
	args := []any{"node", cli, "--no-extensions"}
	if extension {
		ext := os.Getenv("BYSPACE_TEST_SUBAGENT")
		if ext == "" {
			t.Skip("set BYSPACE_TEST_SUBAGENT to pi-extensions-collection/subagent/subagent.ts")
		}
		args = append(args, "--extension", ext)
	}
	dir := t.TempDir()
	if maxTurns > 0 {
		roleDir := filepath.Join(dir, "agents")
		if err := os.MkdirAll(roleDir, 0700); err != nil {
			t.Fatal(err)
		}
		role := fmt.Sprintf(`---
description: Collect test facts
tools: read
maxTurns: %d
---
Read the requested project file and report its contents.
`, maxTurns)
		if err := os.WriteFile(filepath.Join(roleDir, "explore.md"), []byte(role), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if crash {
		script := filepath.Join(dir, "crash.mjs")
		if err := os.WriteFile(script, []byte(`export default pi => pi.registerCommand("fixture_crash", {description: "Exit test Pi without shutdown", handler: async () => process.exit(17)})`), 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--extension", script)
	}
	// The extension reaps orphaned children under the OS temp directory, independently of Pi's home.
	for _, k := range []string{"HOME", "USERPROFILE", "TMP", "TEMP", "TMPDIR", "PI_CODING_AGENT_DIR"} {
		t.Setenv(k, dir)
	}
	t.Setenv("PI_CLI_JS", cli)
	t.Setenv("PI_SUBAGENT_CHILD", "")
	t.Setenv("PI_OFFLINE", "1")
	t.Setenv("BYSPACE_PI_EXTENSION_PATH", "")
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "")
	calls := make(chan subagentRequest)
	done := make(chan struct{})
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call subagentRequest
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			t.Error(err)
			return
		}
		call.answer = make(chan map[string]any, 1)
		select {
		case calls <- call:
		case <-done:
			return
		case <-r.Context().Done():
			return
		}
		select {
		case delta := <-call.answer:
			reason := "stop"
			if delta["length"] != nil {
				reason = "length"
				delete(delta, "length")
			}
			if delta["tool_calls"] != nil {
				reason = "tool_calls"
			}
			delta["role"] = "assistant"
			data, err := json.Marshal(delta)
			if err != nil {
				t.Error(err)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"id\":\"fixture\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":\"%s\"}]}\n\ndata: [DONE]\n\n", data, reason)
		case <-done:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(done); endpoint.Close() })
	models := fmt.Sprintf(`{"providers":{"localtest":{"baseUrl":%q,"api":"openai-completions","apiKey":"fixture","models":[{"id":"facts"}]}}}`, endpoint.URL+"/v1")
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"defaultProvider":"localtest","defaultModel":"facts"}`), 0600); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "byspace")
	// This suite explicitly opts into real Pi. Seed its command before the
	// ordinary factory excludes ambient providers, rather than overriding later.
	if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": map[string]any{"pi": map[string]any{"enabled": true, "command": args}}}); err != nil {
		t.Fatal(err)
	}
	srv := newTestServer(t, home)
	if _, err := srv.store.SaveDaemonConfigChecked(map[string]any{"chief": map[string]any{"provider": "pi", "model": "localtest/facts"}}); err != nil {
		t.Fatal(err)
	}
	srv.chief.Start()
	if err := os.WriteFile(filepath.Join(dir, "byspace", "chief", "fact.txt"), []byte("42"), 0600); err != nil {
		t.Fatal(err)
	}
	requestNumber := 0
	var received []subagentRequest
	return srv, func() subagentRequest {
		t.Helper()
		requestNumber++
		select {
		case req := <-calls:
			received = append(received, req)
			return req
		case <-time.After(45 * time.Second):
			log, _ := os.ReadFile(filepath.Join(srv.homeDir, "daemon.log"))
			if len(log) > 8192 {
				log = log[len(log)-8192:]
			}
			previous := make([]string, len(received))
			for i, req := range received {
				tools := make([]string, len(req.Tools))
				for j, tool := range req.Tools {
					tools[j] = tool.Function.Name
				}
				last := ""
				if len(req.Messages) > 0 {
					last = req.last()
				}
				previous[i] = fmt.Sprintf("%d: last=%q tools=%v", i+1, last, tools)
			}
			t.Fatalf("loopback request %d did not arrive; prior requests=%v; daemon log tail: %s", requestNumber, previous, log)
			return subagentRequest{}
		}
	}
}

// Reproduce #168 with BYSPACE_TEST_PI_CLI (Pi 1.10.0 dist/cli.js) and optionally
// BYSPACE_TEST_SUBAGENT (pi-extensions-collection subagent/subagent.ts with parent-file recovery).
// Only the model is scripted. No BySpace-managed subagent or finish prompt participates.
func TestChiefPiSubagentCore(t *testing.T) {
	_, next := chiefSubagentFixture(t, false, false, 0)
	req := next()
	req.answer <- map[string]any{"content": "Parent ready."}
	if !req.hasTool("read") || req.hasTool("subagent") || !strings.Contains(req.last(), subagentTask) {
		t.Fatal("check Pi core delegation capabilities")
	}
}

func (r subagentRequest) last() string { return fmt.Sprint(r.Messages[len(r.Messages)-1].Content) }
func (r subagentRequest) tool(name, args string) {
	r.answer <- map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call_" + name, "type": "function", "function": map[string]string{"name": name, "arguments": args}}}}
}

func TestChiefPiSubagentExtension(t *testing.T) {
	for _, tc := range []struct{ name, state, status, detail string }{
		{"done", "completed", "completed", "Facts collected: 42."},
		{"cancelled", "cancelled", "canceled", "cancelled"},
		{"maxTurns", "failed", "failed", "partial output available"},
		// Reproduction, not a success criterion: pi-extensions-collection ebaa2c37
		// reports truncated text as completed before BySpace sees the notification.
		{"length", "completed", "completed", "Partial"},
		{"restart", "cancelled", "canceled", "cancelled"},
		{"late", "completed", "completed", "Facts collected: 42."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roleMaxTurns := 0
			if tc.name == "maxTurns" {
				roleMaxTurns = 1
			}
			srv, next := chiefSubagentFixture(t, true, false, roleMaxTurns)
			parent := next()
			if !parent.hasTool("subagent") || !strings.Contains(parent.last(), subagentTask) {
				t.Fatal("missing delegation tool or parent prompt")
			}
			parent.tool("subagent", `{"agent":"explore","description":"Collect test facts","task":"Collect facts"}`)
			launch, child := next(), next()
			if !launch.hasTool("subagent") {
				child, launch = launch, child
			}
			ids := regexp.MustCompile(`sub_[a-z0-9]+`).FindAllString(launch.last(), 2)
			if len(ids) != 2 || !strings.Contains(child.last(), subagentTask) {
				t.Fatal(launch.last())
			}
			if tc.name == "cancelled" {
				launch.tool("subagent_stop", fmt.Sprintf(`{"id":%q}`, ids[0]))
				launch = next()
				if !strings.Contains(launch.last(), ids[0]) {
					t.Fatal(launch.last())
				}
			}
			launch.answer <- map[string]any{"content": "Parent ready."}
			mp, err := srv.chief.loadMainSession()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			if err = mp.session.WaitForFinish(ctx); err != nil {
				t.Fatal(err)
			}
			switch tc.name {
			case "restart":
				// Pi only persists the child session after its first assistant message.
				child.tool("read", `{"path":"fact.txt"}`)
				if step := next(); step.hasTool("subagent") || !strings.Contains(step.last(), "42") {
					t.Fatalf("expected a child with saved progress: %s", step.last())
				}
				journals, err := filepath.Glob(filepath.Join(filepath.Dir(srv.homeDir), "pi-subagent", "*.journal.json"))
				if err != nil || len(journals) != 1 {
					t.Fatalf("expected one live child journal, got %v: %v", journals, err)
				}
				if err = srv.Close(); err != nil {
					t.Fatal(err)
				}
				srv = newTestServer(t, srv.homeDir)
				srv.chief.Start()
				sendSubagentPrompt(t, srv, "Check progress")
			case "maxTurns":
				child.tool("read", `{"path":"fact.txt"}`)
			case "done":
				child.answer <- map[string]any{"content": "Facts collected: 42."}
			case "length":
				child.answer <- map[string]any{"content": "Partial", "length": true}
			case "late":
				p := &fakeChiefCommandPlatform{}
				srv.chief.handleTelegramCommand(p, &chief.TelegramMessage{SessionKey: "telegram:1"}, "/new side")
				sendSubagentPrompt(t, srv, "Independent question")
				side := next()
				if !side.hasTool("subagent") {
					side.answer <- map[string]any{"content": "(nothing)"}
					side = next()
				}
				if !strings.Contains(side.last(), "Independent question") {
					t.Fatal(side.last())
				}
				if strings.Contains(fmt.Sprint(side.Messages), ids[0]) {
					t.Error("side inherited parent launch")
				}

				side.answer <- map[string]any{"content": "Side ready."}
				child.answer <- map[string]any{"content": "Facts collected: 42."}
			}
			notice := next()
			// A child may begin a request before the extension processes the turn-limit event.
			if !notice.hasTool("subagent") && tc.name == "maxTurns" {
				notice = next()
			}
			if !notice.hasTool("subagent") && tc.name == "late" {
				notice.answer <- map[string]any{"content": "(nothing)"}
				notice = next()
			}

			var report string
			for _, m := range notice.Messages {
				if m.Role != "user" {
					continue
				}
				msg := fmt.Sprint(m.Content)
				if strings.Contains(msg, "Background task ") {
					report = msg
				}
				if strings.Contains(msg, "Independent question") {
					t.Error("late report shared side history")
				}
			}
			if !notice.hasTool("subagent") {
				t.Fatal("expected parent notification, not an automatically resumed child")
			}
			for _, want := range []string{ids[0], `sessionID="` + ids[1] + `" state="` + tc.state + `"`, tc.detail} {
				if !strings.Contains(report, want) {
					t.Fatalf("missing %s in %s", want, report)
				}
			}
			if tc.name == "restart" && !strings.Contains(notice.last(), "Check progress") {
				t.Fatalf("clean restart did not request an explicit progress check: %s", notice.last())
			}
			rec, err := srv.chief.EnsureMainAgent()
			if err != nil {
				t.Fatal(err)
			}
			sink := &recordingSink{}
			srv.handleProviderSubagentsList(ctx, sink, request(t, map[string]any{"requestId": "list", "parentAgentId": rec.ID}))
			payload := responsePayload(t, sink)
			rows, _ := payload["subagents"].([]any)
			if len(rows) != 1 {
				t.Fatal(payload)
			}
			row := rows[0].(map[string]any)
			if row["status"] != tc.status || row["id"] != ids[0] {
				t.Fatal(row)
			}
			notice.answer <- map[string]any{"content": "Parent saw wakeup."}
			if tc.name == "done" {
				sink = &recordingSink{}
				srv.handleProviderSubagentTimeline(ctx, sink, request(t, map[string]any{"requestId": "read", "parentAgentId": rec.ID, "subagentId": ids[0]}))
				if !strings.Contains(fmt.Sprint(responsePayload(t, sink)["rows"]), tc.detail) {
					t.Fatal("result missing from provider timeline")
				}
			}
		})
	}
}

func TestChiefPiSubagentCrashRequiresExplicitRecovery(t *testing.T) {
	srv, next := chiefSubagentFixture(t, true, true)
	parent := next()
	if !parent.hasTool("subagent") || !strings.Contains(parent.last(), subagentTask) {
		t.Fatal("missing delegation tool or parent prompt")
	}
	parent.tool("subagent", `{"agent":"explore","description":"Collect test facts","task":"Collect facts"}`)
	launch, child := next(), next()
	if !launch.hasTool("subagent") {
		child, launch = launch, child
	}
	ids := regexp.MustCompile(`sub_[a-z0-9]+`).FindAllString(launch.last(), 2)
	if len(ids) != 2 || !strings.Contains(child.last(), subagentTask) {
		t.Fatal(launch.last())
	}
	launch.answer <- map[string]any{"content": "Parent ready."}
	main, err := srv.chief.loadMainSession()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	if err := main.session.WaitForFinish(ctx); err != nil {
		t.Fatal(err)
	}
	child.tool("read", `{"path":"fact.txt"}`)
	step := next()
	if step.hasTool("subagent") || !strings.Contains(step.last(), "42") {
		t.Fatalf("expected a child with saved progress: %s", step.last())
	}
	journals, err := filepath.Glob(filepath.Join(filepath.Dir(srv.homeDir), "pi-subagent", "*.journal.json"))
	if err != nil || len(journals) != 1 {
		t.Fatalf("expected one live child journal, got %v: %v", journals, err)
	}
	journal := journals[0]
	p := &fakeChiefCommandPlatform{}
	srv.chief.handleTelegramPrompt(p, &chief.TelegramMessage{SessionKey: "telegram:1", Content: "/fixture_crash"})
	if err := main.session.WaitForFinish(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("expected Pi exit, got %v", err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	srv = newTestServer(t, srv.homeDir)
	srv.chief.Start()
	sendSubagentPrompt(t, srv, "Check progress")
	status := next()
	if !strings.Contains(status.last(), "Check progress") {
		t.Fatalf("expected a fresh parent prompt after restart, got %s", status.last())
	}
	for _, message := range status.Messages {
		if strings.Contains(fmt.Sprint(message.Content), "Background task ") {
			t.Fatalf("interrupted task was automatically announced: %#v", message)
		}
	}
	status.tool("subagent_status", fmt.Sprintf(`{"id":%q}`, ids[0]))
	recovered := next()
	if !recovered.hasTool("subagent_steer") || !strings.Contains(recovered.last(), ids[0]) || !strings.Contains(recovered.last(), "failed (interrupted)") {
		t.Fatalf("expected interrupted status before explicit recovery, got %s", recovered.last())
	}
	rec, err := srv.chief.EnsureMainAgent()
	if err != nil {
		t.Fatal(err)
	}
	sink := &recordingSink{}
	srv.handleProviderSubagentsList(context.Background(), sink, request(t, map[string]any{"requestId": "list", "parentAgentId": rec.ID}))
	rows, _ := responsePayload(t, sink)["subagents"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["id"] != ids[0] || rows[0].(map[string]any)["status"] != "failed" {
		t.Fatalf("expected one explicitly recoverable interrupted task, got %#v", rows)
	}
	steer := fmt.Sprintf(`{"id":%q,"message":"Continue remaining work"}`, ids[0])
	recovered.tool("subagent_steer", steer)
	lockNotice := next()
	lock := filepath.Join(filepath.Dir(srv.homeDir), "subagent-sessions", ids[1]+".lock")
	if _, err := os.Stat(journal); !os.IsNotExist(err) || !strings.Contains(lockNotice.last(), "crash lock") || !strings.Contains(lockNotice.last(), lock) {
		t.Fatalf("unverified crash lock: %s (journal: %s)", lockNotice.last(), journal)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	lockNotice.tool("subagent_steer", steer)
	first, second := next(), next()
	requests := []subagentRequest{first, second}
	var receipt, continued subagentRequest
	for _, candidate := range requests {
		if candidate.hasTool("subagent") {
			receipt = candidate
		} else {
			continued = candidate
		}
	}
	if !strings.Contains(receipt.last(), "New task ID:") || !strings.Contains(receipt.last(), ids[1]) || !strings.Contains(continued.last(), "Continue remaining work") {
		t.Fatalf("expected continuation of %s, got %s / %s", ids[1], receipt.last(), continued.last())
	}
	receipt.answer <- map[string]any{"content": "Parent saw explicit recovery."}
	continued.answer <- map[string]any{"content": "Facts collected after explicit recovery."}
	completed := next()
	if !strings.Contains(completed.last(), ids[1]) || !strings.Contains(completed.last(), "Facts collected after explicit recovery.") {
		t.Fatal(completed.last())
	}
	completed.answer <- map[string]any{"content": "Recovery verified."}
}

func sendSubagentPrompt(t *testing.T, srv *Server, msg string) {
	t.Helper()
	p := &fakeChiefCommandPlatform{}
	srv.chief.handleTelegramPrompt(p, &chief.TelegramMessage{SessionKey: "telegram:1", Content: msg})
	if msg := p.lastReply(); msg != "" {
		t.Fatal(msg)
	}
}
