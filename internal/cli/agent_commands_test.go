package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"golang.org/x/crypto/bcrypt"

	agentlabels "github.com/ByteTrue/byspace/internal/agent/labels"
	"github.com/ByteTrue/byspace/internal/server"
	"github.com/ByteTrue/byspace/internal/store"
)

type agentCLI struct {
	addr string
	id   string
}

func agentCLIDaemon(t *testing.T, providers map[string]any) agentCLI {
	t.Helper()
	home := t.TempDir()
	t.Setenv("BYSPACE_HOME", home)
	t.Setenv("BYSPACE_DISABLE_HOME_WORKSPACE", "1")
	t.Setenv("BYSPACE_NODE_ENV", "development")
	t.Setenv("BYSPACE_AGENT_ID", "")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	t.Setenv("BYSPACE_PASSWORD", "isolated")
	if providers != nil {
		if _, err := store.New(home).SaveDaemonConfigChecked(map[string]any{"providers": providers}); err != nil {
			t.Fatal(err)
		}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte("isolated"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.New(home).SetDaemonPasswordHash(string(hash)); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(isolatedCLIServerOptions(t, server.Options{HomeDir: home, Version: "test"}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return agentCLI{addr: strings.TrimPrefix(ts.URL, "http://")}
}

func newAgentCLI(t *testing.T) agentCLI {
	t.Helper()
	c := agentCLIDaemon(t, nil)
	c.id = strings.TrimSpace(c.run(t, 0, "run", "--provider", "mock", "--model", "ten-second-stream", "--cwd", t.TempDir(), "-d", "emit settled assistant image markdown: ![old](./old.png)"))
	c.run(t, 0, "wait", c.id)
	return c
}

func (c agentCLI) run(t *testing.T, want int, cmd string, args ...string) string {
	t.Helper()
	var out, stderr bytes.Buffer
	code := Main("test", append([]string{cmd, "--addr", c.addr}, args...), &out, &stderr)
	if code != want {
		t.Fatalf("%s %v: exit %d, want %d, stdout %s, stderr %s", cmd, args, code, want, &out, &stderr)
	}
	return out.String()
}

func (c agentCLI) json(t *testing.T, want int, cmd string, args ...string) map[string]any {
	t.Helper()
	out := c.run(t, want, cmd, append([]string{"--json", c.id}, args...)...)
	var result map[string]any
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("%s %v: %v, stdout %q", cmd, args, err, out)
	}
	return result
}

func TestAgentCLIRemovalReportsDaemonRejection(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	rec := store.AgentRecord{ID: "cli-chief", Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle",
		Labels: map[string]string{agentlabels.ChiefMainSessionLabel: "true"}}
	if err := store.New(os.Getenv("BYSPACE_HOME")).UpsertAgent(rec); err != nil {
		t.Fatal(err)
	}
	for cmd, reason := range map[string]string{"archive": "cannot be archived", "rm": "cannot be deleted"} {
		var stdout, stderr bytes.Buffer
		code := Main("test", []string{cmd, "--addr", c.addr, rec.ID}, &stdout, &stderr)
		if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "Chief main session "+reason) {
			t.Fatalf("%s: exit %d, stdout %q, stderr %q", cmd, code, &stdout, &stderr)
		}
	}
}

func TestAgentCLIDeleteAcknowledgesRemovedAgent(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	c.id = "cli-remove"
	db := store.New(os.Getenv("BYSPACE_HOME"))
	if err := db.UpsertAgent(store.AgentRecord{ID: c.id, Provider: "mock", Cwd: t.TempDir(), LastStatus: "idle"}); err != nil {
		t.Fatal(err)
	}
	if got := c.run(t, 0, "archive", c.id); got != "archived "+c.id+"\n" {
		t.Fatalf("archive acknowledgement: %q", got)
	}
	if saved, err := db.GetAgent(c.id); err != nil || saved == nil || saved.ArchivedAt == nil {
		t.Fatalf("archive not persisted: %+v err=%v", saved, err)
	}
	if got := c.run(t, 0, "rm", c.id); got != "deleted "+c.id+"\n" {
		t.Fatalf("delete acknowledgement: %q", got)
	}
	if saved, err := db.GetAgent(c.id); err != nil || saved != nil {
		t.Fatalf("delete not persisted: %+v err=%v", saved, err)
	}
	c.run(t, 1, "inspect", c.id)
}

func TestAgentCLIRetry(t *testing.T) {
	c := newAgentCLI(t)
	for range 2 {
		c.json(t, 0, "send", "--message-id", "fix", "emit settled assistant image markdown: ![new](./new.png)")
	}
	c.json(t, 1, "send", "--message-id", "fix", "conflicting request")
	c.run(t, 0, "wait", c.id)
	log := c.json(t, 0, "logs", "--tail", "3")
	entries, _ := log["entries"].([]any)
	raw, _ := json.Marshal(entries)
	if len(entries) != 3 || strings.Count(string(raw), "user_message") != 1 || !strings.Contains(string(raw), "fix") || !strings.Contains(string(raw), "new.png") || log["hasOlder"] != true {
		t.Fatalf("history after retry %s", raw)
	}
	if s := c.run(t, 0, "logs", c.id, "--tail", "1"); strings.Count(s, "\n") != 1 || !strings.Contains(s, "new.png") {
		t.Fatalf("human logs: %s", s)
	}
}

func TestAgentCLIWaitACP(t *testing.T) {
	c := agentCLIDaemon(t, map[string]any{"fake": cliACPConformanceConfig(t, "")})
	c.id = strings.TrimSpace(c.run(t, 0, "run", "--provider", "fake", "--cwd", t.TempDir(), "-d", "first"))
	first := c.json(t, 0, "wait", "--timeout", "1500")
	id, _ := first["turnId"].(string)
	if first["state"] != "completed" || id == "" || id == "turn_1" || id != c.json(t, 0, "inspect")["turnId"] || first["lastMessage"] != "fake response" {
		t.Fatalf("initial ACP turn: %v", first)
	}
	next := c.json(t, 0, "send", "--wait", "--timeout", "1500", "second")
	nextID, _ := next["turnId"].(string)
	if next["state"] != "completed" || nextID == "" || nextID == id || nextID == "turn_2" || next["lastMessage"] != "fake response" {
		t.Fatalf("second ACP turn: %v", next)
	}
}

func TestAgentCLIWaitBeforeTurnStarted(t *testing.T) {
	c := agentCLIDaemon(t, nil)
	c.id = strings.TrimSpace(c.run(t, 0, "run", "--provider", "mock", "--model", "ten-second-stream", "--cwd", t.TempDir(), "-d", "emit synthetic user message before accepting turn and withhold synthetic user message until interrupted"))
	pending := c.json(t, 1, "wait", "--timeout", "20")
	id, _ := pending["turnId"].(string)
	if pending["state"] != "timeout" || id == "" || pending["lastMessage"] != nil {
		t.Fatalf("wait before start event: %v", pending)
	}
	if unknown := c.json(t, 1, "wait", "--turn-id", "missing", "--timeout", "20"); unknown["state"] != "unknown" || unknown["lastMessage"] != nil {
		t.Fatalf("unrelated turn during launch: %v", unknown)
	}
	c.json(t, 0, "stop")
	if stopped := c.json(t, 1, "wait", "--turn-id", id); stopped["state"] != "canceled" {
		t.Fatalf("interrupted initial turn: %v", stopped)
	}
}

func TestAgentCLIWait(t *testing.T) {
	c := newAgentCLI(t)
	next := c.json(t, 0, "send", "--wait", "--message-id", "second", "emit settled assistant image markdown: ![new](./new.png)")
	if next["state"] != "completed" || next["lastMessage"] != "![new](./new.png)" || next["background"] != "unknown" {
		t.Fatalf("send --wait: %v", next)
	}
	id, ok := next["turnId"].(string)
	if !ok || id == "" || c.json(t, 0, "inspect")["turnId"] != id {
		t.Fatalf("inspect and wait must agree on the turn: %v", next)
	}
	entries := c.json(t, 0, "logs")["entries"].([]any)
	nativeID, _ := entries[len(entries)-1].(map[string]any)["turnId"].(string)
	if nativeID == "" || !strings.HasSuffix(id, ":"+nativeID) {
		t.Fatalf("expected qualified wait ID %q and native log ID, got %q", id, nativeID)
	}
	if got := c.json(t, 1, "wait", "--turn-id", nativeID); got["state"] != "unknown" || got["lastMessage"] != nil {
		t.Fatalf("unqualified turn: %v", got)
	}
	c.json(t, 0, "send", "--wait", "emit settled assistant image markdown: ![later](./later.png)")
	for flag, target := range map[string]string{"--message-id": "second", "--turn-id": id} {
		got := c.json(t, 0, "wait", flag, target)
		if got["state"] != "completed" || got["turnId"] != id || got["lastMessage"] != "![new](./new.png)" {
			t.Fatalf("wrong turn: %v", got)
		}
		unknown := c.json(t, 1, "wait", flag, "absent")
		if unknown["state"] != "unknown" || unknown["lastMessage"] != nil {
			t.Fatalf("wrong result: %v", unknown)
		}
	}
}

func TestAgentCLIStates(t *testing.T) {
	c := newAgentCLI(t)
	for _, tc := range []struct{ prompt, state string }{
		{"emit synthetic question", "waiting_input"},
		{"emit synthetic plan approval", "waiting_approval"},
		{"emit synthetic turn failure", "failed"},
	} {
		got := c.json(t, 1, "send", "--wait", "--timeout", "1500", tc.prompt)
		if got["state"] != tc.state || got["lastMessage"] != nil || got["delivery"] != "accepted" || got["error"] == nil {
			t.Fatalf("%s: %v", tc.prompt, got)
		}
		info := c.json(t, 0, "inspect")
		if info["state"] != tc.state || info["background"] != "unknown" {
			t.Fatalf("inspect: %v", info)
		}
	}
}

func TestAgentCLIStop(t *testing.T) {
	c := newAgentCLI(t)
	sent := c.json(t, 0, "send", "--message-id", "running", "withhold synthetic user message until interrupted")
	got := c.json(t, 1, "wait", "--message-id", "running", "--timeout", "20")
	if got["state"] != "timeout" || got["lastMessage"] != nil || sent["delivery"] != "accepted" {
		t.Fatalf("timeout: %v", got)
	}
	stop := c.json(t, 0, "stop")
	if stop["state"] != "stop_requested" || stop["agentId"] != c.id {
		t.Fatalf("stop: %v", stop)
	}
	final := c.json(t, 1, "wait", "--message-id", "running", "--timeout", "500")
	if final["state"] != "canceled" || final["turnId"] != got["turnId"] || final["lastMessage"] != nil {
		t.Fatalf("cancellation: %v", final)
	}
	c.id = "does-not-exist"
	if err := c.json(t, 1, "stop")["error"]; err == nil {
		t.Fatal("stopped missing agent")
	}
}

func TestAgentCLILostAck(t *testing.T) {
	c := newAgentCLI(t)
	// Forward the real daemon's frames until it answers the send, then drop that frame.
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		client, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer client.CloseNow()
		upstream, _, err := websocket.Dial(ctx, "ws://"+c.addr+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": r.Header.Values("Authorization")}})
		if err != nil {
			t.Error(err)
			return
		}
		defer upstream.CloseNow()
		go func() {
			for {
				kind, data, err := client.Read(ctx)
				if err != nil || upstream.Write(ctx, kind, data) != nil {
					return
				}
			}
		}()
		for {
			kind, data, err := upstream.Read(ctx)
			if err != nil || bytes.Contains(data, []byte("agent.message.send.response")) {
				return
			}
			if client.Write(ctx, kind, data) != nil {
				return
			}
		}
	}))
	defer proxy.Close()
	interrupted := agentCLI{id: c.id, addr: strings.TrimPrefix(proxy.URL, "http://")}
	got := interrupted.json(t, 1, "send", "emit synthetic notification")
	id, _ := got["messageId"].(string)
	if id == "" || got["delivery"] != "unknown" {
		t.Fatalf("lost acknowledgement: %v", got)
	}
	if checked := c.json(t, 0, "inspect", "--message-id", id); checked["delivery"] != "accepted" {
		t.Fatalf("delivery: %v", checked)
	}
	if checked := c.json(t, 0, "inspect", "--message-id", "unseen"); checked["delivery"] != "unknown" {
		t.Fatalf("absent receipt: %v", checked)
	}
	if retry := c.json(t, 0, "send", "--message-id", id, "--wait", "emit synthetic notification"); retry["state"] != "completed" {
		t.Fatalf("retry: %v", retry)
	}
	if logs := c.run(t, 0, "logs", c.id); strings.Count(logs, "emit synthetic notification") != 1 {
		t.Fatalf("duplicate: %s", logs)
	}
}

