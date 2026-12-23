package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ByteTrue/byspace/internal/agent/sdk"
)

// This process speaks only the deterministic ACP fixture; it never launches an agent.
func TestAGYFixtureProcess(t *testing.T) {
	if os.Getenv("BYSPACE_AGY_FIXTURE") != "1" {
		return
	}
	if slices.Contains(os.Args, "--version") {
		fmt.Println("1.5.21")
		os.Exit(0)
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req map[string]any
		if decoder.Decode(&req) != nil {
			os.Exit(0)
		}
		method, _ := req["method"].(string)
		result := map[string]any{}
		switch method {
		case "initialize":
			result["agentCapabilities"] = map[string]any{"loadSession": true}
		case "session/new", "session/load":
			result["sessionId"] = "root"
		case "session/prompt":
			bytes, _ := os.ReadFile(os.Getenv("BYSPACE_AGY_UPDATES"))
			var updates []map[string]any
			_ = json.Unmarshal(bytes, &updates)
			result["stopReason"] = "end_turn"
			for _, update := range updates {
				if update["fixtureDisconnect"] == true {
					fmt.Fprintln(os.Stderr, "fixture child transport disconnected")
					_ = os.Stdout.Close()
					var ignored any
					_ = decoder.Decode(&ignored)
					_ = os.WriteFile(filepath.Join(os.Getenv("BYSPACE_AGY_DATA"), "exited"), []byte("stdin closed"), 0600)
					os.Exit(0)
				}
				if reason, ok := update["fixtureStopReason"].(string); ok {
					result["stopReason"] = reason
					continue
				}
				_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "root", "update": update}})
			}
		}
		if req["id"] != nil {
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": req["id"], "result": result})
		}
	}
}

func agyFixtureSession(t *testing.T, dir string, replay bool, extraArgs ...string) *ACPSession {
	return agyFixtureSessionConfig(t, dir, replay, nil, extraArgs...)
}
func agyFixtureSessionConfig(t *testing.T, dir string, replay bool, config map[string]any, extraArgs ...string) *ACPSession {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if binary, ok := config["fixtureBinary"].(string); ok {
		exe = binary
	}
	handle := ""
	if replay {
		handle = "root"
	}
	args := []string{"-test.run=^TestAGYFixtureProcess$", "acp", "--app-data-dir", dir}
	args = append(args, extraArgs...)
	s, err := StartACPSession(LaunchConfig{Provider: "agy", ProviderConfig: config, Cwd: t.TempDir(), SessionHandle: handle,
		Env: []string{"SystemRoot=" + os.Getenv("SystemRoot"), "HOME=" + dir, "USERPROFILE=" + dir,
			"BYSPACE_AGY_FIXTURE=1", "BYSPACE_AGY_DATA=" + dir, "BYSPACE_AGY_UPDATES=" + filepath.Join(dir, "updates.json")}},
		ProviderSpec{ID: "agy", Binary: exe, DefaultArgs: args}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.CloseAndWait() })
	return s
}

