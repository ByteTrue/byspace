package providers

import (
	"encoding/json"
	"fmt"
	"testing"

	"context"
	"github.com/ByteTrue/byspace/internal/agent/jsonl"
	"github.com/ByteTrue/byspace/internal/agent/pi"
	"github.com/ByteTrue/byspace/internal/testutil/idlenative"
	"os"
	"strings"
)

func TestNativeJobsPeer(t *testing.T) {
	if protocol := os.Getenv("BYSPACE_NATIVE_JOBS_PEER"); strings.HasPrefix(protocol, "omp") {
		data, _ := json.Marshal(os.Args)
		if err := os.WriteFile(os.Getenv("BYSPACE_NATIVE_JOBS_ARGS"), data, 0600); err != nil {
			os.Exit(9)
		}
		if protocol == "omp-fail" {
			os.Exit(3)
		}
		idlenative.Run()
		return
	}
	if os.Getenv("BYSPACE_NATIVE_JOBS_PEER") != "claude" {
		return
	}
	enc, dec := json.NewEncoder(os.Stdout), json.NewDecoder(os.Stdin)
	for {
		var req map[string]any
		if dec.Decode(&req) != nil {
			os.Exit(0)
		}
		if req["type"] != "control_request" {
			os.Exit(5)
		}
		body, _ := req["request"].(map[string]any)
		if body["subtype"] == "initialize" {
			_ = enc.Encode(map[string]any{"type": "system", "subtype": "background_tasks_changed", "tasks": []any{
				map[string]any{"task_id": "shell", "task_type": "local_bash", "description": "Build"},
				map[string]any{"task_id": "future", "task_type": "future-worker", "description": "Native work"},
				map[string]any{"task_id": "child", "task_type": "local_agent"},
			}})
		} else if body["subtype"] == "stop_task" {
			if body["task_id"] != "shell" {
				os.Exit(6)
			}
			_ = enc.Encode(map[string]any{"type": "system", "subtype": "task_notification", "task_id": "shell", "status": "completed"})
		} else {
			os.Exit(7)
		}
		_ = enc.Encode(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": req["request_id"], "response": map[string]any{}}})
	}
}

func TestNativeJobsClaudeCapabilityAndTerminalNotification(t *testing.T) {
	exe, args, _, _ := idlenative.Launch(t, "unused")
	args[0] = "-test.run=^TestNativeJobsPeer$"
	idlenative.ValidateExecutable(t, exe, args)
	proc, err := jsonl.Start(jsonl.LaunchConfig{Command: exe, Args: args, Cwd: t.TempDir(), Env: []string{"GOMAXPROCS=2", "SystemRoot=" + os.Getenv("SystemRoot"), "BYSPACE_NATIVE_JOBS_PEER=claude"}})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Close()
	s := &ClaudeSession{proc: proc, status: "idle", sessionID: "owned", pendingControls: make(map[string]chan claudeControlResult)}
	proc.OnEvent(func(event map[string]any) { s.handleProcessEvent(proc, event) })
	if _, err := s.control(t.Context(), "initialize", nil); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.ManageBackgroundTerminal(t.Context(), "")
	if err != nil || len(tasks) != 2 || tasks[0].ID != "shell" || !tasks[0].CanStop || tasks[1].CanStop || tasks[0].NativeSessionID != "owned" {
		t.Fatalf("tasks=%+v error=%v", tasks, err)
	}
	if _, err := s.ManageBackgroundTerminal(t.Context(), "future"); err == nil {
		t.Fatal("unknown native kind was stoppable")
	}
	tasks, err = s.ManageBackgroundTerminal(t.Context(), "shell")
	if err != nil || tasks[0].Status != "completed" || tasks[0].CanStop {
		t.Fatalf("terminal notification lost: %+v %v", tasks, err)
	}
}

func TestNativeJobsPiHasNoPromptControlFallback(t *testing.T) {
	s := &pi.Session{}
	_, err := s.ManageBackgroundTerminal(context.Background(), "known-id")
	if err == nil || !strings.Contains(err.Error(), "structured") {
		t.Fatalf("stop = %v", err)
	}
}

func TestNativeJobsCodexUsesAuthoritativeTerminalOwnership(t *testing.T) {
	c := newCodexTurnScript(t)
	done := make(chan error, 1)
	go func() {
		tasks, err := c.ManageBackgroundTerminal(c.ctx, "")
		if err == nil && (len(tasks) != 1 || tasks[0].ID != `["root","process-1"]` || tasks[0].NativeSessionID != "root" || !tasks[0].CanStop) {
			err = fmt.Errorf("tasks = %+v", tasks)
		}
		done <- err
	}()
	request := <-c.wire
	if request["method"] != "thread/read" {
		t.Fatalf("request = %v", request)
	}
	_ = c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"thread": map[string]any{"id": "root", "turns": []any{}}}})
	request = <-c.wire
	if request["method"] != "thread/backgroundTerminals/list" || request["params"].(map[string]any)["threadId"] != "root" {
		t.Fatalf("request = %v", request)
	}
	_ = c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"data": []any{map[string]any{"processId": "process-1", "command": "fixture-build"}}, "nextCursor": nil}})
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// No global clean operation, no foreground stop, and no syntactic ID accepted as ownership.
	go func() { _, err := c.ManageBackgroundTerminal(c.ctx, `["foreign","process-1"]`); done <- err }()
	request = <-c.wire
	_ = c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"thread": map[string]any{"id": "root", "turns": []any{}}}})
	request = <-c.wire
	_ = c.replies.Encode(map[string]any{"id": request["id"], "result": map[string]any{"data": []any{}, "nextCursor": nil}})
	if err := <-done; err == nil {
		t.Fatal("foreign terminal stop accepted")
	}
	select {
	case request := <-c.wire:
		b, _ := json.Marshal(request)
		t.Fatalf("unexpected control: %s", b)
	default:
	}
}