func TestAgentCLIDenied(t *testing.T) {
	c := newAgentCLI(t)
	c.json(t, 0, "send", "--message-id", "pending", "emit synthetic plan approval")
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "invalid-test-identity")
	for _, result := range []map[string]any{c.json(t, 1, "send", "--message-id", "denied", "must not run"), c.json(t, 1, "stop")} {
		if !strings.Contains(result["error"].(string), "invalid_credential") {
			t.Fatalf("denied: %v", result)
		}
	}
	t.Setenv("BYSPACE_AGENT_CREDENTIAL", "")
	info := c.json(t, 0, "inspect", "--message-id", "denied")
	if info["delivery"] != "unknown" || info["state"] != "waiting_approval" {
		t.Fatalf("denied write affected session: %v", info)
	}
}

func TestAgentCLIBackground(t *testing.T) {
	c := newAgentCLI(t)
	info := c.json(t, 0, "inspect")
	if info["background"] != "unknown" || info["backgroundError"] == nil {
		t.Fatalf("missing native task report: %v", info["backgroundError"])
	}
	if s := c.run(t, 0, "send", c.id, "--wait", "emit settled assistant image markdown: ![new](./new.png)"); strings.TrimSpace(s) != "![new](./new.png)" {
		t.Fatalf("human reply: %v", s)
	}
}