func agyWriteSteps(t *testing.T, dir, id string, appendFile bool, steps ...map[string]any) {
	t.Helper()
	path := filepath.Join(dir, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendFile {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	file, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, step := range steps {
		if err := json.NewEncoder(file).Encode(step); err != nil {
			t.Fatal(err)
		}
	}
}
func agyPlanner(calls ...map[string]any) map[string]any {
	return map[string]any{"type": "PLANNER_RESPONSE", "status": "DONE", "tool_calls": calls}
}
func agyCall(name string, args map[string]any) map[string]any {
	return map[string]any{"name": name, "args": args}
}
func agyCreated(id string) map[string]any {
	return map[string]any{"type": "GENERIC", "status": "DONE", "content": fmt.Sprintf("Created the following subagent:\n{\"conversationId\":%q}\n", id)}
}
func agyReply(text string) map[string]any {
	return map[string]any{"type": "PLANNER_RESPONSE", "status": "DONE", "content": text}
}
func agyChildTimeline(t *testing.T, s *ACPSession, id string) []sdk.TimelineEntry {
	t.Helper()
	rows, err := s.SubagentTimeline("parent", id)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
func agyPrompt(t *testing.T, s *ACPSession, dir string, updates ...map[string]any) {
	t.Helper()
	if err := agyPromptResult(t, s, dir, updates...); err != nil {
		t.Fatal(err)
	}
}
func agyPromptResult(t *testing.T, s *ACPSession, dir string, updates ...map[string]any) error {

	t.Helper()
	data, err := json.Marshal(updates)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "updates.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Prompt(ctx, "fixture turn", nil); err != nil {
		t.Fatal(err)
	}
	admitted := time.Now()
	err = s.WaitForFinish(ctx)
	finished := time.Now()
	if errors.Is(err, context.DeadlineExceeded) {
		t.Logf("ACP fixture deadline: admission=%s wait=%s total=%s", admitted.Sub(started), finished.Sub(admitted), finished.Sub(started))
		// A blocking diagnostic lock can observe a later completed turn and make
		// a timeout look like a lost notification. Do not wait to take the snapshot.
		if s.mu.TryLock() {
			t.Logf("ACP post-timeout snapshot (+%s): active=%q wireDone=%t crossedEnd=%t deferred=%t openTools=%t", time.Since(finished), s.activeTurnID, s.antigravity.wireDone, s.antigravity.crossedEnd, s.antigravity.deferred, s.antigravityOpenToolsLocked())
			s.mu.Unlock()
		} else {
			t.Log("ACP post-timeout snapshot unavailable: session mutex busy")
		}
	}
	return err
}

func TestAGYCanceledParentDoesNotKillNativeChildren(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("independent"))
	agyWriteSteps(t, dir, "independent", false, agyPlanner(agyCall("read_file", nil)))
	err := agyPromptResult(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "spawn", "name": "invoke_subagent", "status": "in_progress"}, map[string]any{"fixtureStopReason": "cancelled"})
	if !errors.Is(err, ErrACPTurnCanceled) {
		t.Fatalf("cancellation = %v", err)
	}
	for _, row := range s.Timeline() {
		if row.Item.CallID == "spawn" && row.Item.Status != "canceled" {
			t.Fatalf("canceled invocation status = %s", row.Item.Status)
		}
	}
	child, _ := s.GetSubagent("parent", "independent")
	if child.Status != "running" {
		t.Fatalf("parent cancellation killed child: %#v", child)
	}
	agyWriteSteps(t, dir, "independent", true, map[string]any{"type": "GENERIC", "status": "DONE", "content": "read"}, agyReply("survived"))
	agyWriteSteps(t, dir, "root", true, agyMessage("system", "2026-12-04T12:00:03Z", "Subagent independent has gone idle."))
	agyPrompt(t, s, dir)
	child, _ = s.GetSubagent("parent", "independent")
	if child.Status != "completed" {
		t.Fatalf("child did not finish after parent cancellation: %#v", child)
	}
}
func TestAGYSubagentsConstrainLocalFilesAndRemoteLaunches(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	agyWriteSteps(t, outside, "outsider", false, agyReply("external private text"))
	externalURI := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(outside, "brain", "outsider", ".system_generated", "logs", "transcript.jsonl"))}).String()
	agyWriteSteps(t, dir, "root", false,
		agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("../outsider"),
		agyPlanner(agyCall("invoke_subagent", nil)), map[string]any{"type": "GENERIC", "status": "DONE", "content": fmt.Sprintf("Created the following subagent:\n{\"conversationId\":\"local\",\"logAbsoluteUri\":%q}", externalURI)})
	agyWriteSteps(t, dir, "local", false, agyReply("owned text"))
	s := agyFixtureSession(t, dir, true)
	if !s.Capabilities().SupportsNativeSubagents {
		t.Fatal("local transcript support is not advertised")
	}
	children := s.ListSubagents("parent")
	if len(children) != 1 || children[0].ID != "local" {
		t.Fatalf("unsafe child identity: %#v", children)
	}
	rows := agyChildTimeline(t, s, "local")
	if len(rows) != 1 || rows[0].Item.Text != "owned text" {
		t.Fatalf("escaped local transcript root: %#v", rows)
	}
	for _, wrap := range []any{[]any{"ssh", "host"}, "ssh host", map[string]any{"command": "ssh"}} {
		wrapped := agyFixtureSessionConfig(t, dir, true, map[string]any{"wrap": wrap})
		if wrapped.Capabilities().SupportsNativeSubagents || len(wrapped.ListSubagents("parent")) != 0 {
			t.Fatal("wrapped session used local transcripts")
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "ssh.exe")
	if err := os.Link(exe, wrapper); err != nil {
		t.Fatal(err)
	}
	wrapped := agyFixtureSessionConfig(t, dir, true, map[string]any{"fixtureBinary": wrapper})
	if wrapped.Capabilities().SupportsNativeSubagents || len(wrapped.ListSubagents("parent")) != 0 {
		t.Fatal("remote stdio wrapper used local transcripts")
	}
	for _, flag := range []string{"--remote-agent", "--remote_agent=true", "--remote-agent=1"} {
		t.Run(flag, func(t *testing.T) {
			remote := agyFixtureSession(t, dir, true, flag)
			if remote.Capabilities().SupportsNativeSubagents || len(remote.ListSubagents("parent")) != 0 {
				t.Fatal("remote session used local transcripts")
			}
		})
	}
}