func TestNativeJobsOMPInventoryAndUnsupportedStop(t *testing.T) {
	s, control := startIdleOMP(t, false)
	raw := `{"v":1,"jobs":[{"id":"shell-1","type":"bash","label":"Build","command":"fixture-build"},{"id":"opaque","type":"future-worker","label":"Native work"}]}`
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": raw}}})
	if _, err := s.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	tasks, err := s.ManageBackgroundTerminal(t.Context(), "")
	if err != nil || len(tasks) != 2 || tasks[0].Kind != "shell" || tasks[0].Command != "fixture-build" || tasks[0].CanStop || tasks[1].Kind != "future-worker" || tasks[1].CanStop {
		t.Fatalf("native inventory = %+v, %v", tasks, err)
	}
	if _, err := s.ManageBackgroundTerminal(t.Context(), "shell-1"); err == nil {
		t.Fatal("unnegotiated stop must fail without a prompt")
	}
	requireNativeIdle(t, s, false)
	jobs, observed, valid := s.OMPBackgroundWorkSnapshot()
	if len(jobs) != 2 || !observed || !valid {
		t.Fatalf("safety snapshot lost: %+v %t %t", jobs, observed, valid)
	}
	// Malformed refresh is never converted to an empty, collectible inventory.
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": `{"v":1,"jobs":null}`}}})
	if _, err := s.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ManageBackgroundTerminal(t.Context(), ""); err == nil {
		t.Fatal("invalid roster became empty")
	}
	requireNativeIdle(t, s, false)
	// The producer re-publishes for late subscribers. Equal snapshots must not
	// continuously renew activity and prevent collection of a settled runtime.
	idlenative.Write(t, control, idlenative.Control{State: idlenative.Settled(), Events: []map[string]any{{"type": "extension_ui_request", "method": "setStatus", "statusKey": "byspace:background-work", "statusText": `{"v":1,"jobs":[]}`}}})
	if _, err := s.GetState(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireNativeIdle(t, s, true)
}