func TestAgentCLIDelayedEcho(t *testing.T) {
	c := newAgentCLI(t)
	got := c.json(t, 1, "send", "--wait", "--timeout", "50", "delay synthetic user message by 1000ms and emit synthetic plan approval")
	if got["state"] != "timeout" || got["lastMessage"] != nil {
		t.Fatalf("waiting on delayed echo: %v", got["state"])
	}
	c.json(t, 0, "stop")
}

func TestAgentCLIHelp(t *testing.T) {
	c := agentCLI{}
	for _, cmd := range []string{"inspect", "logs", "send", "wait", "stop"} {
		help := c.run(t, 0, cmd, "--help")
		if !strings.Contains(help, "json") || !strings.Contains(help, "<agent-id>") || cmd == "send" && !strings.Contains(help, "<prompt>") {
			t.Fatalf("incomplete help for %s: %s", cmd, help)
		}
	}
}

func TestAgentCLINoTurn(t *testing.T) {
	c := newAgentCLI(t)
	got := c.json(t, 1, "send", "--wait", "--message-id", "handled", "/mock handled-command")
	if got["state"] != "unknown" || got["lastMessage"] != nil || got["delivery"] != "accepted" {
		t.Fatalf("handled command: %v", got)
	}
	latest := c.json(t, 1, "wait")
	if latest["state"] != "unknown" || latest["lastMessage"] != nil {
		t.Fatalf("returned stale turn: %v", latest)
	}
}

func TestAgentCLIReceipt(t *testing.T) {
	c := newAgentCLI(t)
	got := c.json(t, 0, "send", "--message-id", "revision-2", "emit synthetic notification")
	if got["agentId"] != c.id || got["messageId"] != "revision-2" || got["delivery"] != "accepted" {
		t.Fatalf("send: %v", got)
	}
	check := c.json(t, 0, "inspect", "--message-id", "revision-2")
	if check["agentId"] != c.id || check["delivery"] != "accepted" || check["messageId"] != "revision-2" {
		t.Fatalf("inspect: %v", check)
	}
}