func TestAGYLiveIdleBoundaryAndShutdownSettleAdmittedRows(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyMeasureSessionFiles(t, s)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", map[string]any{"Role": "Worker"})), agyCreated("worker"))
	agyWriteSteps(t, dir, "worker", false, agyReply("first answer"))
	invoke := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "spawn", "name": "invoke_subagent", "title": "Invoke", "status": "completed"}
	agyPrompt(t, s, dir, invoke)
	agyWriteSteps(t, dir, "root", true, agyMessage("system", "2026-12-04T12:00:01Z", "Subagent worker has gone idle."))
	agyWriteSteps(t, dir, "worker", true, agyMessage("root", "2026-12-04T12:00:02Z", "follow up"), agyReply("followup answer"))
	agyPrompt(t, s, dir)
	child, _ := s.GetSubagent("parent", "worker")
	if child.Status != "running" {
		t.Fatalf("old idle notice settled the followup: %#v", child)
	}
	agyWriteSteps(t, dir, "root", true, agyMessage("system", "2026-12-04T12:00:03Z", "Subagent worker has gone idle."))
	agyPrompt(t, s, dir)
	child, _ = s.GetSubagent("parent", "worker")
	if child.Status != "completed" {
		t.Fatalf("new idle notice did not settle followup: %#v", child)
	}
	agyWriteSteps(t, dir, "worker", true, agyMessage("root", "2026-12-04T12:00:04Z", "start slow tool"), agyPlanner(agyCall("write_file", map[string]any{"Path": "\"/fixture\"", "Content": strings.Repeat("x", 900000)})), agyMessage("root", "2026-12-04T12:00:05Z", strings.Repeat("y", 900000)))
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "wake", "name": "send_message", "status": "completed", "rawInput": map[string]any{"Recipient": "worker"}})
	rows := agyChildTimeline(t, s, "worker")
	running := false
	for _, row := range rows {
		if row.Item.Type == "tool_call" && row.Item.Status == "running" {
			running = true
		}
	}
	if !running {
		t.Fatal("missing admitted running tool before close")
	}
	var mu sync.Mutex
	var terminalEvents []string
	s.OnEvent(func(event map[string]any) {
		if event["type"] == "byspace_provider_subagents" {
			d, ok := event["subagent"].(sdk.SubagentDescriptor)
			if ok {
				mu.Lock()
				terminalEvents = append(terminalEvents, d.Status)
				mu.Unlock()
			}
		}
	})
	if err := s.CloseAndWait(); err != nil {
		t.Fatal(err)
	}
	child, _ = s.GetSubagent("parent", "worker")
	if child.Status != "canceled" {
		t.Fatalf("shutdown child = %#v", child)
	}
	for _, row := range agyChildTimeline(t, s, "worker") {
		if row.Item.Type == "tool_call" {
			if row.Item.Status != "canceled" {
				t.Fatalf("shutdown tool = %#v", row.Item)
			}
			detail, _ := row.Item.Detail.(map[string]any)
			if detail["text"] != "Output omitted" {
				t.Fatalf("over-budget terminal payload = %#v", detail)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(terminalEvents) == 0 || terminalEvents[len(terminalEvents)-1] != "canceled" {
		t.Fatalf("no terminal Subagents event: %v", terminalEvents)
	}
}

func TestAGYNestedTranscriptSendWakesOnceAndReplayDoesNotRewake(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("middle"), agyMessage("system", "2026-12-04T12:00:01Z", "Subagent middle has gone idle."))
	agyWriteSteps(t, dir, "middle", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("deep"), agyMessage("system", "2026-12-04T12:00:01Z", "Subagent deep has gone idle."), agyReply("initial middle"))
	agyWriteSteps(t, dir, "deep", false, agyReply("initial deep"))
	agyPrompt(t, s, dir)
	agyWriteSteps(t, dir, "middle", true, agyMessage("root", "2026-12-04T12:00:02Z", "continue"), agyPlanner(agyCall("send_message", map[string]any{"Recipient": "\"deep\"", "Message": "\"again\""})), map[string]any{"type": "GENERIC", "status": "DONE", "content": "sent"}, agyReply("sent followup"))
	agyWriteSteps(t, dir, "deep", true, agyMessage("middle", "2026-12-04T12:00:03Z", "again"), agyReply("deep followup"))
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "continue", "name": "send_message", "status": "completed", "rawInput": map[string]any{"Recipient": "middle"}})
	deep, _ := s.GetSubagent("parent", "deep")
	if deep.Status != "running" {
		t.Fatalf("nested send did not wake: %#v", deep)
	}
	agyWriteSteps(t, dir, "middle", true, agyMessage("system", "2026-12-04T12:00:04Z", "Subagent deep has gone idle."))
	agyWriteSteps(t, dir, "root", true, agyMessage("system", "2026-12-04T12:00:05Z", "Subagent middle has gone idle."))
	agyPrompt(t, s, dir)
	deep, _ = s.GetSubagent("parent", "deep")
	if deep.Status != "completed" {
		t.Fatalf("nested followup remained running: %#v", deep)
	}
	if rows := agyChildTimeline(t, s, "deep"); len(rows) != 3 || rows[2].Item.Text != "deep followup" {
		t.Fatalf("nested timeline = %#v", rows)
	}
	if err := s.CloseAndWait(); err != nil {
		t.Fatal(err)
	}
	replay := agyFixtureSession(t, dir, true)
	agyPrompt(t, replay, dir)
	for _, child := range replay.ListSubagents("parent") {
		if child.Status != "completed" {
			t.Fatalf("historical send reopened a turn: %#v", child)
		}
	}
}

func TestAGYLivePollPublishesIdleWithoutAnotherParentTurn(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("polled"))
	agyWriteSteps(t, dir, "polled", false, agyReply("answer"))
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "spawn", "name": "invoke_subagent", "status": "completed"})
	settled := make(chan struct{}, 1)
	s.OnEvent(func(event map[string]any) {
		if d, ok := event["subagent"].(sdk.SubagentDescriptor); ok && d.ID == "polled" && d.Status == "completed" {
			select {
			case settled <- struct{}{}:
			default:
			}
		}
	})
	agyWriteSteps(t, dir, "root", true, agyMessage("system", "2026-12-04T12:00:03Z", "Subagent polled has gone idle."))
	select {
	case <-settled:
	case <-time.After(3 * time.Second):
		t.Fatal("idle was not published by live polling")
	}
	child, _ := s.GetSubagent("parent", "polled")
	if child.Status != "completed" {
		t.Fatalf("polled child = %#v", child)
	}
}

func TestAGYDepthLimitSettlesUnexpandedInvocation(t *testing.T) {
	dir := t.TempDir()
	parent := "root"
	for i := 1; i <= 9; i++ {
		id := fmt.Sprintf("depth-%d", i)
		agyWriteSteps(t, dir, parent, false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated(id))
		parent = id
	}
	s := agyFixtureSession(t, dir, true)
	if children := s.ListSubagents("parent"); len(children) != 8 {
		t.Fatalf("depth-limited children = %d", len(children))
	}
	rows := agyChildTimeline(t, s, "depth-8")
	if len(rows) != 1 || rows[0].Item.Status != "completed" {
		t.Fatalf("depth-limited invocation = %#v", rows)
	}
	if _, ok := s.GetSubagent("parent", "depth-9"); ok {
		t.Fatal("expanded past depth boundary")
	}
}

func TestAGYReplayDrainsLifecycleBeyondReadBatch(t *testing.T) {
	dir := t.TempDir()
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("large"))
	var steps []map[string]any
	for i := 0; i < 9; i++ {
		steps = append(steps, agyReply(strings.Repeat("x", 1000000)))
	}
	steps = append(steps, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("after-batch"))
	agyWriteSteps(t, dir, "large", false, steps...)
	agyWriteSteps(t, dir, "after-batch", false, agyReply("tail"))
	s := agyFixtureSession(t, dir, true)
	if child, ok := s.GetSubagent("parent", "after-batch"); !ok || child.Status != "completed" {
		t.Fatalf("tail lifecycle was cut off by read batch: %#v", child)
	}
}

func TestAGYReplayKeepsLifecyclePastRowLimit(t *testing.T) {
	dir := t.TempDir()
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("wide"))
	var steps []map[string]any
	for i := 0; i < 205; i++ {
		steps = append(steps, agyReply(fmt.Sprintf("message %d", i)))
	}
	steps = append(steps, agyPlanner(agyCall("invoke_subagent", nil)), agyCreated("beyond-limit"))
	agyWriteSteps(t, dir, "wide", false, steps...)
	agyWriteSteps(t, dir, "beyond-limit", false, agyReply("still recovered"))
	s := agyFixtureSession(t, dir, true)
	if rows := agyChildTimeline(t, s, "wide"); len(rows) != 200 {
		t.Fatalf("limited rows = %d", len(rows))
	}
	descendant, ok := s.GetSubagent("parent", "beyond-limit")
	if !ok || descendant.Status != "completed" {
		t.Fatalf("lifecycle after limit = %#v", descendant)
	}
}

func TestAGYLinksOnlyExplicitNativeIdentity(t *testing.T) {
	dir := t.TempDir()
	s := agyFixtureSession(t, dir, false)
	agyMeasureSessionFiles(t, s)
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", map[string]any{"Role": "Scout", "Prompt": "same prompt"})), agyCreated("native-child"))
	agyWriteSteps(t, dir, "native-child", false, agyReply("native work"))
	agyPrompt(t, s, dir,
		map[string]any{"sessionUpdate": "tool_call", "toolCallId": "wrong", "name": "invoke_subagent", "title": "invoke", "status": "completed", "rawInput": map[string]any{"Role": "Scout", "Prompt": "same prompt"}},
		map[string]any{"sessionUpdate": "tool_call", "toolCallId": "failed", "name": "invoke_subagent", "title": "invoke", "status": "failed", "rawOutput": "Created the following subagent:\n{\"conversationId\":\"native-child\"}"})
	child, ok := s.GetSubagent("parent", "native-child")
	if !ok || child.ToolCallID != nil {
		t.Fatalf("resembled invocation claimed child: %#v", child)
	}
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "right", "name": "invoke_subagent", "title": "invoke", "status": "completed", "rawOutput": "Created the following subagent:\n{\"conversationId\":\"native-child\"}"})
	child, _ = s.GetSubagent("parent", "native-child")
	if child.ToolCallID == nil || *child.ToolCallID != "right" {
		t.Fatalf("native identity was not linked: %#v", child)
	}
	for _, row := range s.Timeline() {
		if row.Item.CallID == "right" {
			detail, _ := row.Item.Detail.(map[string]any)
			if detail["childSessionId"] != "native-child" {
				t.Fatalf("parent card = %#v", row.Item)
			}
		}
	}
}

func TestAGYLiveWakesOnlyOwnedBaselineAndKeepsNestedIdentity(t *testing.T) {
	dir := t.TempDir()
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", map[string]any{"Role": "Parent"})), agyCreated("old"))
	agyWriteSteps(t, dir, "old", false, agyPlanner(agyCall("invoke_subagent", map[string]any{"Role": "Nested"})), agyCreated("nested"), agyReply("old baseline"))
	agyWriteSteps(t, dir, "nested", false, agyReply("hidden baseline"))
	agyWriteSteps(t, dir, "unrelated", false, agyReply("not our child"))
	s := agyFixtureSession(t, dir, false)
	if got := s.ListSubagents("parent"); len(got) != 0 {
		t.Fatalf("baseline leaked: %#v", got)
	}
	agyWriteSteps(t, dir, "nested", true,
		agyMessage("root", "2026-12-04T12:00:02Z", "follow up"), agyReply("new answer"))
	agyWriteSteps(t, dir, "old", true, agyMessage("system", "2026-12-04T12:00:03Z", "Subagent nested has gone idle."))
	send := map[string]any{"sessionUpdate": "tool_call", "toolCallId": "send-owned", "name": "send_message", "status": "completed", "rawInput": map[string]any{"Recipient": "nested", "Message": "follow up"}}
	agyPrompt(t, s, dir, send, send)
	child, ok := s.GetSubagent("parent", "nested")
	if !ok || child.Status != "completed" || child.ParentSubagentID == nil || *child.ParentSubagentID != "old" {
		t.Fatalf("woken nested child = %#v", child)
	}
	parent, ok := s.GetSubagent("parent", "old")
	if !ok || parent.Status != "completed" {
		t.Fatalf("restored ancestor = %#v", parent)
	}
	rows := agyChildTimeline(t, s, "nested")
	if len(rows) != 2 || rows[0].Item.Text != "follow up" || rows[1].Item.Text != "new answer" {
		t.Fatalf("followup history = %#v", rows)
	}
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "send-outsider", "name": "send_message", "status": "completed", "rawInput": map[string]any{"Recipient": "unrelated"}})
	if _, ok := s.GetSubagent("parent", "unrelated"); ok {
		t.Fatal("unrelated conversation claimed")
	}
	agyPrompt(t, s, dir, map[string]any{"sessionUpdate": "tool_call", "toolCallId": "kill-owned", "name": "manage_subagents", "status": "completed", "rawInput": map[string]any{"Action": "kill", "ConversationIds": []any{"old"}}})
	agyWriteSteps(t, dir, "nested", true, agyReply("must not appear"))
	agyPrompt(t, s, dir, send)
	if got := agyChildTimeline(t, s, "nested"); !reflect.DeepEqual(rows, got) {
		t.Fatalf("closed tree was polled again: %#v", got)
	}
}
func agyMessage(sender, timestamp, body string) map[string]any {
	return map[string]any{"type": "SYSTEM_MESSAGE", "content": fmt.Sprintf("<SYSTEM_MESSAGE>\n[Message] timestamp=%s sender=%s content=%s\n</SYSTEM_MESSAGE>", timestamp, sender, body)}
}

func TestAGYReplayRecoversNativeNestedChildren(t *testing.T) {
	dir := t.TempDir()
	agyWriteSteps(t, dir, "root", false, agyPlanner(agyCall("invoke_subagent", map[string]any{"Role": "\"Scout\"", "Prompt": "\"inspect\""})), agyCreated("child"))
	agyWriteSteps(t, dir, "child", false,
		map[string]any{"type": "USER_INPUT", "content": "<USER_REQUEST>inspect</USER_REQUEST>"},
		agyPlanner(agyCall("invoke_subagent", map[string]any{"Role": "\"Nested\""})), agyCreated("grandchild"), agyReply("child done"))
	agyWriteSteps(t, dir, "grandchild", false, agyReply("nested done"), agyPlanner(agyCall("read_file", map[string]any{"Path": "\"/fixture\""})))
	s := agyFixtureSession(t, dir, true)
	children := s.ListSubagents("parent")
	if len(children) != 2 {
		t.Fatalf("children = %#v, want two native descendants", children)
	}
	child, ok := s.GetSubagent("parent", "child")
	if !ok || child.Status != "completed" || child.ParentSubagentID != nil || child.Title == nil || *child.Title != "Scout" {
		t.Fatalf("child = %#v", child)
	}
	grand, ok := s.GetSubagent("parent", "grandchild")
	if !ok || grand.Status != "completed" || grand.ParentSubagentID == nil || *grand.ParentSubagentID != "child" {
		t.Fatalf("grandchild = %#v", grand)
	}
	childRows := agyChildTimeline(t, s, "child")
	foundNested := false
	for _, row := range childRows {
		if row.Item.Type == "tool_call" {
			foundNested = true
			want := map[string]any{"type": "sub_agent", "subAgentType": "Nested", "childSessionId": "grandchild", "log": ""}
			if !reflect.DeepEqual(row.Item.Detail, want) {
				t.Fatalf("nested wire detail = %#v, want %#v", row.Item.Detail, want)
			}
		}
	}
	if !foundNested {
		t.Fatal("nested invocation missing from parent timeline")
	}
	rows := agyChildTimeline(t, s, "grandchild")
	if len(rows) != 2 || rows[0].Item.Text != "nested done" || rows[1].Item.Status != "canceled" {
		t.Fatalf("nested replay = %#v", rows)
	}
	if err := s.LoadNativeHistory(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rows2 := agyChildTimeline(t, s, "grandchild"); len(rows2) != 2 {
		t.Fatalf("duplicate replay: %#v", rows2)
	}
}
